package flow

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/alexbieg/alux/internal/skills"
)

func TestMain(m *testing.M) {
	skills.ParallelStages = true
	os.Exit(m.Run())
}

const lanesFlow = `schema: 2
skill: lanes
version: 1
when: testing parallel lanes
stages:
  - plan:
      checklist: plan-list
      out:
        changes:
          type: array
          items:
            type: object
            properties:
              id: string
              task: string
              after: { type: array, items: { type: string } }
  - each:
      foreach: { in: plan.changes, as: change, parallel: true, after: after }
      stages:
        - code: { spawn: { agent: coder, run: code-task, inputs: { task: "${change.task}" } }, on_fail: plan, max: 2 }
        - land: { checklist: land-list, commit: true }
        - rounds:
            repeat: { max: 2, until: { field: verdict.kind, equals: clean } }
            stages:
              - review: { spawn: { agent: reviewer, run: review-task } }
              - verdict: { checklist: verdict-list, out: { kind: [clean, fix] } }
              - fix: { spawn: { agent: coder, run: fix-task }, when: { field: verdict.kind, equals: fix } }
  - ship: { checklist: ship-list }
`

type lanesRun struct {
	t     *testing.T
	f     *Flow
	epoch map[string]int
}

func newLanes(t *testing.T) *lanesRun {
	t.Helper()
	s, err := skills.Parse("lanes", []byte(lanesFlow))
	if err != nil {
		t.Fatal(err)
	}
	return &lanesRun{t: t, f: New(s, nil, nil, nil), epoch: map[string]int{}}
}

// startLanes finishes plan with changes and leaves the lanes about to start.
func startLanes(t *testing.T, changes ...map[string]any) *lanesRun {
	t.Helper()
	r := newLanes(t)
	r.want("open plan")
	r.finish("", plan(changes...))
	return r
}

func item(id string, after ...string) map[string]any {
	return map[string]any{"id": id, "task": "do " + id, "after": append([]string{}, after...)}
}

func plan(changes ...map[string]any) string {
	b, _ := json.Marshal(map[string]any{"changes": changes})
	return string(b)
}

func show(a Action) string {
	name := map[Kind]string{Open: "open", Run: "run", Spawn: "spawn", Waiting: "waiting", Paused: "paused", Done: "done",
		Failed: "failed", Stopped: "stopped", Blocked: "blocked"}[a.Kind]
	if a.Again {
		name += " again"
	}
	at := ""
	if a.Stage != nil {
		at = a.Stage.Name
	}
	if a.Lane != "" {
		at = a.Lane + "/" + at
	}
	return strings.TrimSpace(name + " " + at)
}

func (r *lanesRun) want(want ...string) []Action {
	r.t.Helper()
	acts := r.f.Actions()
	var got []string
	for _, a := range acts {
		got = append(got, show(a))
		if a.Lane != "" {
			r.epoch[a.Lane] = a.Epoch
		}
	}
	if !slices.Equal(got, want) {
		r.t.Fatalf("actions %q, want %q", got, want)
	}
	return acts
}

func (r *lanesRun) started(ids ...string) {
	r.t.Helper()
	for _, id := range ids {
		if err := r.f.StartedIn(id, r.epoch[id]); err != nil {
			r.t.Fatal(err)
		}
	}
}

func (r *lanesRun) ran(id string, passed bool) string {
	r.t.Helper()
	back, err := r.f.RanIn(id, r.epoch[id], passed)
	if err != nil {
		r.t.Fatal(err)
	}
	return back
}

func (r *lanesRun) finish(id, out string) {
	r.t.Helper()
	var raw json.RawMessage
	if out != "" {
		raw = json.RawMessage(out)
	}
	if err := r.f.FinishIn(id, r.epoch[id], raw, nil); err != nil {
		r.t.Fatal(err)
	}
}

func (r *lanesRun) node(name string) skills.NodeResult {
	r.t.Helper()
	for _, n := range r.f.Result().Nodes {
		if n.Name == name {
			return n
		}
	}
	r.t.Fatalf("no node %s in the result", name)
	return skills.NodeResult{}
}

func TestTwoIndependentLanesStartTheirSpawnsTogether(t *testing.T) {
	r := startLanes(t, item("a"), item("b"))
	r.want("spawn a/code", "spawn b/code")
}

func TestOneChecklistIsOpenAcrossLanesAndAskingAgainGivesTheSameOne(t *testing.T) {
	r := startLanes(t, item("a"), item("b"))
	r.want("spawn a/code", "spawn b/code")
	r.started("a", "b")
	r.ran("a", true)
	r.want("open a/land", "waiting b/code")
	r.ran("b", true)
	r.want("open again a/land")
	if err := r.f.FinishIn("b", r.epoch["b"], nil, nil); err == nil {
		t.Fatal("b finished its land while a held the open checklist")
	}
	r.finish("a", "")
	r.want("spawn a/review", "open b/land")
}

func TestEachLaneReadsItsOwnVerdict(t *testing.T) {
	r := startLanes(t, item("a"), item("b"))
	r.want("spawn a/code", "spawn b/code")
	r.started("a", "b")
	r.ran("b", true)
	r.want("open b/land", "waiting a/code")
	r.finish("b", "")
	r.want("spawn b/review", "waiting a/code")
	r.started("b")
	r.ran("b", true)
	r.want("open b/verdict", "waiting a/code")
	r.finish("b", `{"kind":"fix"}`)
	r.want("spawn b/fix", "waiting a/code")
	r.started("b")
	r.ran("a", true)
	r.want("open a/land", "waiting b/fix")
	r.finish("a", "")
	r.want("spawn a/review", "waiting b/fix")
	r.started("a")
	r.ran("a", true)
	r.want("open a/verdict", "waiting b/fix")
	r.finish("a", `{"kind":"clean"}`)
	r.want("waiting b/fix")
	r.ran("b", true)
	r.want("spawn b/review")
	if n := r.node("each[b].rounds"); n.Round != 2 || n.Lane != "b" {
		t.Errorf("b's rounds is %+v, want round 2 of lane b", n)
	}
	if n := r.node("each[a].rounds"); n.State != skills.Done {
		t.Errorf("a's rounds is %v after a clean verdict, want done", n.State)
	}
}

func TestALaneStartsOnlyOnceItsAfterIdsHaveFinished(t *testing.T) {
	r := startLanes(t, item("a"), item("b", "a"))
	r.want("spawn a/code")
	r.started("a")
	r.ran("a", true)
	r.want("open a/land")
	r.finish("a", "")
	r.want("spawn a/review")
	r.started("a")
	r.ran("a", true)
	r.want("open a/verdict")
	r.finish("a", `{"kind":"clean"}`)
	r.want("spawn b/code")
}

func TestAPlanWhoseIdsCannotRunAsLanesIsRefusedNamingThem(t *testing.T) {
	for want, changes := range map[string][]map[string]any{
		"a → b → a":                     {item("a", "b"), item("b", "a")},
		"a is after z":                  {item("a", "z")},
		"id a is on more than one item": {item("a"), item("a")},
	} {
		r := newLanes(t)
		r.want("open plan")
		if err := r.f.Finish(json.RawMessage(plan(changes...)), nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("finishing plan with %v gave %v, want a refusal naming %q", changes, err, want)
		}
		r.want("open again plan")
	}
}

func TestAStopInOneLaneStopsEveryLaneAndARetryRerunsOnlyItsStage(t *testing.T) {
	r := startLanes(t, item("a"), item("b"))
	r.want("spawn a/code", "spawn b/code")
	r.started("a", "b")
	r.ran("a", true)
	r.want("open a/land", "waiting b/code")
	r.finish("a", "")
	r.want("spawn a/review", "waiting b/code")
	r.started("a")
	r.ran("b", true)
	r.want("open b/land", "waiting a/review")
	r.finish("b", "")
	r.want("spawn b/review", "waiting a/review")
	r.started("b")
	r.ran("b", false)
	r.want("stopped b/review", "waiting a/review")
	r.ran("a", true)
	r.want("stopped b/review")
	if err := r.f.RetryIn("b", r.epoch["b"]); err != nil {
		t.Fatal(err)
	}
	r.want("spawn b/review", "open a/verdict")
	r.started("b")
	r.ran("b", false)
	r.want("open again a/verdict")
	r.finish("a", `{"kind":"clean"}`)
	r.want("stopped b/review")
	if err := r.f.WaiveIn("b", r.epoch["b"], "no reviewer", nil); err != nil {
		t.Fatal(err)
	}
	if ws := r.f.Result().Waivers; len(ws) != 1 || ws[0].Step != "each[b].rounds#1.review" {
		t.Errorf("waivers %+v, want one named each[b].rounds#1.review", ws)
	}
	r.want("open b/verdict")
}

// reopened runs c to the end and a past its commit stage, then fails b's code so that on_fail drains the lanes and reopens plan.
func reopened(t *testing.T) *lanesRun {
	t.Helper()
	r := startLanes(t, item("c"), item("a"), item("b"))
	r.want("spawn c/code", "spawn a/code", "spawn b/code")
	r.started("c", "a", "b")
	r.ran("c", true)
	r.want("open c/land", "waiting a/code", "waiting b/code")
	r.finish("c", "")
	r.want("spawn c/review", "waiting a/code", "waiting b/code")
	r.started("c")
	r.ran("c", true)
	r.want("open c/verdict", "waiting a/code", "waiting b/code")
	r.finish("c", `{"kind":"clean"}`)
	r.want("waiting a/code", "waiting b/code")
	r.ran("a", true)
	r.want("open a/land", "waiting b/code")
	r.finish("a", "")
	r.want("spawn a/review", "waiting b/code")
	r.started("a")
	if back := r.ran("b", false); back != "plan" {
		t.Fatalf("b's failed code went to %q, want plan", back)
	}
	r.want("waiting a/review")
	r.ran("a", true)
	r.want("open plan")
	if slices.ContainsFunc(r.f.Result().Nodes, func(n skills.NodeResult) bool { return n.Lane != "" }) {
		t.Fatal("lane nodes stayed in the result after plan reopened")
	}
	return r
}

func TestAReopenKeepsACommittedLaneRestartsTheOthersAndCountsFailuresAcrossLanes(t *testing.T) {
	r := reopened(t)
	r.finish("", plan(item("c"), item("a"), item("b"), item("d")))
	r.want("spawn b/code", "spawn d/code", "open a/verdict")
	if r.epoch["a"] != 0 || r.epoch["b"] != 1 {
		t.Errorf("epochs a %d and b %d, want a kept at 0 and b restarted at 1", r.epoch["a"], r.epoch["b"])
	}
	if n := r.node("each[c].land"); n.State != skills.Done {
		t.Errorf("finished c's land is %v after the reopen, want done", n.State)
	}
	r.started("b", "d")
	r.ran("d", false)
	r.want("open again a/verdict", "waiting b/code")
	r.finish("a", `{"kind":"clean"}`)
	acts := r.want("stopped d/code", "waiting b/code")
	if !strings.Contains(acts[0].Reason, "2 times") {
		t.Errorf("d stopped with %q, want its max of 2 reached by b's failure and its own", acts[0].Reason)
	}
}

func TestACallForADroppedLaneIsStaleAndChangesNothing(t *testing.T) {
	r := reopened(t)
	r.finish("", plan(item("c"), item("a"), item("b")))
	r.want("spawn b/code", "open a/verdict")
	before := r.f.Result()
	if _, err := r.f.RanIn("b", 0, true); !errors.Is(err, ErrStale) {
		t.Errorf("landing old b gave %v, want ErrStale", err)
	}
	if err := r.f.LandedIn("b", 0, []skills.Waiver{{Step: "s", Reason: "r"}}); !errors.Is(err, ErrStale) {
		t.Errorf("recording old b's waivers gave %v, want ErrStale", err)
	}
	if after := r.f.Result(); !reflect.DeepEqual(before, after) {
		t.Errorf("a stale landing changed the result:\n%+v\nto\n%+v", before, after)
	}
}

func TestALaneAfterAWaivedLaneIsBlocked(t *testing.T) {
	r := startLanes(t, item("a"), item("b", "a"))
	r.want("spawn a/code")
	r.started("a")
	r.ran("a", true)
	r.want("open a/land")
	r.finish("a", "")
	r.want("spawn a/review")
	r.started("a")
	r.ran("a", false)
	r.want("stopped a/review")
	if err := r.f.WaiveIn("a", r.epoch["a"], "no reviewer", nil); err != nil {
		t.Fatal(err)
	}
	acts := r.want("blocked b/each")
	if acts[0].Reason != "lane b blocked: a waived" {
		t.Errorf("blocked for %q, want lane b blocked: a waived", acts[0].Reason)
	}
	if err := r.f.Waive("it builds on a", nil); err != nil {
		t.Fatal(err)
	}
	r.want("open a/verdict")
	if ws := r.f.Result().Waivers; len(ws) != 2 || ws[1].Step != "each[b]" {
		t.Errorf("waivers %+v, want b's named each[b]", ws)
	}
}

func TestLaneNodesForkFromTheForeachAndJoinAtTheNextStage(t *testing.T) {
	r := startLanes(t, item("a"), item("b", "a"))
	r.want("spawn a/code")
	edges := r.f.Result().Edges
	for _, want := range []skills.Edge{
		{From: "plan", To: "each"},
		{From: "each", To: "each[a].code"},
		{From: "each[a].code", To: "plan", Label: "on fail, at most 2", Dashed: true},
		{From: "each[a].rounds.fix", To: "each[a].rounds", Label: "next round"},
		{From: "each[a].rounds", To: "ship"},
		{From: "each[b].rounds", To: "ship"},
		{From: "each[a].rounds", To: "each[b].code", Label: "after"},
	} {
		if !slices.Contains(edges, want) {
			t.Errorf("no edge %+v in %+v", want, edges)
		}
	}
	for _, e := range edges {
		if e.From == "each" && e.To == "ship" || strings.HasPrefix(e.From, "each.") || strings.HasPrefix(e.To, "each.") {
			t.Errorf("edge %+v bypasses the lanes or names the foreach's own stages", e)
		}
	}
}

func TestAReopenFoldsTheLanesBackToTheStaticEdges(t *testing.T) {
	r := reopened(t)
	if got, want := r.f.Result().Edges, r.f.skill.StageEdges(); !reflect.DeepEqual(got, want) {
		t.Errorf("edges after the reopen:\n%+v\nwant the static ones:\n%+v", got, want)
	}
}

func TestTheHolderAndQueuedLanesAreMarked(t *testing.T) {
	r := startLanes(t, item("a"), item("b"))
	r.want("spawn a/code", "spawn b/code")
	r.started("a", "b")
	r.ran("a", true)
	r.want("open a/land", "waiting b/code")
	r.ran("b", true)
	r.want("open again a/land")
	if n := r.node("each[a].land"); !n.Model || n.Queued != 0 {
		t.Errorf("a's land holds the checklist but is %+v", n)
	}
	if n := r.node("each[b].land"); n.Model || n.Queued != 1 {
		t.Errorf("b's land waits first in the queue but is %+v", n)
	}
	if n := r.node("each[a].code"); n.Model || n.Queued != 0 {
		t.Errorf("a's finished code is marked: %+v", n)
	}
}
