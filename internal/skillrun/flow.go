package skillrun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/alexbieg/alux/internal/agent"
	"github.com/alexbieg/alux/internal/flow"
	"github.com/alexbieg/alux/internal/shell"
	"github.com/alexbieg/alux/internal/skills"
	"github.com/anthropics/anthropic-sdk-go"
)

// startFlow opens a flow once every checklist it names loads and can run here, and takes it to its first checklist stage.
// Opening run stages wait for lead, so they run inside a turn that can be stopped and can ask the user.
func (h *Host) startFlow(bound *skills.Run, by Starter, offered, tools []string) (string, error) {
	s := bound.Skill
	lists, err := h.loadChecklists(s, bound, offered)
	if err != nil {
		return "", err
	}
	r := &run{
		skill:      s,
		flow:       flow.New(s, bound.Inputs, func(t string) bool { return slices.Contains(tools, t) }, agent.CommandRefusal),
		bound:      bound,
		checklists: lists,
		tools:      tools,
		by:         by,
		env:        skills.LiveEnv(tools),
	}
	bound.Stage = r.flow.Value
	h.mu.Lock()
	if h.open != nil {
		h.mu.Unlock()
		return "", fmt.Errorf("skill %s is still running", h.open.skill.Name)
	}
	h.open = r
	h.mu.Unlock()
	if slices.ContainsFunc(r.flow.Actions(), func(a flow.Action) bool { return a.Kind == flow.Run || a.Kind == flow.Spawn }) {
		h.mu.Lock()
		r.leading = true
		h.mu.Unlock()
		h.changed()
		return flowBrief(bound), nil
	}
	brief := flowBrief(bound) + "\n\n" + h.advance(context.Background(), r, agent.Callbacks{})
	h.settle(r)
	return brief, nil
}

// lead makes the open flow's opening run stages under the turn's ctx and callbacks, once, and returns what happened.
func (h *Host) lead(ctx context.Context, cb agent.Callbacks) string {
	h.mu.Lock()
	r := h.open
	if r == nil || !r.leading || r.opened != nil {
		h.mu.Unlock()
		return ""
	}
	r.leading = false
	notes := r.landed
	r.landed = nil
	h.mu.Unlock()
	text := h.advance(ctx, r, cb)
	h.settle(r)
	return strings.Join(append(notes, text), "\n\n")
}

// Leading reports whether the open flow waits for a turn to move on in, as it does once a spawn lands with no checklist open.
func (h *Host) Leading() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.open != nil && h.open.leading && h.open.opened == nil
}

// laneSpawn is the lane, epoch and stage a spawn call was dispatched for, and its subagent run once it started.
type laneSpawn struct {
	lane  string
	epoch int
	stage *skills.Stage
	runID int
}

// startSpawn starts the subagent of the spawn act is for in the background, and says what happened; Land moves the flow on when it ends.
func (h *Host) startSpawn(ctx context.Context, r *run, act flow.Action, cb agent.Callbacks) string {
	st, name := act.Stage, r.stageName(act.Lane, act.Stage)
	err := h.dispatchSpawn(ctx, r, act, cb)
	if err == nil {
		h.changed()
		return fmt.Sprintf("[alux started stage %s: %s is running %s in the background]", name, st.Spawn.Agent, st.Spawn.Run)
	}
	if errors.Is(err, flow.ErrStale) {
		return h.ignored(r, act.Lane, name, "", "start")
	}
	back, ferr := r.flow.RanIn(act.Lane, act.Epoch, false)
	if errors.Is(ferr, flow.ErrStale) {
		return h.ignored(r, act.Lane, name, "", "start")
	}
	h.noteDrain(r, act.Lane, st, back)
	h.changed()
	verdict := "the flow has failed"
	switch {
	case ferr == nil && back != "":
		verdict = "alux reopened " + back
	case ferr == nil:
		verdict = "the flow stopped at it"
	}
	return fmt.Sprintf("[alux could not start stage %s (%s running %s): %v; %s]", name, st.Spawn.Agent, st.Spawn.Run, err, verdict)
}

// dispatchSpawn starts the subagent of the spawn act is for, its inputs, change and base read as act's lane reads them.
func (h *Host) dispatchSpawn(ctx context.Context, r *run, act flow.Action, cb agent.Callbacks) error {
	if h.Dispatch == nil {
		return errors.New("this agent cannot start subagents")
	}
	st := act.Stage
	inputs, change, base, err := r.laneBound(act.Lane).FillSpawn(st.Spawn)
	if err != nil {
		return err
	}
	if err := r.flow.StartedIn(act.Lane, act.Epoch); err != nil {
		return err
	}
	h.mu.Lock()
	h.stepN++
	id := fmt.Sprintf("%s%d", stepPrefix, h.stepN)
	if r.spawned == nil {
		r.spawned = map[string]*laneSpawn{}
	}
	sp := &laneSpawn{lane: act.Lane, epoch: act.Epoch, stage: st}
	r.spawned[id] = sp
	h.mu.Unlock()
	task := fmt.Sprintf("Run the %s skill. alux started it for stage %s of the %s flow.", st.Spawn.Run, r.stageName(act.Lane, st), r.skill.Name)
	runID, err := h.Dispatch(ctx, agent.Call{ID: id, Name: "dispatch"}, st.Spawn.Agent, st.Spawn.Run, inputs, change, base, task, cb)
	h.mu.Lock()
	if err != nil {
		delete(r.spawned, id)
	} else {
		sp.runID = runID
	}
	h.mu.Unlock()
	if err == nil {
		h.trace(r, act.Lane, r.stageName(act.Lane, st), id, "start")
	}
	return err
}

// landSpawn moves the open flow past a spawn stage whose subagent has ended, and reports whether call was one.
// The flow moves on in the next turn, since a landing arrives outside any turn, and only once something can move.
func (h *Host) landSpawn(call agent.Call, failed bool, check *skills.SkillCheck) bool {
	h.mu.Lock()
	r := h.open
	if r == nil || r.flow == nil {
		h.mu.Unlock()
		return false
	}
	sp, ok := r.spawned[call.ID]
	if !ok {
		h.mu.Unlock()
		return false
	}
	delete(r.spawned, call.ID)
	h.mu.Unlock()
	st, name := sp.stage, r.stageName(sp.lane, sp.stage)
	complete := !failed && check != nil && check.Finished
	var wrote error
	if complete && st.Spawn.Report != "" {
		if wrote = h.writeReport(r.laneBound(sp.lane).Expand(st.Spawn.Report), check.Report); wrote != nil {
			complete = false
		}
	}
	var err error
	if complete {
		err = r.flow.LandedIn(sp.lane, sp.epoch, check.Waivers)
	}
	back := ""
	if err == nil {
		back, err = r.flow.RanIn(sp.lane, sp.epoch, complete)
	}
	if errors.Is(err, flow.ErrStale) {
		note := h.ignored(r, sp.lane, name, call.ID, "landing")
		h.mu.Lock()
		r.landed = append(r.landed, note)
		h.mu.Unlock()
		return true
	}
	h.trace(r, sp.lane, name, call.ID, "land")
	h.noteDrain(r, sp.lane, st, back)
	verdict := "landed complete"
	switch {
	case complete && len(check.Waivers) > 0:
		verdict += withWaivers(check.Waivers)
	case err != nil:
		verdict = "did not land complete, so the flow failed"
	case !complete && back == "":
		verdict = "did not land complete, so the flow stopped at it"
	case back != "":
		verdict = fmt.Sprintf("did not land complete (%d of at most %s), so alux reopened %s", r.flow.FailsIn(sp.lane, st), most(st.Max), back)
	}
	if wrote != nil {
		verdict += "; alux could not write its report: " + wrote.Error()
	}
	moves := slices.ContainsFunc(r.flow.Actions(), func(a flow.Action) bool { return a.Kind != flow.Waiting })
	h.mu.Lock()
	r.landed = append(r.landed, fmt.Sprintf("[alux: stage %s (%s running %s) %s]", name, st.Spawn.Agent, st.Spawn.Run, verdict))
	r.leading = r.leading || moves
	h.mu.Unlock()
	h.changed()
	return true
}

// ignored logs a call made for a lane that has started again since, and says what alux ignored.
func (h *Host) ignored(r *run, lane, name, call, what string) string {
	h.trace(r, lane, name, call, "ignored")
	return fmt.Sprintf("[alux ignored the %s of stage %s: lane %s has started again since]", what, name, lane)
}

// writeReport writes a landed spawn's report to path, which must be under the skill runs' state dir.
func (h *Host) writeReport(path, report string) error {
	root := filepath.Join(h.home(), skills.ReportRoot)
	path = filepath.Clean(path)
	if !strings.HasPrefix(path, root+string(filepath.Separator)) {
		return fmt.Errorf("%s is not under %s", path, root)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(report), 0o644)
}

func withWaivers(ws []skills.Waiver) string {
	noun := "waivers"
	if len(ws) == 1 {
		noun = "waiver"
	}
	var each []string
	for _, w := range ws {
		each = append(each, w.Step+": "+w.Reason)
	}
	return fmt.Sprintf(" with %d %s: %s", len(ws), noun, strings.Join(each, "; "))
}

func (h *Host) stopSpawns(r *run) {
	h.mu.Lock()
	spawns := slices.Collect(maps.Values(r.spawned))
	r.spawned = nil
	h.mu.Unlock()
	for _, sp := range spawns {
		if sp.runID != 0 && h.Stop != nil {
			_ = h.Stop(sp.runID)
		}
	}
}

// settle ends a flow that advance closed, and otherwise redraws it.
func (h *Host) settle(r *run) {
	h.mu.Lock()
	how := r.closing
	h.mu.Unlock()
	if how != "" {
		h.End(how)
	} else {
		h.changed()
	}
}

func (h *Host) loadChecklists(s *skills.Skill, bound *skills.Run, offered []string) (map[string]*skills.Skill, error) {
	lists := map[string]*skills.Skill{}
	bad := map[string]bool{}
	var problems []error
	s.Walk(func(path string, st *skills.Stage) {
		if sp := st.Spawn; sp != nil {
			switch {
			case h.Dispatch == nil || h.CheckDispatch == nil:
				problems = append(problems, fmt.Errorf("stage %s: this agent cannot start subagents", path))
			default:
				if err := h.CheckDispatch(sp.Agent, sp.Run); err != nil {
					problems = append(problems, fmt.Errorf("stage %s: %w", path, err))
				}
			}
			return
		}
		if st.Checklist == "" || bad[st.Checklist] {
			return
		}
		c := lists[st.Checklist]
		if c == nil {
			var err error
			if c, err = h.load(st.Checklist); err != nil {
				err = fmt.Errorf("checklist %s: %w", st.Checklist, err)
			} else if c.Flow() {
				err = fmt.Errorf("%s is a flow, and a checklist stage names a checklist", st.Checklist)
			} else if p := skills.Unavailable(c, offered, closed); len(p) > 0 {
				err = fmt.Errorf("checklist %s: %w", st.Checklist, p)
			}
			if err != nil {
				bad[st.Checklist] = true
				problems = append(problems, fmt.Errorf("stage %s: %w", path, err))
				return
			}
			lists[st.Checklist] = c
		}
		if c.Version < st.MinVersion {
			problems = append(problems, fmt.Errorf("stage %s: checklist %s is version %d, and the stage needs %d or later%s",
				path, st.Checklist, c.Version, st.MinVersion, h.shadowing(st.Checklist)))
		}
		for _, in := range slices.Sorted(maps.Keys(st.Inputs)) {
			if _, ok := c.Inputs[in]; !ok {
				problems = append(problems, fmt.Errorf("stage %s: checklist %s has no input %s", path, st.Checklist, in))
			}
		}
		for _, in := range slices.Sorted(maps.Keys(c.Inputs)) {
			_, fromFlow := bound.Inputs[in]
			_, fromStage := st.Inputs[in]
			if !fromFlow && !fromStage && c.Inputs[in].Default == nil {
				problems = append(problems, fmt.Errorf("stage %s: checklist %s needs input %s, which the flow does not have", path, st.Checklist, in))
			}
		}
	})
	return lists, errors.Join(problems...)
}

// shadowing names the user's file that hides the built-in of that name, as an aside to an error, or "" when there is none.
func (h *Host) shadowing(name string) string {
	dir, err := h.dir()
	if err != nil {
		return ""
	}
	path := filepath.Join(dir, name+".yaml")
	if _, err := os.Stat(path); err != nil {
		return ""
	}
	return fmt.Sprintf(": %s replaces the built-in, so update or delete it", path)
}

const stepPrefix = "alux_step_"

// stepFailed reads bash's exit from the call, since a non-zero exit is not an error result.
func stepFailed(call agent.Call, res anthropic.ContentBlockParamUnion) bool {
	if res.OfToolResult == nil || res.OfToolResult.IsError.Or(false) {
		return true
	}
	return call.Name == "bash" && call.Exit != "exit 0"
}

// fromRoot starts a bash step's command at its shell's root, wherever the agent left that live shell.
func fromRoot(ctx context.Context, input json.RawMessage) json.RawMessage {
	sh, ok := shell.From(ctx)
	if !ok {
		return input
	}
	var in map[string]any
	if json.Unmarshal(input, &in) != nil {
		return input
	}
	command, ok := in["command"].(string)
	if !ok {
		return input
	}
	in["command"] = "cd " + shellQuote(sh.Root()) + " && " + command
	out, err := json.Marshal(in)
	if err != nil {
		return input
	}
	return out
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func resultText(res anthropic.ContentBlockParamUnion) string {
	if res.OfToolResult == nil {
		return ""
	}
	var parts []string
	for _, c := range res.OfToolResult.Content {
		if c.OfText != nil {
			parts = append(parts, c.OfText.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// finishStage ends the open checklist stage once its evidence and out are in, then advances the flow.
func (h *Host) finishStage(ctx context.Context, call agent.Call, cb agent.Callbacks) anthropic.ContentBlockParamUnion {
	h.mu.Lock()
	r := h.open
	var log []skills.Event
	var opened *flow.Action
	closing := ""
	if r != nil {
		log, closing, opened = slices.Clone(r.log), r.closing, r.opened
	}
	h.mu.Unlock()
	switch {
	case r == nil:
		return anthropic.NewToolResultBlock(call.ID, "No skill run is open.", true)
	case r.flow == nil:
		return anthropic.NewToolResultBlock(call.ID, "The open run is a checklist, not a flow; call "+FinishTool+" once its steps are done.", true)
	case closing != "":
		return anthropic.NewToolResultBlock(call.ID, "The flow is already closed.", true)
	case agent.CallsInMessage(ctx) > 1:
		return anthropic.NewToolResultBlock(call.ID, "Refused: "+FinishStageTool+" must be the only tool call in its message, "+
			"so that no call lands on either side of the stage's edge. Call it again on its own.", true)
	}
	var in struct {
		Out json.RawMessage `json:"out"`
	}
	if len(call.Input) > 0 {
		if err := json.Unmarshal(call.Input, &in); err != nil {
			return anthropic.NewToolResultBlock(call.ID, "finish_stage input is not valid: "+err.Error(), true)
		}
	}
	acts := r.flow.Actions()
	var open, halt *flow.Action
	for i, a := range acts {
		switch {
		case a.Kind == flow.Open && opened != nil && sameStage(a, *opened):
			open = &acts[i]
		case a.Kind == flow.Stopped || a.Kind == flow.Blocked:
			halt = &acts[i]
		}
	}
	switch {
	case open == nil && halt == nil && !slices.ContainsFunc(acts, func(a flow.Action) bool { return a.Kind != flow.Waiting }):
		return anthropic.NewToolResultBlock(call.ID, "Refused: "+waitingText(r, acts), true)
	case open != nil:
		act := *open
		ws, err := parseWaivers(call.Input, r.run.Skill.Nodes, r.stageName(act.Lane, act.Stage))
		if err != nil {
			return anthropic.NewToolResultBlock(call.ID, "Refused: "+err.Error(), true)
		}
		given := *r.run
		given.Out = map[string]any{}
		_ = json.Unmarshal(in.Out, &given.Out)
		res := skills.Check(&given, log, r.env)
		if after := skills.Waive(res, steps(ws)); !after.Complete {
			return anthropic.NewToolResultBlock(call.ID, "Refused: "+skills.Unmet(after)+outSays(&given, after)+
				"\nOnly calls made since this stage opened count. "+unmetTail, true)
		}
		if err := r.flow.FinishIn(act.Lane, act.Epoch, in.Out, waived(res, ws)); err != nil {
			return anthropic.NewToolResultBlock(call.ID, "Refused: "+err.Error(), true)
		}
		h.mu.Lock()
		r.opened = nil
		h.mu.Unlock()
	case halt != nil:
		act, name := *halt, r.stageName(halt.Lane, halt.Stage)
		ws, err := parseWaivers(call.Input, nil, "")
		switch {
		case err != nil:
			return anthropic.NewToolResultBlock(call.ID, "Refused: "+err.Error(), true)
		case len(ws) == 0:
			if err := r.flow.RetryIn(act.Lane, act.Epoch); err != nil {
				return anthropic.NewToolResultBlock(call.ID, "Refused: "+err.Error(), true)
			}
		case len(ws) > 1 || ws[0].Step != name:
			return anthropic.NewToolResultBlock(call.ID, fmt.Sprintf("Refused: stage %s is stopped, and waive names it alone: "+
				"[{\"step\": %q, \"reason\": ...}].", name, name), true)
		default:
			var out map[string]any
			if len(in.Out) > 0 && string(in.Out) != "null" {
				if err := json.Unmarshal(in.Out, &out); err != nil {
					return anthropic.NewToolResultBlock(call.ID, "Refused: out is not a JSON object: "+err.Error(), true)
				}
			}
			if err := r.flow.WaiveIn(act.Lane, act.Epoch, ws[0].Reason, out); err != nil {
				return anthropic.NewToolResultBlock(call.ID, "Refused: "+err.Error(), true)
			}
		}
	}
	h.mu.Lock()
	notes := r.landed
	r.landed, r.leading = nil, false
	h.mu.Unlock()
	return anthropic.NewToolResultBlock(call.ID, strings.Join(append(notes, h.advance(ctx, r, cb)), "\n\n"), false)
}

// sameStage reports whether a and b are the same stage of the same lane at the same epoch.
func sameStage(a, b flow.Action) bool {
	return a.Lane == b.Lane && a.Epoch == b.Epoch && a.Stage == b.Stage
}

// outSays is the say of each unmet node that holds only for the out just given, since the refusal is about that out.
func outSays(r *skills.Run, res skills.Result) string {
	var b strings.Builder
	for _, n := range res.Nodes {
		if node := r.Skill.Nodes[n.Name]; node.When != nil && node.When.Out != "" && res.Unfinished(n.Name) {
			fmt.Fprintf(&b, "\n%s: %s", n.Name, strings.TrimSpace(r.Expand(node.Say)))
		}
	}
	return b.String()
}

// advance makes every run stage from the cursor until a checklist stage opens or the flow ends, and returns what happened.
func (h *Host) advance(ctx context.Context, r *run, cb agent.Callbacks) string {
	var out []string
	end := func(how, text string) string {
		h.mu.Lock()
		r.closing = how
		h.mu.Unlock()
		return strings.Join(append(out, text), "\n\n")
	}
	brief := ""
	for ctx.Err() == nil {
		acts := r.flow.Actions()
		h.noteEpochs(r, acts)
		var waiting []flow.Action
		var paused *flow.Action
		halt, moved := "", false
		for _, act := range acts {
			if ctx.Err() != nil {
				break
			}
			switch act.Kind {
			case flow.Done:
				return end(Finished, "Every stage is done: the flow is complete and closed.")
			case flow.Failed:
				return end("failed: "+act.Reason, "The flow has failed: "+act.Reason+".")
			case flow.Run:
				out, moved = append(out, h.runAct(ctx, r, act, cb)), true
			case flow.Spawn:
				out, moved = append(out, h.startSpawn(ctx, r, act, cb)), true
			case flow.Waiting:
				waiting = append(waiting, act)
			case flow.Stopped, flow.Blocked:
				name := r.stageName(act.Lane, act.Stage)
				h.traceOnce(r, act.Lane, name, "stop")
				halt = stoppedText(r, act, name)
			case flow.Paused:
				paused = &act
			case flow.Open:
				h.noteDrainEnd(r, act)
				if h.isOpen(r, act) {
					continue
				}
				b, err := h.openStage(r, act)
				if err != nil {
					return end("failed: "+err.Error(), "The flow has failed: stage "+r.stageName(act.Lane, act.Stage)+" could not open: "+err.Error()+".")
				}
				brief = b
			}
		}
		switch {
		case ctx.Err() != nil:
		case paused != nil:
			if h.askMore(ctx, r, *paused, cb) {
				if err := r.flow.ExtendIn(paused.Lane, paused.Epoch, paused.Stage); err == nil {
					out = append(out, "[alux: "+paused.Reason+"; the user granted one more round]")
				}
			} else {
				_ = r.flow.FailIn(paused.Lane, paused.Epoch, paused.Reason+"; the user chose to fail the run")
				h.stopSpawns(r)
			}
			h.changed()
		case moved:
		case brief != "":
			return strings.Join(append(out, brief), "\n\n")
		case halt != "":
			return strings.Join(append(out, halt), "\n\n")
		case len(waiting) > 0:
			return strings.Join(append(out, waitingText(r, waiting)), "\n\n")
		default:
			return strings.Join(append(out, "The open stage is still open; call "+FinishStageTool+" once its steps are done."), "\n\n")
		}
	}
	return strings.Join(append(out, "Interrupted before the flow's next stage; call "+FinishStageTool+" to carry on."), "\n\n")
}

// runAct makes the run stage act is for, its input read as act's lane reads it, and says how it went.
func (h *Host) runAct(ctx context.Context, r *run, act flow.Action, cb agent.Callbacks) string {
	st, name := act.Stage, r.stageName(act.Lane, act.Stage)
	text, passed := h.runStage(ctx, r, r.laneBound(act.Lane), st, cb)
	if passed {
		if err := r.flow.TookIn(act.Lane, act.Epoch, text); errors.Is(err, flow.ErrStale) {
			return h.ignored(r, act.Lane, name, "", "result")
		} else if err != nil {
			passed, text = false, text+"\n\n[alux: "+err.Error()+"]"
		}
	}
	back, err := r.flow.RanIn(act.Lane, act.Epoch, passed)
	if errors.Is(err, flow.ErrStale) {
		return h.ignored(r, act.Lane, name, "", "result")
	}
	h.noteDrain(r, act.Lane, st, back)
	h.changed()
	verdict := "passed"
	switch {
	case err != nil, !passed && back == "":
		verdict = "failed"
	case back != "":
		verdict = fmt.Sprintf("failed (%d of at most %s), so alux reopened %s: fix the cause there, then call %s again",
			r.flow.FailsIn(act.Lane, st), most(st.Max), back, FinishStageTool)
	}
	return fmt.Sprintf("[alux ran stage %s (%s): %s]\n%s", name, st.Run.Tool, verdict, text)
}

// isOpen reports whether act is the checklist openStage last opened and finish_stage has not finished.
func (h *Host) isOpen(r *run, act flow.Action) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return r.opened != nil && sameStage(act, *r.opened)
}

// moreRound is the answer that gives a paused repeat another round; any other answer fails the run.
const moreRound = "One more round"

// askMore asks the user, through ask_user, whether a repeat that ran out of rounds gets one more; false when it cannot ask.
func (h *Host) askMore(ctx context.Context, r *run, act flow.Action, cb agent.Callbacks) bool {
	h.mu.Lock()
	a := h.agent
	h.stepN++
	id := fmt.Sprintf("%s%d", stepPrefix, h.stepN)
	h.mu.Unlock()
	if a == nil || !slices.Contains(r.tools, askTool) {
		return false
	}
	input, _ := json.Marshal(map[string]any{
		"question": fmt.Sprintf("The %s flow's %s.", r.skill.Name, act.Reason),
		"options": []map[string]string{
			{"label": moreRound, "detail": "Run " + act.Stage.Name + " once more"},
			{"label": "Fail the run", "detail": "End the flow as failed, leaving its work as it is"},
		},
		"allow_other": false,
	})
	return strings.Contains(resultText(a.Run(ctx, agent.Call{ID: id, Name: askTool, Input: input}, cb)), moreRound)
}

const askTool = "ask_user"

// stoppedText tells the model its three ways on from a failed stage that stopped the flow.
// name is the stage as the waiver names it.
func stoppedText(r *run, act flow.Action, name string) string {
	waive := fmt.Sprintf("call %s with waive: [{\"step\": %q, \"reason\": <why moving on without it is right>}]", FinishStageTool, name)
	if fields := r.skill.Reads(act.Stage.Name); len(fields) > 0 {
		waive += fmt.Sprintf(" and out giving %s, which later stages read", listed(fields))
	}
	return fmt.Sprintf("The flow stopped at stage **%s**: %s. Either fix the cause and call %s on its own to run the stage again; "+
		"or, if its check is wrong for this case, %s, and alux records the waiver and moves on; or call %s if the run cannot honestly go on.",
		name, act.Reason, FinishStageTool, waive, FailTool)
}

// waitingText tells the model to end its turn while the Waiting actions among acts wait for their subagents.
func waitingText(r *run, acts []flow.Action) string {
	var each []string
	for _, a := range acts {
		if a.Kind == flow.Waiting {
			each = append(each, fmt.Sprintf("Stage **%s** waits for %s to finish %s.", r.stageName(a.Lane, a.Stage), a.Stage.Spawn.Agent, a.Stage.Spawn.Run))
		}
	}
	it, lands := "it", "it lands"
	if len(each) > 1 {
		it, lands = "them", "one lands"
	}
	return fmt.Sprintf("%s Do not run %s or start %s yourself: end your turn, and alux wakes you with the next stage once %s.",
		strings.Join(each, " "), it, it, lands)
}

func most(n int) string {
	if n == 0 {
		return "unlimited"
	}
	return fmt.Sprint(n)
}

// openStage binds the checklist stage act is for, as its lane reads its inputs, and starts its evidence window afresh.
func (h *Host) openStage(r *run, act flow.Action) (string, error) {
	st := act.Stage
	c := r.checklists[st.Checklist]
	given, err := r.laneBound(act.Lane).FillInputs(st.Inputs)
	if err != nil {
		return "", err
	}
	for name := range c.Inputs {
		if v, ok := r.bound.Inputs[name]; ok && given[name] == nil {
			given[name] = v
		}
	}
	cr, err := skills.Bind(c, given, r.bound.Now(), h.home())
	if err != nil {
		return "", err
	}
	h.mu.Lock()
	r.run, r.log, r.noticed = cr, nil, nil
	r.opened = &act
	h.mu.Unlock()
	name := r.stageName(act.Lane, st)
	h.trace(r, act.Lane, name, "", "open")
	h.changed()
	head := fmt.Sprintf("Stage **%s** of the flow **%s** is open", name, r.skill.Name)
	if act.Lane != "" {
		head += " (" + h.laneNote(r, act) + ")"
	}
	head += fmt.Sprintf(": the checklist %s. Only calls made from now on count as its evidence.", c.Name)
	tail := "When every required step of this stage is done, call " + FinishStageTool + " as the only tool call in its message"
	if schema := flow.OutSchema(st); schema != nil {
		b, _ := json.Marshal(schema)
		tail += ", with out matching this JSON schema: " + string(b)
	}
	tail += ". It is refused while a required step has no evidence."
	if fields := flow.CommandFields(st); len(fields) > 0 {
		tail += fmt.Sprintf(" %s must be shell commands alux would run: it checks them against its shell rules without running them, and refuses any those rules would.",
			listed(fields))
	}
	tail += " If a required step has no evidence, do the missing work, waive the step in waive with a reason, or call " + FailTool +
		" if it cannot honestly be done, rather than working around its check."
	return skills.StageBrief(cr, r.tools, head, tail), nil
}

// runStage makes a run stage's one call, its input filled from bound, under the approvals of whoever is advancing the flow.
func (h *Host) runStage(ctx context.Context, r *run, bound *skills.Run, st *skills.Stage, cb agent.Callbacks) (string, bool) {
	input, whole, err := bound.FillStep(st.Run)
	h.mu.Lock()
	h.stepN++
	id := fmt.Sprintf("%s%d", stepPrefix, h.stepN)
	if whole {
		if r.unscreened == nil {
			r.unscreened = map[string]bool{}
		}
		r.unscreened[id] = true
	}
	a := h.agent
	h.mu.Unlock()
	var res anthropic.ContentBlockParamUnion
	call := agent.Call{ID: id, Name: st.Run.Tool}
	switch {
	case err != nil:
		res = anthropic.NewToolResultBlock(id, err.Error(), true)
	case a == nil:
		res = anthropic.NewToolResultBlock(id, "no agent is wired to make the call", true)
	default:
		if st.Run.Tool == "bash" {
			input = fromRoot(ctx, input)
		}
		call.Input = input
		observe := cb.OnCall
		cb.OnCall = func(c agent.Call, res anthropic.ContentBlockParamUnion) {
			call = c
			if observe != nil {
				observe(c, res)
			}
		}
		res = a.Run(ctx, call, cb)
	}
	return resultText(res), !stepFailed(call, res)
}

func briefStages(b *strings.Builder, bound *skills.Run, list []skills.Stage, indent string) {
	for i := range list {
		st := &list[i]
		what := "a checklist you work through, ended with " + FinishStageTool
		switch {
		case st.Run != nil:
			what = "alux runs " + bound.StageCall(st.Run) + " itself; do not run it yourself"
		case st.Spawn != nil:
			what = "alux starts " + st.Spawn.Agent + " running " + st.Spawn.Run + " in the background and moves on when it lands; do not dispatch it yourself"
		case st.Foreach != nil && st.Foreach.Parallel:
			what = st.Container() + ", each item as its own lane; alux moves every lane on together, opens one lane's checklist at a time, and moves on once every lane has finished"
		case st.Foreach != nil:
			what = st.Container() + ", one at a time; alux moves between them"
		case st.Repeat != nil:
			what = st.Container() + "; alux checks after each round and asks the user at the limit"
		}
		if st.When != nil {
			what += ", only " + st.When.Describe()
		}
		if st.OnFail != "" {
			what += "; if it fails, alux reopens " + st.OnFail
			switch {
			case st.Max > 0 && st.Strict:
				what += fmt.Sprintf(", and the flow fails once it has failed %d times", st.Max)
			case st.Max > 0:
				what += fmt.Sprintf(", and after %d failures the flow stops at it, to be waived with a reason or the run failed", st.Max)
			}
		}
		fmt.Fprintf(b, "%s%d. **%s**: %s.\n", indent, i+1, st.Name, what)
		briefStages(b, bound, st.Stages, indent+"   ")
	}
}

// flowBrief opens a flow's brief: what it is, its inputs, and every stage in order.
func flowBrief(bound *skills.Run) string {
	s := bound.Skill
	var b strings.Builder
	fmt.Fprintf(&b, "Run the flow **%s** (v%d). Use it when %s.\n\n", s.Name, s.Version, s.When)
	if len(bound.Inputs) > 0 {
		b.WriteString("Inputs:\n")
		for _, name := range slices.Sorted(maps.Keys(bound.Inputs)) {
			fmt.Fprintf(&b, "- %s = %v\n", name, bound.Inputs[name])
		}
		b.WriteString("\n")
	}
	b.WriteString("alux takes you through its stages in order and moves between them itself:\n")
	briefStages(&b, bound, s.Stages, "")
	b.WriteString("\nThe run stays open across turns. When a required step has no evidence or a stage fails: " + unmetTail)
	return b.String()
}
