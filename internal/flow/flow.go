// Package flow keeps a skill flow's cursor: which stage is open, what each stage put out, and where a failed run sends it.
package flow

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/alexbieg/alux/internal/skills"
	"github.com/anthropics/anthropic-sdk-go"
	"github.com/google/jsonschema-go/jsonschema"
)

// Tool ends the open checklist stage.
const Tool = "finish_stage"

// Kind is what the stage at the cursor needs next.
type Kind int

const (
	// Open is a checklist stage for the model to work through.
	Open Kind = iota
	// Run is a stage whose one call alux makes itself.
	Run
	// Spawn is a stage whose subagent alux starts; Waiting is one whose subagent has not landed yet.
	Spawn
	Waiting
	// SpawnEach is a parallel foreach whose Items each need their spawn started; Stage is the foreach.
	SpawnEach
	// Paused is a repeat that ran max rounds without its until holding; Extend or Fail decides.
	Paused
	Done
	Failed
	// Stopped is a run or spawn stage that failed where it would have failed the flow; Retry or Waive moves it on.
	Stopped
	// Blocked is a lane whose after names a waived lane; Retry starts it anyway, Waive moves past it as waived.
	Blocked
)

type Action struct {
	Kind  Kind
	Stage *skills.Stage
	// Reason is why the flow failed, for Failed, why the stage stopped, for Stopped, and how many rounds ran, for Paused.
	Reason string
	Items  []map[string]any
	// Lane is the item id of the parallel foreach lane the action is for, "" for the flow's own; addressed calls give back its Epoch.
	Lane  string
	Epoch int
	// Again marks an Open for the checklist already handed out and not yet finished.
	Again bool
}

// frame is one list of stages being run: the flow's own, or a foreach's for one item, or a repeat's for one round.
type frame struct {
	stages []skills.Stage
	cursor int
	// owner is the foreach or repeat stage running this list; nil for the flow's own.
	owner *skills.Stage
	// items is a foreach's items still to run when it opened, in order; item indexes the current one.
	items []map[string]any
	item  int
	// round is a repeat's current round, from 1.
	round int
}

// Flow is one run of a flow file. It does no I/O: the caller opens checklists, makes run calls and starts spawns.
type Flow struct {
	skill     *skills.Skill
	inputs    map[string]any
	available func(tool string) bool
	refuse    func(command string) string

	mu sync.Mutex
	// root is the flow's own cursor and the state of every stage outside a lane.
	root *lane
	// running is the item ids of a parallel foreach whose spawns have not landed; missed the ones that landed incomplete.
	running  map[*skills.Stage]map[string]bool
	missed   map[*skills.Stage][]string
	failed   string
	failedAt *skills.Stage
	failLane string
	// stops is each failed stage that waits for a rerun or waiver, the first one asked about.
	stops   []stop
	waivers []waiver

	// each is the parallel foreach whose lanes are running; lanes are its lanes in item order, kept for Result once it ends.
	each  *skills.Stage
	lanes []*lane
	// kept is the lanes a drain kept, finished or past a commit stage, for the foreach to take back when it opens again.
	kept []*lane
	// epochs is each lane id's epoch, bumped when a drain drops the lane, so a call addressed to the old lane is stale.
	epochs map[string]int
	// queue is the lanes waiting at a checklist, first come first; holder holds the open checklist.
	queue   []*lane
	holder  *lane
	blocked *lane
	// draining is the stage an on_fail leaving a lane reopens once no spawn is out and no checklist is open.
	draining string
}

// stop is a stage at a lane's cursor that failed and waits for a rerun or waiver.
type stop struct {
	lane   *lane
	st     *skills.Stage
	reason string
}

// waiver is one recorded waiver with the stage at each depth of the stack, and each list's pass, when it was made.
type waiver struct {
	lane string
	path []*skills.Stage
	// passes[d] is frame d's foreach item id or repeat round; passes[0] is the flow's own list, always "".
	passes []string
	skills.Waiver
}

func pass(fr *frame) string {
	switch {
	case fr.owner == nil:
		return ""
	case fr.owner.Foreach != nil:
		id, _ := fr.items[fr.item]["id"].(string)
		return id
	}
	return strconv.Itoa(fr.round)
}

// record keeps a waiver of the stage at the cursor, named by its path with each item as [id] and each round as #n, then step.
func (f *Flow) record(l *lane, step, reason string) {
	f.recordItem(l, "", step, reason)
}

// recordItem is record for item id of the parallel foreach at the cursor, under its spawn stage; "" is the cursor's own.
func (f *Flow) recordItem(l *lane, id, step, reason string) {
	w := waiver{lane: l.id, Waiver: skills.Waiver{Reason: reason}}
	var name []string
	frames := f.frames(l)
	for d, fr := range frames {
		st := &fr.stages[fr.cursor]
		w.path, w.passes = append(w.path, st), append(w.passes, pass(fr))
		part := st.Name
		if d+1 < len(frames) {
			if next := frames[d+1]; st.Foreach != nil {
				part += "[" + pass(next) + "]"
			} else {
				part += "#" + pass(next)
			}
		}
		name = append(name, part)
	}
	if id != "" {
		inner := &w.path[len(w.path)-1].Stages[0]
		w.path, w.passes = append(w.path, inner), append(w.passes, id)
		name[len(name)-1] += "[" + id + "]"
		name = append(name, inner.Name)
	}
	if step != "" {
		name = append(name, step)
	}
	w.Step = strings.Join(name, ".")
	f.waivers = append(f.waivers, w)
}

// forget drops the waivers made in frame k's current pass for stages of list, which on_fail is about to run again.
// A finished foreach item is not run again, so its waivers stand.
func (f *Flow) forget(l *lane, k int, list []skills.Stage) {
	frames := f.frames(l)
	k += len(frames) - len(l.stack)
	f.waivers = slices.DeleteFunc(f.waivers, func(w waiver) bool {
		if (l != f.root && w.lane != l.id) || len(w.path) <= k || !inList(list, w.path[k]) {
			return false
		}
		for d := 1; d <= k; d++ {
			if w.passes[d] != pass(frames[d]) {
				return false
			}
		}
		owner := w.path[k]
		if len(w.path) == k+1 || owner.Foreach == nil {
			return true
		}
		id := w.passes[k+1]
		if kept := f.laneByID(id); owner == f.each && kept != nil && kept.committed {
			return false
		}
		return !l.done[owner][id]
	})
}

func inList(list []skills.Stage, st *skills.Stage) bool {
	for i := range list {
		if &list[i] == st {
			return true
		}
	}
	return false
}

// New starts s at its first stage with its bound inputs; available says whether a tool is offered, refuse why alux would not run a command.
func New(s *skills.Skill, inputs map[string]any, available func(string) bool, refuse func(string) string) *Flow {
	return &Flow{skill: s, inputs: inputs, available: available, refuse: refuse, root: newLane("", 0, &frame{stages: s.Stages}),
		running: map[*skills.Stage]map[string]bool{}, missed: map[*skills.Stage][]string{}, epochs: map[string]int{}}
}

// Stage names the stage at the cursor, "" once the flow's own list is done.
func (f *Flow) Stage() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if st := f.root.current(); st != nil {
		return st.Name
	}
	return ""
}

// Value is ${stage.field}: a stage's out field, run text or capture once it is done, or the current item of a foreach.
func (f *Flow) Value(stage, field string) (any, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.get(f.root, stage, field)
}

// get is ${stage.field} as lane l reads it: its own stages' out first, then the flow's.
func (f *Flow) get(l *lane, stage, field string) (any, bool) {
	if m, ok := l.out[stage]; ok || l == f.root {
		v, ok := m[field]
		return v, ok
	}
	v, ok := f.root.out[stage][field]
	return v, ok
}

// Took keeps the run stage at the cursor's result as its text and takes its captures; a capture that matches nothing fails the stage.
func (f *Flow) Took(text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.took(f.root, text)
}

func (f *Flow) took(l *lane, text string) error {
	st := l.current()
	got := map[string]any{skills.TextField: text}
	for _, k := range slices.Sorted(maps.Keys(st.Run.Capture)) {
		c := st.Run.Capture[k]
		m := regexp.MustCompile(c.Pattern).FindStringSubmatch(text)
		if len(m) < 2 || m[1] == "" {
			return fmt.Errorf("capture %s: %s matched nothing in the result", k, c.Pattern)
		}
		got[k] = m[1]
		if c.Type == "int" {
			n, err := strconv.Atoi(m[1])
			if err != nil {
				return fmt.Errorf("capture %s: %q is not an int", k, m[1])
			}
			got[k] = n
		}
	}
	l.out[st.Name] = got
	return nil
}

// Next is the first of Actions, which is the only one until a parallel foreach runs lanes.
func (f *Flow) Next() Action {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.actions()[0]
}

// step skips each stage whose when does not hold, enters and leaves foreach and repeat lists, and says what l's cursor needs.
// It reports true once it has opened the lanes of a parallel foreach, where only the flow's own cursor goes; Done ends a lane.
func (f *Flow) step(l *lane) (Action, bool) {
	for {
		t := l.top()
		if t.cursor >= len(t.stages) {
			if len(l.stack) == 1 {
				return Action{Kind: Done}, false
			}
			if act, stop := f.endPass(l, t); stop {
				return act, false
			}
			continue
		}
		st := &t.stages[t.cursor]
		if st.Spawn != nil && l.state[st] == skills.Running {
			return Action{Kind: Waiting, Stage: st}, false
		}
		if !f.holds(l, st.When) {
			l.state[st] = skills.Skipped
			t.cursor++
			continue
		}
		switch {
		case st.Run != nil:
			return Action{Kind: Run, Stage: st}, false
		case st.Spawn != nil:
			return Action{Kind: Spawn, Stage: st}, false
		case st.Checklist != "":
			return Action{Kind: Open, Stage: st}, false
		case st.Lanes():
			f.enter(st)
			return Action{}, true
		case st.Foreach != nil && st.Foreach.Parallel:
			if len(f.running[st]) > 0 {
				return Action{Kind: Waiting, Stage: &st.Stages[0]}, false
			}
			items := f.items(l, st)
			if len(items) == 0 {
				l.state[st], l.state[&st.Stages[0]] = skills.Done, skills.Done
				t.cursor++
				continue
			}
			return Action{Kind: SpawnEach, Stage: st, Items: items}, false
		case st.Foreach != nil:
			items := f.items(l, st)
			if len(items) == 0 {
				l.state[st] = skills.Done
				t.cursor++
				continue
			}
			l.state[st] = skills.Running
			f.reset(l, st.Stages, true)
			l.out[st.Foreach.As] = items[0]
			l.stack = append(l.stack, &frame{stages: st.Stages, owner: st, items: items})
		case st.Repeat != nil:
			l.state[st] = skills.Running
			f.reset(l, st.Stages, true)
			l.out[st.Name] = map[string]any{skills.RoundField: 1}
			l.stack = append(l.stack, &frame{stages: st.Stages, owner: st, round: 1})
		}
	}
}

// items is a foreach's list less the ids it has already finished.
func (f *Flow) items(l *lane, st *skills.Stage) []map[string]any {
	stage, field, _ := strings.Cut(st.Foreach.In, ".")
	v, _ := f.get(l, stage, field)
	list, _ := v.([]any)
	var out []map[string]any
	for _, v := range list {
		item, ok := v.(map[string]any)
		if id, _ := item["id"].(string); ok && !l.done[st][id] {
			out = append(out, item)
		}
	}
	return out
}

// endPass ends one item of a foreach or one round of a repeat, moving to the next or out of the list.
// It stops with Paused when a repeat has run every round it may without its until holding.
func (f *Flow) endPass(l *lane, t *frame) (Action, bool) {
	owner := t.owner
	if owner.Foreach != nil {
		if l.done[owner] == nil {
			l.done[owner] = map[string]bool{}
		}
		id, _ := t.items[t.item]["id"].(string)
		l.done[owner][id] = true
		if t.item++; t.item < len(t.items) {
			t.cursor = 0
			f.reset(l, t.stages, true)
			l.out[owner.Foreach.As] = t.items[t.item]
			return Action{}, false
		}
		delete(l.out, owner.Foreach.As)
		l.leave()
		return Action{}, false
	}
	if f.holds(l, owner.Repeat.Until) {
		l.leave()
		return Action{}, false
	}
	if most := f.rounds(l, owner); t.round >= most {
		return Action{Kind: Paused, Stage: owner, Reason: fmt.Sprintf("%s ran %d of at most %d rounds without %s", owner.Name, t.round, most,
			strings.TrimPrefix(owner.Repeat.Until.Describe(), "when "))}, true
	}
	t.round++
	l.out[owner.Name] = map[string]any{skills.RoundField: t.round}
	t.cursor = 0
	f.reset(l, t.stages, true)
	return Action{}, false
}

func (f *Flow) rounds(l *lane, st *skills.Stage) int {
	n := st.Repeat.Max.N
	if ref := st.Repeat.Max.Ref; ref != "" {
		n, _ = f.inputs[ref].(int)
	}
	return n + l.extra[st]
}

// Extend grants the paused repeat one more round.
func (f *Flow) Extend(st *skills.Stage) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.root.extra[st]++
}

// Fail ends the flow as failed at the stage at the cursor.
func (f *Flow) Fail(reason string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail(f.root, reason)
}

func (f *Flow) fail(l *lane, reason string) {
	f.failed, f.failLane = reason, l.id
	f.failedAt = l.top().owner
	if st := l.current(); st != nil {
		f.failedAt = st
	}
}

// reset marks list's stages and every list inside them pending and forgets their output, in lane l.
// A foreach under them forgets its finished ids only with clearDone, for a list that runs again for a new item or round.
func (f *Flow) reset(l *lane, list []skills.Stage, clearDone bool) {
	for i := range list {
		st := &list[i]
		delete(l.state, st)
		delete(l.out, st.Name)
		if clearDone {
			delete(l.done, st)
			delete(l.fails, st)
			delete(f.missed, st)
		}
		f.reset(l, st.Stages, clearDone)
	}
}

func (f *Flow) holds(l *lane, c *skills.StageCondition) bool {
	switch {
	case c == nil:
		return true
	case c.Available != "":
		return f.available != nil && f.available(c.Available)
	}
	stage, field, _ := strings.Cut(c.Field, ".")
	v, ok := f.get(l, stage, field)
	if c.Input != "" {
		v, ok = f.inputs[c.Input], f.inputs[c.Input] != nil
	}
	var got any
	b, _ := json.Marshal(v)
	if !ok || json.Unmarshal(b, &got) != nil {
		return false
	}
	var want any
	_ = json.Unmarshal(c.Equals, &want)
	return reflect.DeepEqual(got, want)
}

// Finish takes out as the open checklist stage's output, refusing one its out: rejects, records waived, and moves past the stage.
func (f *Flow) Finish(raw json.RawMessage, waived []skills.Waiver) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.finish(f.root, raw, waived)
}

func (f *Flow) finish(l *lane, raw json.RawMessage, waived []skills.Waiver) error {
	st := l.current()
	if st == nil || st.Checklist == "" {
		return errors.New("no checklist stage is open")
	}
	var v map[string]any
	if len(st.Out) > 0 {
		if len(raw) == 0 || string(raw) == "null" {
			return fmt.Errorf("stage %s needs out, matching %s", st.Name, schemaText(st))
		}
		if err := json.Unmarshal(raw, &v); err != nil {
			return fmt.Errorf("out is not a JSON object: %w", err)
		}
		if err := validate(st, v); err != nil {
			return fmt.Errorf("out does not fit stage %s's schema %s: %w", st.Name, schemaText(st), err)
		}
		for _, k := range slices.Sorted(maps.Keys(st.Out)) {
			if err := f.screen("out."+k, st.Out[k], v[k]); err != nil {
				return err
			}
		}
		if err := f.checkLanes(st, v); err != nil {
			return err
		}
	}
	l.out[st.Name] = v
	for _, w := range waived {
		f.record(l, w.Step, w.Reason)
	}
	f.past(l, st, skills.Done)
	if f.holder == l {
		f.holder = nil
	}
	return nil
}

// past leaves st, at l's cursor, as state, and commits l at a commit stage.
func (f *Flow) past(l *lane, st *skills.Stage, state skills.State) {
	l.state[st] = state
	l.committed = l.committed || st.Commit
	l.top().cursor++
}

func (f *Flow) screen(at string, field skills.OutField, v any) error {
	if field.Format == skills.FormatCommand && f.refuse != nil {
		s, _ := v.(string)
		if why := f.refuse(s); why != "" {
			return fmt.Errorf("%s is a command alux would refuse to run: %s", at, why)
		}
	}
	if items, ok := v.([]any); ok && field.Items != nil {
		for i, item := range items {
			if err := f.screen(fmt.Sprintf("%s[%d]", at, i), *field.Items, item); err != nil {
				return err
			}
		}
	}
	if obj, ok := v.(map[string]any); ok {
		for _, k := range slices.Sorted(maps.Keys(field.Properties)) {
			if err := f.screen(at+"."+k, field.Properties[k], obj[k]); err != nil {
				return err
			}
		}
	}
	return nil
}

// Started marks the spawn stage at the cursor as waiting for its subagent.
func (f *Flow) Started() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.root.state[f.root.current()] = skills.Running
}

// Landed records waived, the waivers of the subagent run that the spawn stage at the cursor started, under that stage.
func (f *Flow) Landed(waived []skills.Waiver) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, w := range waived {
		f.record(f.root, w.Step, w.Reason)
	}
}

// StartedEach marks items ids of the parallel foreach at the cursor as running.
func (f *Flow) StartedEach(ids []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.root
	st := r.current()
	f.running[st] = map[string]bool{}
	for _, id := range ids {
		f.running[st][id] = true
	}
	r.state[st], r.state[&st.Stages[0]] = skills.Running, skills.Running
}

// LandedItem records how item id of the parallel foreach at the cursor went, with its run's waivers when it passed, and
// reports whether it was the last to land. Once all are in, any that failed stop the flow at the foreach for Retry, which
// runs only those again, or Waive; a strict spawn fails the flow, with the error returned.
func (f *Flow) LandedItem(id string, passed bool, waived []skills.Waiver) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.root
	st := r.current()
	if st == nil || !f.running[st][id] {
		return false, nil
	}
	delete(f.running[st], id)
	if passed {
		if r.done[st] == nil {
			r.done[st] = map[string]bool{}
		}
		r.done[st][id] = true
		for _, w := range waived {
			f.recordItem(r, id, w.Step, w.Reason)
		}
	} else {
		f.missed[st] = append(f.missed[st], id)
	}
	if len(f.running[st]) > 0 {
		return false, nil
	}
	missed, inner := f.missed[st], &st.Stages[0]
	delete(f.missed, st)
	if len(missed) == 0 {
		return true, nil
	}
	r.fails[inner]++
	why := fmt.Sprintf("%s did not land complete for %s", inner.Name, strings.Join(missed, ", "))
	if inner.Strict {
		f.failed, f.failedAt, f.failLane = why, inner, ""
		return true, errors.New(why)
	}
	delete(r.state, inner)
	f.stops = append(f.stops, stop{lane: r, st: st, reason: why})
	delete(r.state, st)
	return true, nil
}

// Ran records how the run or spawn stage at the cursor went. A failure reopens its on_fail stage, in its own list or one
// around it, returning its name, until the stage has failed max times. Without on_fail, at max, or with on_fail not open,
// the flow stops at the stage for Retry or Waive, returning ("", nil); a strict stage fails the flow with the error returned.
func (f *Flow) Ran(passed bool) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ran(f.root, passed)
}

// ran is Ran for l. An on_fail whose stage is outside the lane counts the failure for every lane together and drains the
// lanes, returning the stage it reopens once they have drained; while they drain, a failure is only counted.
func (f *Flow) ran(l *lane, passed bool) (string, error) {
	st := l.current()
	if passed {
		f.past(l, st, skills.Done)
		return "", nil
	}
	k, back := find(l.stack, st.OnFail)
	counts := l.fails
	leaves := false
	if rk, _ := find(f.root.stack, st.OnFail); st.OnFail != "" && k < 0 && l != f.root && rk >= 0 {
		leaves, counts = true, f.root.fails
	}
	counts[st]++
	if f.draining != "" {
		delete(l.state, st)
		return f.draining, nil
	}
	why := ""
	switch n := counts[st]; {
	case st.OnFail == "":
		why = st.Name + " failed"
	case st.Max > 0 && n >= st.Max:
		why = fmt.Sprintf("%s failed %d times, its max", st.Name, n)
	}
	switch {
	case why != "":
		return "", f.stop(l, st, why)
	case k >= 0:
		f.rewind(l, k, back)
		return st.OnFail, nil
	case leaves:
		f.draining, f.queue = st.OnFail, nil
		delete(l.state, st)
		return st.OnFail, nil
	}
	return "", f.stop(l, st, fmt.Sprintf("%s failed and its on_fail %s is not open", st.Name, st.OnFail))
}

// find is the frame of stack, innermost first, holding a stage called name at or before its cursor, and that stage's index; -1 for none.
func find(stack []*frame, name string) (int, int) {
	for k := len(stack) - 1; k >= 0; k-- {
		fr := stack[k]
		if back := slices.IndexFunc(fr.stages[:fr.cursor+1], func(s skills.Stage) bool { return s.Name == name }); back >= 0 {
			return k, back
		}
	}
	return -1, -1
}

// rewind moves l's cursor back to stage back of frame k, dropping the lists inside it and resetting the stages it passes over.
func (f *Flow) rewind(l *lane, k, back int) {
	fr := l.stack[k]
	l.stack = l.stack[:k+1]
	f.forget(l, k, fr.stages[back:fr.cursor+1])
	f.reset(l, fr.stages[back:fr.cursor+1], false)
	fr.cursor = back
}

// stop fails the flow at a strict stage and otherwise leaves the cursor on st, stopped, returning nil.
func (f *Flow) stop(l *lane, st *skills.Stage, why string) error {
	if st.Strict {
		f.failed, f.failedAt, f.failLane = why, st, l.id
		return errors.New(why)
	}
	f.stops = append(f.stops, stop{lane: l, st: st, reason: why})
	// A failed spawn is still marked Running, which would leave a retried one Waiting forever.
	delete(l.state, st)
	return nil
}

// Retry clears a stop so that Next makes the stopped stage again.
func (f *Flow) Retry() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.retry()
}

func (f *Flow) retry() {
	switch {
	case len(f.stops) > 0:
		f.stops = f.stops[1:]
	case f.blocked != nil:
		f.blocked.unblocked = true
		f.blocked = nil
	}
}

// Waive moves past the stopped stage as Waived for reason, with out standing in for every field of it that a later stage reads.
func (f *Flow) Waive(reason string, out map[string]any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.waive(reason, out)
}

func (f *Flow) waive(reason string, out map[string]any) error {
	if len(f.stops) == 0 {
		if f.blocked == nil {
			return errors.New("no stage is stopped")
		}
		f.waiveLane(f.blocked, reason)
		return nil
	}
	l, st := f.stops[0].lane, f.stops[0].st
	var missing []string
	for _, k := range f.skill.Reads(st.Name) {
		if _, ok := out[k]; !ok {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("later stages read stage %s's fields, so waiving it needs out with %s", st.Name, strings.Join(missing, ", "))
	}
	for _, k := range f.skill.Reads(st.Name) {
		v, err := readAs(st, k, out[k])
		if err != nil {
			return err
		}
		out[k] = v
	}
	l.out[st.Name] = out
	f.stops = f.stops[1:]
	f.record(l, "", reason)
	f.past(l, st, skills.Waived)
	if l != f.root {
		l.waived = true
	}
	return nil
}

// readAs is v as later stages read st's field: per its out schema, text as a string, an int capture as an integer.
func readAs(st *skills.Stage, field string, v any) (any, error) {
	want := skills.OutField{Type: "string"}
	switch {
	case st.Out[field].Type != "":
		want = st.Out[field]
	case st.Run != nil && st.Run.Capture[field].Type == "int":
		want = skills.OutField{Type: "integer"}
	}
	schema := fieldSchema(want)
	if err := fits(schema, v); err != nil {
		b, _ := json.Marshal(schema)
		return nil, fmt.Errorf("out.%s must fit %s, as later stages read it: %w", field, b, err)
	}
	if n, ok := v.(float64); ok && want.Type == "integer" {
		return int(n), nil
	}
	return v, nil
}

// Fails is how many times stage has failed in this run.
func (f *Flow) Fails(st *skills.Stage) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.root.fails[st]
}

// laneStage is a stage as one lane runs it.
type laneStage struct {
	lane string
	st   *skills.Stage
}

// Result is each stage's state, nested stages named <container>.<stage>; it is complete only once the flow's own list is done.
// Each lane of a parallel foreach adds its own nodes, named <foreach>[<id>].<stage>.
func (f *Flow) Result() skills.Result {
	f.mu.Lock()
	defer f.mu.Unlock()
	res := skills.Result{Complete: f.failed == "" && len(f.root.stack) == 1 && f.root.current() == nil}
	waived := map[laneStage]int{}
	for _, w := range f.waivers {
		res.Waivers = append(res.Waivers, w.Waiver)
		waived[laneStage{w.lane, w.path[len(w.path)-1]}]++
	}
	f.nodes(&res, f.root, "", f.skill.Stages, waived)
	res.Edges = f.laneEdges(f.skill.StageEdges())
	return res
}

// laneEdges is static with each lane of a parallel foreach drawn as its own row: forking from the foreach, its stages'
// edges renamed into the lane, joining at the stages after the foreach, and an "after" edge from each lane it waits on.
func (f *Flow) laneEdges(static []skills.Edge) []skills.Edge {
	if len(f.lanes) == 0 {
		return static
	}
	owner := f.lanes[0].stack[0].owner
	var p string
	f.skill.Walk(func(path string, st *skills.Stage) {
		if st == owner {
			p = path
		}
	})
	inside := func(name string) bool { return strings.HasPrefix(name, p+".") }
	var out, joins []skills.Edge
	for _, e := range static {
		switch {
		case e.From == p && !inside(e.To) && e.To != p && !e.Dashed:
			joins = append(joins, e)
		case !inside(e.From) && !inside(e.To):
			out = append(out, e)
		}
	}
	first, last := "."+owner.Stages[0].Name, "."+owner.Stages[len(owner.Stages)-1].Name
	running := map[string]bool{}
	for _, l := range f.lanes {
		running[l.id] = true
	}
	for _, l := range f.lanes {
		lp := p + "[" + l.id + "]"
		into := func(name string) string {
			if inside(name) {
				return lp + strings.TrimPrefix(name, p)
			}
			return name
		}
		for _, e := range static {
			switch {
			case e.From == p && inside(e.To), inside(e.From) && e.To != p:
				out = append(out, skills.Edge{From: into(e.From), To: into(e.To), Label: e.Label, Dashed: e.Dashed})
			case inside(e.From) && e.To == p:
				for _, j := range joins {
					label := ""
					if e.Dashed {
						label = e.Label
					}
					out = append(out, skills.Edge{From: into(e.From), To: j.To, Label: label, Dashed: e.Dashed})
				}
			}
		}
		for _, dep := range after(owner, l.stack[0].items[0]) {
			if running[dep] {
				out = append(out, skills.Edge{From: p + "[" + dep + "]" + last, To: lp + first, Label: "after"})
			}
		}
	}
	return out
}

// nodes appends the nodes of list and every list inside it as lane l runs them.
func (f *Flow) nodes(res *skills.Result, l *lane, prefix string, list []skills.Stage, waived map[laneStage]int) {
	progress := map[*skills.Stage]string{}
	frames := map[*skills.Stage]*frame{}
	for _, fr := range l.stack[1:] {
		frames[fr.owner] = fr
		if fr.owner.Foreach != nil {
			id, _ := fr.items[fr.item]["id"].(string)
			progress[fr.owner] = fmt.Sprintf("item %d of %d: %s", fr.item+1, len(fr.items), id)
		} else {
			progress[fr.owner] = fmt.Sprintf("round %d of %d", fr.round, f.rounds(l, fr.owner))
		}
	}
	stopped := map[*skills.Stage]string{}
	for _, s := range slices.Backward(f.stops) {
		if s.lane == l {
			stopped[s.st] = s.reason
		}
	}
	var walk func(prefix string, list []skills.Stage)
	walk = func(prefix string, list []skills.Stage) {
		for i := range list {
			st := &list[i]
			state, ok := l.state[st]
			if !ok {
				state = skills.Pending
			}
			n := skills.NodeResult{Name: prefix + st.Name, State: state, At: -1, Waived: waived[laneStage{l.id, st}], Fails: l.fails[st], Lane: l.id}
			if fr := frames[st]; fr != nil && st.Foreach != nil {
				n.Item, n.Items = fr.item+1, len(fr.items)
			} else if fr != nil {
				n.Round, n.Rounds = fr.round, f.rounds(l, st)
			}
			why, stop := stopped[st]
			if stop {
				n.Stopped = why
			}
			if p := progress[st]; p != "" {
				n.Missing = append(n.Missing, p)
			}
			if ids := f.running[st]; len(ids) > 0 && l == f.root {
				n.Missing = append(n.Missing, "running: "+strings.Join(slices.Sorted(maps.Keys(ids)), ", "))
			}
			if k := l.fails[st]; k > 0 {
				n.Missing = append(n.Missing, fmt.Sprintf("failed %d time(s)", k))
			}
			if l != f.root && st == l.current() {
				n.Model = l == f.holder
				n.Queued = slices.Index(f.queue, l) + 1
			}
			if st == f.failedAt && f.failLane == l.id {
				n.Missing = append(n.Missing, f.failed)
			}
			if stop {
				n.Missing = append(n.Missing, "stopped: "+why)
			}
			res.Nodes = append(res.Nodes, n)
			walk(prefix+st.Name+".", st.Stages)
			if l != f.root {
				continue
			}
			for _, ln := range f.lanes {
				if ln.stack[0].owner == st {
					f.nodes(res, ln, prefix+st.Name+"["+ln.id+"].", st.Stages, waived)
				}
			}
		}
	}
	walk(prefix, list)
}

// OutSchema is the JSON schema a checklist stage's out must fit, or nil for a stage with no out.
func OutSchema(st *skills.Stage) map[string]any {
	if len(st.Out) == 0 {
		return nil
	}
	props := map[string]any{}
	for k, field := range st.Out {
		props[k] = fieldSchema(field)
	}
	return map[string]any{
		"type":                 "object",
		"properties":           props,
		"required":             slices.Sorted(maps.Keys(st.Out)),
		"additionalProperties": false,
	}
}

func fieldSchema(f skills.OutField) map[string]any {
	m := map[string]any{"type": f.Type}
	if len(f.Enum) > 0 {
		m["enum"] = f.Enum
	}
	if f.Items != nil {
		m["items"] = fieldSchema(*f.Items)
	}
	if f.MinItems != nil {
		m["minItems"] = *f.MinItems
	}
	if len(f.Properties) > 0 {
		props := map[string]any{}
		for k, p := range f.Properties {
			props[k] = fieldSchema(p)
		}
		m["properties"], m["required"], m["additionalProperties"] = props, slices.Sorted(maps.Keys(f.Properties)), false
	}
	return m
}

func schemaText(st *skills.Stage) string {
	b, _ := json.Marshal(OutSchema(st))
	return string(b)
}

// CommandFields names the out fields of st that must be commands alux would run, at any depth.
func CommandFields(st *skills.Stage) []string {
	var out []string
	var walk func(at string, f skills.OutField)
	walk = func(at string, f skills.OutField) {
		if f.Format == skills.FormatCommand {
			out = append(out, at)
		}
		if f.Items != nil {
			walk(at+"[]", *f.Items)
		}
		for _, k := range slices.Sorted(maps.Keys(f.Properties)) {
			walk(at+"."+k, f.Properties[k])
		}
	}
	for _, k := range slices.Sorted(maps.Keys(st.Out)) {
		walk(k, st.Out[k])
	}
	return out
}

func validate(st *skills.Stage, v map[string]any) error {
	return fits(OutSchema(st), v)
}

func fits(schema map[string]any, v any) error {
	data, err := json.Marshal(schema)
	if err != nil {
		return err
	}
	var s jsonschema.Schema
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	r, err := s.Resolve(nil)
	if err != nil {
		return err
	}
	var instance any
	data, _ = json.Marshal(v)
	_ = json.Unmarshal(data, &instance)
	return r.Validate(instance)
}

// Param is finish_stage, offered for the whole session so the tool list never changes as stages open and close.
func Param() anthropic.ToolUnionParam {
	return anthropic.ToolUnionParam{OfTool: &anthropic.ToolParam{
		Name: Tool,
		Description: anthropic.String("End the open stage of a skill flow and move to the next. Make it the only tool call in its message. " +
			"alux refuses while a required step of the stage has no evidence from calls made since the stage opened, or while out " +
			"does not fit the stage's out schema. alux then runs the stages it does itself and returns their output with the next " +
			"stage's steps. A step or failed stage whose check is too strict for the case at hand can be waived in waive with a reason, " +
			"which alux records and reports; waiving a stage whose fields later stages read needs out giving those fields. " +
			"Call it only while a flow is open; with none open it returns an error."),
		InputSchema: anthropic.ToolInputSchemaParam{
			Properties: map[string]any{
				"out":   map[string]any{"type": "object", "description": "The stage's output, matching the out schema its steps gave. Leave it out for a stage with none."},
				"waive": WaiveParam(),
			},
		},
	}}
}

// WaiveParam is the waive input finish_skill and finish_stage take.
func WaiveParam() map[string]any {
	return map[string]any{
		"type":        "array",
		"description": "Steps to close without their evidence, or a failed stage to move past, each with why.",
		"items": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"step": map[string]any{"type": "string", "description": "The step's name as the refusal lists it, or the name of the stopped stage."},
				"reason": map[string]any{"type": "string", "description": "Why closing the step without its evidence, or moving past the " +
					"failed stage, is right for this case. alux reports it with the run."},
			},
			"required": []string{"step", "reason"},
		},
	}
}
