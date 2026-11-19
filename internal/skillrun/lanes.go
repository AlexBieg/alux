package skillrun

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/alexbieg/alux/internal/flow"
	"github.com/alexbieg/alux/internal/skills"
)

// The states a lane of a parallel foreach is told in, in the brief and by /skills lanes.
const (
	laneOpen     = "open"
	laneRunning  = "running"
	laneModel    = "waiting for the model"
	laneAfter    = "waiting on after"
	laneStopped  = "stopped"
	laneFinished = "finished"
)

// laneBound is the flow's bound run with ${stage.field} read as lane reads it.
func (r *run) laneBound(lane string) *skills.Run {
	if lane == "" {
		return r.bound
	}
	b := *r.bound
	b.Stage = r.flow.ValueIn(lane)
	return &b
}

// stageName is st as lane runs it, named as its waivers are: the lane's foreach with [lane], and each list around st with its pass.
func (r *run) stageName(lane string, st *skills.Stage) string {
	if lane == "" {
		return st.Name
	}
	value := r.flow.ValueIn(lane)
	path := stagePath(r.skill.Stages, st)
	var parts []string
	for i, s := range path {
		part := s.Name
		switch inner := i < len(path)-1; {
		case s.Lanes():
			part += "[" + lane + "]"
		case inner && s.Foreach != nil:
			if id, ok := value(s.Foreach.As, "id"); ok {
				part += fmt.Sprintf("[%v]", id)
			}
		case inner && s.Repeat != nil:
			if n, ok := value(s.Name, skills.RoundField); ok {
				part += fmt.Sprintf("#%v", n)
			}
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, ".")
}

// stagePath is the stages from list down to st, st last; nil when st is not in list.
func stagePath(list []skills.Stage, st *skills.Stage) []*skills.Stage {
	for i := range list {
		s := &list[i]
		if s == st {
			return []*skills.Stage{s}
		}
		if p := stagePath(s.Stages, st); p != nil {
			return append([]*skills.Stage{s}, p...)
		}
	}
	return nil
}

// eachOf is the parallel foreach st runs in, or nil.
func (r *run) eachOf(st *skills.Stage) *skills.Stage {
	for _, s := range stagePath(r.skill.Stages, st) {
		if s.Lanes() {
			return s
		}
	}
	return nil
}

func within(list []skills.Stage, name string) bool {
	return slices.ContainsFunc(list, func(s skills.Stage) bool { return s.Name == name || within(s.Stages, name) })
}

// noteDrain traces the drain that begins when st, in lane, sent the flow back to a stage outside the lane.
func (h *Host) noteDrain(r *run, lane string, st *skills.Stage, back string) {
	each := r.eachOf(st)
	if lane == "" || back == "" || each == nil || within(each.Stages, back) {
		return
	}
	h.mu.Lock()
	started := r.drain.stage == ""
	if started {
		r.drain.stage, r.drain.lane = back, lane
	}
	h.mu.Unlock()
	if started {
		h.trace(r, lane, r.stageName(lane, st), "", "drain start")
	}
}

// noteDrainEnd traces the end of a drain once the stage it reopens is open.
func (h *Host) noteDrainEnd(r *run, act flow.Action) {
	h.mu.Lock()
	d := r.drain
	ended := d.stage != "" && act.Lane == "" && act.Stage.Name == d.stage
	if ended {
		r.drain.stage, r.drain.lane = "", ""
	}
	h.mu.Unlock()
	if ended {
		h.trace(r, d.lane, d.stage, "", "drain end")
	}
}

// noteEpochs traces a reset for each lane acts show at a later epoch than it was last seen at.
func (h *Host) noteEpochs(r *run, acts []flow.Action) {
	for _, a := range acts {
		if a.Lane == "" {
			continue
		}
		h.mu.Lock()
		was, seen := r.epochs[a.Lane]
		if r.epochs == nil {
			r.epochs = map[string]int{}
		}
		r.epochs[a.Lane] = a.Epoch
		h.mu.Unlock()
		if seen && a.Epoch > was {
			h.trace(r, a.Lane, r.stageName(a.Lane, a.Stage), "", "reset")
		}
	}
}

// laneLog is the run's lanes.log, in the run dir a flow's ${RUN} names: <state>/skills/<flow>/<start>.
func (h *Host) laneLog(r *run) string {
	return filepath.Join(h.home(), skills.ReportRoot, r.skill.Name, r.bound.Now().Format("20060102T150405Z"), "lanes.log")
}

// trace appends one line for an event of lane to lanes.log: time, lane, stage, call id and event, tab-separated.
// The flow's own cursor is not a lane, so its events are not traced; a trace that cannot be written is dropped.
func (h *Host) trace(r *run, lane, stage, call, event string) {
	if lane == "" {
		return
	}
	if call == "" {
		call = "-"
	}
	r.traceMu.Lock()
	defer r.traceMu.Unlock()
	if r.last == nil {
		r.last = map[string]string{}
	}
	r.last[lane] = event
	path := h.laneLog(r)
	if os.MkdirAll(filepath.Dir(path), 0o755) != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s\t%s\t%s\t%s\t%s\n", h.now().UTC().Format(time.RFC3339), lane, stage, call, event)
}

// traceOnce is trace for an event seen on every look at the flow, written only when it is not already lane's last.
func (h *Host) traceOnce(r *run, lane, stage, event string) {
	r.traceMu.Lock()
	again := r.last[lane] == event
	r.traceMu.Unlock()
	if !again {
		h.trace(r, lane, stage, "", event)
	}
}

// laneState is one lane as the brief and /skills lanes tell it; run is its outstanding spawn's subagent run, 0 for none.
type laneState struct {
	id, state, stage string
	run              int
}

// laneStates is every lane of each that the flow's result shows, in item order, and how many items each has.
// The engine does not expose its model queue, so a lane with no spawn out, no stop and no unfinished after waits for the model.
func (h *Host) laneStates(r *run, each *skills.Stage) ([]laneState, int) {
	var prefix string
	r.skill.Walk(func(path string, st *skills.Stage) {
		if st == each {
			prefix = path
		}
	})
	nodes := map[string]skills.NodeResult{}
	for _, n := range r.flow.Result().Nodes {
		nodes[n.Name] = n
	}
	stage, field, _ := strings.Cut(each.Foreach.In, ".")
	v, _ := r.flow.Value(stage, field)
	list, _ := v.([]any)
	h.mu.Lock()
	opened := r.opened
	spawns := map[string]*laneSpawn{}
	for _, sp := range r.spawned {
		spawns[sp.lane] = sp
	}
	h.mu.Unlock()

	type seen struct {
		laneState
		after    []string
		finished bool
	}
	var lanes []seen
	done := map[string]bool{}
	for _, x := range list {
		item, _ := x.(map[string]any)
		id, _ := item["id"].(string)
		var leaves []skills.NodeResult
		var walk func(at string, list []skills.Stage)
		walk = func(at string, list []skills.Stage) {
			for i := range list {
				n, ok := nodes[at+list[i].Name]
				switch {
				case len(list[i].Stages) > 0:
					walk(at+list[i].Name+".", list[i].Stages)
				case ok:
					leaves = append(leaves, n)
				}
			}
		}
		walk(prefix+"["+id+"].", each.Stages)
		if id == "" || len(leaves) == 0 {
			continue
		}
		l := seen{laneState: laneState{id: id}, finished: true}
		for _, n := range leaves {
			if n.Stopped != "" {
				l.state = laneStopped
			}
			if n.State != skills.Done && n.State != skills.Skipped && n.State != skills.Waived && l.finished {
				l.finished, l.stage = false, n.Name
			}
		}
		if deps, ok := item[each.Foreach.After].([]any); ok {
			for _, d := range deps {
				if s, ok := d.(string); ok {
					l.after = append(l.after, s)
				}
			}
		}
		done[id] = l.finished
		lanes = append(lanes, l)
	}
	var out []laneState
	for _, l := range lanes {
		sp := spawns[l.id]
		switch {
		case opened != nil && opened.Lane == l.id:
			l.state, l.stage = laneOpen, r.stageName(l.id, opened.Stage)
		case sp != nil:
			l.state, l.stage, l.run = laneRunning, r.stageName(l.id, sp.stage), sp.runID
		case l.state == laneStopped:
		case l.finished:
			l.state = laneFinished
		case slices.ContainsFunc(l.after, func(id string) bool { return !done[id] }):
			l.state = laneAfter
		default:
			l.state = laneModel
		}
		out = append(out, l.laneState)
	}
	return out, len(list)
}

// laneNote is the brief's note on the lane act opens: its item, and every other unfinished lane's state.
func (h *Host) laneNote(r *run, act flow.Action) string {
	lanes, items := h.laneStates(r, r.eachOf(act.Stage))
	note := fmt.Sprintf("item %s of %d", act.Lane, items)
	var others []string
	for _, l := range lanes {
		if l.id == act.Lane || l.state == laneFinished {
			continue
		}
		others = append(others, l.id+" "+l.state)
		if l.state == laneModel {
			h.traceOnce(r, l.id, l.stage, laneModel)
		}
	}
	if len(others) > 0 {
		note += "; " + strings.Join(others, ", ")
	}
	return note
}

// Lanes is /skills lanes: each lane of the open flow's parallel foreach with its state, stage and outstanding run.
// With "abandon <id>" it waives that lane and stops its spawn instead.
func (h *Host) Lanes(args string) (string, error) {
	h.mu.Lock()
	r := h.open
	h.mu.Unlock()
	if r == nil || r.flow == nil {
		return "", errors.New("no flow is running")
	}
	var lanes []laneState
	r.skill.Walk(func(_ string, st *skills.Stage) {
		if st.Lanes() && lanes == nil {
			lanes, _ = h.laneStates(r, st)
		}
	})
	if lanes == nil {
		return "", errors.New("the flow has no lanes running")
	}
	verb, id, _ := strings.Cut(strings.TrimSpace(args), " ")
	switch verb {
	case "":
		var b strings.Builder
		for _, l := range lanes {
			fmt.Fprintf(&b, "%s: %s", l.id, l.state)
			if l.stage != "" {
				fmt.Fprintf(&b, " at %s", l.stage)
			}
			if l.run != 0 {
				fmt.Fprintf(&b, ", run %d", l.run)
			}
			b.WriteString("\n")
		}
		return strings.TrimSuffix(b.String(), "\n"), nil
	case "abandon":
		return h.abandon(r, lanes, strings.TrimSpace(id))
	}
	return "", fmt.Errorf("unknown argument %s; /skills lanes lists the lanes, /skills lanes abandon <id> waives one", verb)
}

// abandon waives lane id where it is and stops its outstanding spawn, whose landing is then ignored as stale.
func (h *Host) abandon(r *run, lanes []laneState, id string) (string, error) {
	i := slices.IndexFunc(lanes, func(l laneState) bool { return l.id == id })
	switch {
	case i < 0:
		return "", fmt.Errorf("no lane %q", id)
	case lanes[i].run != 0 && h.Stop == nil:
		return "", errors.New("this agent cannot stop subagents")
	}
	l := lanes[i]
	h.mu.Lock()
	epoch := r.epochs[id]
	for _, sp := range r.spawned {
		if sp.lane == id {
			epoch = sp.epoch
		}
	}
	h.mu.Unlock()
	if err := r.flow.AbandonIn(id, epoch, "abandoned by the user"); err != nil {
		return "", err
	}
	h.trace(r, id, l.stage, "-", "abandon")
	text := fmt.Sprintf("Abandoned lane %s at %s: alux recorded it as waived and moves on without it.", id, l.stage)
	if l.run != 0 {
		if err := h.Stop(l.run); err != nil {
			text += fmt.Sprintf(" Stopping run %d failed (%v); its landing will be ignored.", l.run, err)
		} else {
			text += fmt.Sprintf(" Stopped run %d; its landing will be ignored.", l.run)
		}
	}
	text += fmt.Sprintf(" To drop its work, run jj log -r 'bookmarks()' to find lane %s's bookmark, then jj abandon its change and jj bookmark delete it.", id)
	h.mu.Lock()
	r.leading = true
	h.mu.Unlock()
	h.changed()
	return text, nil
}
