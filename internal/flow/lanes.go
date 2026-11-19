package flow

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/alexbieg/alux/internal/skills"
)

// ErrStale is the error of a call addressed to a lane that a drain dropped, or to an epoch of it that has passed.
var ErrStale = errors.New("the lane was dropped or has started again")

// lane is one cursor through a flow: the flow's own, or one item's through the stages of a parallel foreach.
// A lane keeps the state of the stages it runs; the flow's own keeps that of every stage outside a lane.
type lane struct {
	id    string
	epoch int
	stack []*frame
	state map[*skills.Stage]skills.State
	out   map[string]map[string]any
	fails map[*skills.Stage]int
	// done is the ids each foreach has finished; a reopened foreach never runs them again.
	done map[*skills.Stage]map[string]bool
	// extra is the rounds past max the user granted each repeat.
	extra map[*skills.Stage]int
	// committed is set once the lane passes a commit stage; waived once one of its stages is waived; unblocked by a Retry of Blocked.
	committed, finished, waived, unblocked bool
}

func newLane(id string, epoch int, base *frame) *lane {
	return &lane{id: id, epoch: epoch, stack: []*frame{base}, state: map[*skills.Stage]skills.State{}, out: map[string]map[string]any{},
		fails: map[*skills.Stage]int{}, done: map[*skills.Stage]map[string]bool{}, extra: map[*skills.Stage]int{}}
}

func (l *lane) top() *frame { return l.stack[len(l.stack)-1] }

// current is the stage at the cursor, or nil once the lane's own list is done.
func (l *lane) current() *skills.Stage {
	t := l.top()
	if t.cursor >= len(t.stages) {
		return nil
	}
	return &t.stages[t.cursor]
}

// leave pops the top list and moves its owner's list past the owner.
func (l *lane) leave() {
	owner := l.top().owner
	l.stack = l.stack[:len(l.stack)-1]
	l.state[owner] = skills.Done
	l.top().cursor++
}

// frames is every list l is inside, the flow's own first.
func (f *Flow) frames(l *lane) []*frame {
	if l == f.root {
		return f.root.stack
	}
	return append(slices.Clone(f.root.stack), l.stack...)
}

// after is the ids an item of a parallel foreach waits on.
func after(each *skills.Stage, item map[string]any) []string {
	list, _ := item[each.Foreach.After].([]any)
	var out []string
	for _, v := range list {
		if id, ok := v.(string); ok {
			out = append(out, id)
		}
	}
	return out
}

func (f *Flow) laneByID(id string) *lane {
	for _, l := range slices.Concat(f.lanes, f.kept) {
		if l.id == id {
			return l
		}
	}
	return nil
}

// Actions is everything that can move now. Once a parallel foreach runs lanes that is every run stage and spawn a lane
// can start, at most one Open, and a Waiting for each spawn out; a stop, pause or block stops every lane, and waits
// until the open checklist is finished to be returned, with the Waitings.
func (f *Flow) Actions() []Action {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.actions()
}

func (f *Flow) actions() []Action {
	for {
		if f.failed != "" {
			return []Action{{Kind: Failed, Reason: f.failed}}
		}
		if f.each != nil {
			if acts, again := f.laneActions(); !again {
				return acts
			}
			continue
		}
		if len(f.stops) > 0 {
			return []Action{f.stopAction()}
		}
		act, entered := f.step(f.root)
		if entered {
			continue
		}
		if act.Kind == Open {
			act.Again, f.holder = f.holder == f.root, f.root
		}
		return []Action{act}
	}
}

func (f *Flow) stopAction() Action {
	s := f.stops[0]
	return Action{Kind: Stopped, Stage: s.st, Reason: s.reason, Lane: s.lane.id, Epoch: s.lane.epoch}
}

func (f *Flow) open(l *lane, again bool) Action {
	return Action{Kind: Open, Stage: l.current(), Lane: l.id, Epoch: l.epoch, Again: again}
}

// laneActions moves every lane it can and says what they need, reporting true when the flow's own cursor should move instead.
func (f *Flow) laneActions() ([]Action, bool) {
	if f.draining != "" && f.holder == nil && !f.spawnsOut() {
		f.reopen()
		return nil, true
	}
	var movers, waiting []Action
	var halt *Action
	f.blocked = nil
	for i := 0; i < len(f.lanes); i++ {
		l := f.lanes[i]
		if l.finished || l == f.holder {
			continue
		}
		dep, waived := f.waitsOn(l)
		if waived && halt == nil {
			halt = &Action{Kind: Blocked, Stage: f.each, Lane: l.id, Epoch: l.epoch, Reason: fmt.Sprintf("lane %s blocked: %s waived", l.id, dep)}
			f.blocked = l
		}
		if dep != "" {
			continue
		}
		act, _ := f.step(l)
		act.Lane, act.Epoch = l.id, l.epoch
		switch act.Kind {
		case Done:
			l.finished = true
			f.markDone(l)
			// A lane waiting on this one may come earlier in item order, so every lane is looked at again.
			movers, waiting, halt, f.blocked, i = nil, nil, nil, nil, -1
		case Waiting:
			waiting = append(waiting, act)
		case Run, Spawn:
			movers = append(movers, act)
		case Open:
			if f.draining == "" && !slices.Contains(f.queue, l) {
				f.queue = append(f.queue, l)
			}
		case Paused:
			if halt == nil {
				halt = &act
			}
		}
	}
	if !slices.ContainsFunc(f.lanes, func(l *lane) bool { return !l.finished }) {
		f.root.state[f.each] = skills.Done
		f.root.top().cursor++
		f.each, f.queue = nil, nil
		return nil, true
	}
	var out []Action
	if f.draining == "" && len(f.stops) == 0 && halt == nil {
		out = movers
	}
	switch {
	case f.holder != nil:
		out = append(out, f.open(f.holder, true))
	case f.draining != "":
	case len(f.stops) > 0:
		out = append(out, f.stopAction())
	case halt != nil:
		out = append(out, *halt)
	case len(f.queue) > 0:
		f.holder, f.queue = f.queue[0], f.queue[1:]
		out = append(out, f.open(f.holder, false))
	}
	return append(out, waiting...), false
}

// waitsOn is the first id l's after names that has not finished, and whether it was waived rather than not yet done.
func (f *Flow) waitsOn(l *lane) (string, bool) {
	if l.unblocked {
		return "", false
	}
	ids := after(f.each, l.stack[0].items[0])
	for _, id := range ids {
		if d := f.laneByID(id); d != nil && d.waived {
			return id, true
		}
	}
	for _, id := range ids {
		if !f.root.done[f.each][id] {
			return id, false
		}
	}
	return "", false
}

func (f *Flow) markDone(l *lane) {
	each := l.stack[0].owner
	if f.root.done[each] == nil {
		f.root.done[each] = map[string]bool{}
	}
	f.root.done[each][l.id] = true
}

func (f *Flow) spawnsOut() bool {
	return slices.ContainsFunc(f.lanes, func(l *lane) bool {
		st := l.current()
		return st != nil && st.Spawn != nil && l.state[st] == skills.Running
	})
}

// enter starts the lanes of parallel foreach st, one per item in item order. It takes back a lane a drain kept, and the
// lane of an item already finished, which never runs again; a kept lane the list no longer names carries on after the others.
func (f *Flow) enter(st *skills.Stage) {
	f.root.state[st] = skills.Running
	old := slices.Concat(f.kept, f.lanes)
	f.kept, f.lanes, f.each = nil, nil, st
	done := f.root.done[st]
	reuse := func(id string) *lane {
		for _, l := range old {
			if l.id == id && l.stack[0].owner == st && (l.finished && done[id] || l.committed && !l.finished) {
				return l
			}
		}
		return nil
	}
	seen := map[string]bool{}
	stage, field, _ := strings.Cut(st.Foreach.In, ".")
	v, _ := f.get(f.root, stage, field)
	list, _ := v.([]any)
	for _, v := range list {
		item, _ := v.(map[string]any)
		id, _ := item["id"].(string)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if l := reuse(id); l != nil {
			f.lanes = append(f.lanes, l)
			continue
		}
		if done[id] {
			continue
		}
		l := newLane(id, f.epochs[id], &frame{stages: st.Stages, owner: st, items: []map[string]any{item}})
		l.out[st.Foreach.As] = item
		f.lanes = append(f.lanes, l)
	}
	for _, l := range old {
		if !seen[l.id] && l.committed && !l.finished && l.stack[0].owner == st {
			f.lanes = append(f.lanes, l)
		}
	}
}

// reopen ends a drain: it moves the flow's own cursor back to the stage the on_fail named, keeps the lanes that finished or
// passed a commit stage, and drops the rest, so that a call addressed to one is stale.
func (f *Flow) reopen() {
	k, back := find(f.root.stack, f.draining)
	f.rewind(f.root, k, back)
	for _, l := range f.lanes {
		if l.finished || l.committed {
			f.kept = append(f.kept, l)
		} else {
			f.epochs[l.id]++
		}
	}
	f.stops = slices.DeleteFunc(f.stops, func(s stop) bool { return s.lane != f.root && !slices.Contains(f.kept, s.lane) })
	f.lanes, f.each, f.queue, f.holder, f.blocked, f.draining = nil, nil, nil, nil, nil, ""
}

// waiveLane moves past blocked lane l as waived, so the lanes after it are blocked in turn.
func (f *Flow) waiveLane(l *lane, reason string) {
	l.waived, l.finished = true, true
	f.markDone(l)
	f.record(f.root, "", reason)
	w := &f.waivers[len(f.waivers)-1]
	w.Step += "[" + l.id + "]"
	f.blocked = nil
}

// checkLanes refuses the out of checklist stage st when a list it gives runs as lanes and its ids are missing, repeated,
// name an item that is not there under after, or wait on each other in a cycle.
func (f *Flow) checkLanes(st *skills.Stage, v map[string]any) error {
	var err error
	f.skill.Walk(func(_ string, each *skills.Stage) {
		if err != nil || !each.Lanes() {
			return
		}
		if stage, field, _ := strings.Cut(each.Foreach.In, "."); stage == st.Name {
			err = f.checkItems(each, v[field])
		}
	})
	return err
}

func (f *Flow) checkItems(each *skills.Stage, v any) error {
	in := each.Foreach.In
	list, _ := v.([]any)
	deps := map[string][]string{}
	var ids []string
	for i, x := range list {
		item, _ := x.(map[string]any)
		id, _ := item["id"].(string)
		if id == "" {
			return fmt.Errorf("%s[%d] has no id, which names its lane", in, i)
		}
		if _, dup := deps[id]; dup {
			return fmt.Errorf("%s: id %s is on more than one item", in, id)
		}
		deps[id], ids = after(each, item), append(ids, id)
	}
	for _, id := range ids {
		for _, dep := range deps[id] {
			if _, ok := deps[dep]; !ok && !f.root.done[each][dep] {
				return fmt.Errorf("%s: %s is after %s, which no item is", in, id, dep)
			}
		}
	}
	if cycle := cycleOf(ids, deps); cycle != nil {
		return fmt.Errorf("%s: %s wait on each other under %s", in, strings.Join(cycle, " → "), each.Foreach.After)
	}
	return nil
}

// cycleOf is a cycle of ids under deps, its first id again at the end, or nil.
func cycleOf(ids []string, deps map[string][]string) []string {
	const onPath, finished = 1, 2
	mark := map[string]int{}
	var path []string
	var visit func(id string) []string
	visit = func(id string) []string {
		switch mark[id] {
		case onPath:
			return append(slices.Clone(path[slices.Index(path, id):]), id)
		case finished:
			return nil
		}
		mark[id], path = onPath, append(path, id)
		for _, dep := range deps[id] {
			if c := visit(dep); c != nil {
				return c
			}
		}
		mark[id], path = finished, path[:len(path)-1]
		return nil
	}
	for _, id := range ids {
		if c := visit(id); c != nil {
			return c
		}
	}
	return nil
}

// laneAt is lane id at epoch, the flow's own for "", or ErrStale.
func (f *Flow) laneAt(id string, epoch int) (*lane, error) {
	if id == "" {
		return f.root, nil
	}
	if l := f.laneByID(id); l != nil && l.epoch == epoch {
		return l, nil
	}
	return nil, fmt.Errorf("lane %s at epoch %d: %w", id, epoch, ErrStale)
}

// stageAt is laneAt for a call about the stage at the lane's cursor.
func (f *Flow) stageAt(id string, epoch int) (*lane, *skills.Stage, error) {
	l, err := f.laneAt(id, epoch)
	if err != nil {
		return nil, nil, err
	}
	st := l.current()
	if st == nil {
		return nil, nil, fmt.Errorf("lane %s has no stage at its cursor", id)
	}
	return l, st, nil
}

// ValueIn is Value as lane reads it: its item, and its own stages' out before the flow's.
func (f *Flow) ValueIn(lane string) func(stage, field string) (any, bool) {
	return func(stage, field string) (any, bool) {
		f.mu.Lock()
		defer f.mu.Unlock()
		l := f.root
		if lane != "" {
			if l = f.laneByID(lane); l == nil {
				return nil, false
			}
		}
		return f.get(l, stage, field)
	}
}

// TookIn is Took for the run stage at lane's cursor.
func (f *Flow) TookIn(lane string, epoch int, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, _, err := f.stageAt(lane, epoch)
	if err != nil {
		return err
	}
	return f.took(l, text)
}

// RanIn is Ran for the run or spawn stage at lane's cursor.
func (f *Flow) RanIn(lane string, epoch int, passed bool) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, _, err := f.stageAt(lane, epoch)
	if err != nil {
		return "", err
	}
	return f.ran(l, passed)
}

// StartedIn is Started for the spawn stage at lane's cursor.
func (f *Flow) StartedIn(lane string, epoch int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, st, err := f.stageAt(lane, epoch)
	if err != nil {
		return err
	}
	l.state[st] = skills.Running
	return nil
}

// LandedIn is Landed for the spawn stage at lane's cursor.
func (f *Flow) LandedIn(lane string, epoch int, waived []skills.Waiver) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, _, err := f.stageAt(lane, epoch)
	if err != nil {
		return err
	}
	for _, w := range waived {
		f.record(l, w.Step, w.Reason)
	}
	return nil
}

// FinishIn is Finish for the checklist stage at lane's cursor, which must be the one Actions handed out.
func (f *Flow) FinishIn(lane string, epoch int, raw json.RawMessage, waived []skills.Waiver) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, err := f.laneAt(lane, epoch)
	if err != nil {
		return err
	}
	if l != f.root && l != f.holder {
		return fmt.Errorf("lane %s does not hold the open checklist", lane)
	}
	return f.finish(l, raw, waived)
}

// RetryIn is Retry for the stop or block Actions gave for lane.
func (f *Flow) RetryIn(lane string, epoch int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.halted(lane, epoch); err != nil {
		return err
	}
	f.retry()
	return nil
}

// WaiveIn is Waive for the stop or block Actions gave for lane.
func (f *Flow) WaiveIn(lane string, epoch int, reason string, out map[string]any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.halted(lane, epoch); err != nil {
		return err
	}
	return f.waive(reason, out)
}

// AbandonIn moves past lane id as waived wherever its cursor is, and starts a new epoch so its outstanding spawn's landing is stale.
func (f *Flow) AbandonIn(id string, epoch int, reason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, err := f.laneAt(id, epoch)
	switch {
	case err != nil:
		return err
	case l == f.root:
		return fmt.Errorf("only a lane can be abandoned")
	case l.finished:
		return fmt.Errorf("lane %s has already finished", id)
	case f.holder == l:
		return fmt.Errorf("lane %s holds the open checklist: finish or waive it first", id)
	}
	var waive func(list []skills.Stage)
	waive = func(list []skills.Stage) {
		for i := range list {
			if s := l.state[&list[i]]; s != skills.Done && s != skills.Skipped {
				l.state[&list[i]] = skills.Waived
			}
			waive(list[i].Stages)
		}
	}
	waive(l.stack[0].stages)
	l.epoch++
	f.epochs[l.id] = l.epoch
	f.queue = slices.DeleteFunc(f.queue, func(q *lane) bool { return q == l })
	f.stops = slices.DeleteFunc(f.stops, func(s stop) bool { return s.lane == l })
	f.waiveLane(l, reason)
	return nil
}

// halted checks that lane at epoch is the one the flow stopped or blocked at.
func (f *Flow) halted(lane string, epoch int) error {
	l, err := f.laneAt(lane, epoch)
	switch {
	case err != nil:
		return err
	case len(f.stops) > 0 && f.stops[0].lane == l, len(f.stops) == 0 && f.blocked == l:
		return nil
	}
	return fmt.Errorf("lane %q is not where the flow stopped", lane)
}

// ExtendIn is Extend for the repeat paused in lane.
func (f *Flow) ExtendIn(lane string, epoch int, st *skills.Stage) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, err := f.laneAt(lane, epoch)
	if err != nil {
		return err
	}
	l.extra[st]++
	return nil
}

// FailIn is Fail at the stage at lane's cursor.
func (f *Flow) FailIn(lane string, epoch int, reason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, err := f.laneAt(lane, epoch)
	if err != nil {
		return err
	}
	f.fail(l, reason)
	return nil
}

// FailsIn is how many times stage has failed in lane, with the failures an on_fail leaving the lane counts for every lane.
func (f *Flow) FailsIn(lane string, st *skills.Stage) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := f.root.fails[st]
	if l := f.laneByID(lane); lane != "" && l != nil {
		n += l.fails[st]
	}
	return n
}
