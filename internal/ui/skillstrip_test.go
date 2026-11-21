package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/alexbieg/alux/internal/session"
	"github.com/alexbieg/alux/internal/skills"
	"github.com/charmbracelet/x/ansi"
)

// flatScreen is the screen's words in order, with the frames' side bars taken out so text wrapped inside a box reads on.
func flatScreen(m *Model) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(screen(m), "│", " ")), " ")
}

func deepResearchView() *session.SkillView {
	v := &session.SkillView{Name: "deep-research"}
	for _, n := range []string{"scope", "notes", "search", "sweep", "read", "leads", "synthesis", "file"} {
		v.Nodes = append(v.Nodes, skills.NodeResult{Name: n, State: skills.Pending})
	}
	v.Nodes[0].State = skills.Done
	v.Edges = []skills.Edge{{From: "scope", To: "notes"}, {From: "notes", To: "sweep"}, {From: "sweep", To: "read"}, {From: "read", To: "leads"},
		{From: "leads", To: "synthesis"}, {From: "synthesis", To: "file"}, {From: "notes", To: "search"}, {From: "search", To: "sweep"}}
	return v
}

func TestTheSkillIsOneRowOfTheBoxWithItsCount(t *testing.T) {
	m, _ := harness(t, 140, 30)
	m.sidebarOpen = true
	m.snap.Skill = deepResearchView()
	m.layout()
	box := plainBox(m)
	_, after, _ := strings.Cut(box, skillGlyph+" deep-research")
	if row := strings.Fields(after); len(row) == 0 || row[0] != "1/8" {
		t.Errorf("the skill row is not its name and done count:\n%s", box)
	}
	if strings.Contains(box, "notes") {
		t.Errorf("the box still lists the skill's steps:\n%s", box)
	}
	if strings.Contains(screen(m), "╭─ skill") {
		t.Errorf("the skill still draws a panel of its own:\n%s", screen(m))
	}
}

func TestTheSkillDoesNotMoveTheTranscript(t *testing.T) {
	m, _ := harness(t, 130, 30)
	before := m.transcriptTop()
	m.snap.Skill = deepResearchView()
	if got := m.transcriptTop(); got != before {
		t.Errorf("a skill moved the transcript from row %d to %d", before, got)
	}
}

// drawSkill runs the open skill's diagram layout, which the pane does off the update goroutine.
func drawSkill(t *testing.T, m *Model, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil {
		t.Fatal("nothing was laid out")
	}
	m.Update(cmd())
}

func TestClickingTheSkillExpandsTheBoxToItsDiagramInStateColours(t *testing.T) {
	m, _ := harness(t, 140, 40)
	m.sidebarOpen = true
	m.snap.Skill = deepResearchView()
	m.layout()
	_, cmd := m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: m.mainWidth() + 4, Y: rowContaining(t, m, skillGlyph+" deep-research")})
	if m.skillPane == nil {
		t.Fatalf("a click on the skill did not expand the box:\n%s", screen(m))
	}
	drawSkill(t, m, cmd)
	lines := strings.Split(m.pane.GetContent(), "\n")
	for _, want := range []string{"│ scope", "│ synthesis", "│ file", "│ done", "│ pending"} {
		lineWith(t, lines, want)
	}
	if !sameInk(inkOf(t, lines[lineWith(t, lines, "scope")], "scope"), readyColor) {
		t.Error("a done step is not drawn in the done colour")
	}
	if sameInk(inkOf(t, lines[lineWith(t, lines, "notes")], "notes"), readyColor) {
		t.Error("a pending step is drawn as done")
	}
	if !strings.Contains(flatScreen(m), "skill deep-research · 1 of 8 done") || !strings.Contains(screen(m), skillHint) {
		t.Errorf("the expanded box does not name the skill or say how to leave:\n%s", screen(m))
	}

	m.snap.Skill.Nodes[1].State = skills.Done
	drawSkill(t, m, m.loadSkill())
	lines = strings.Split(m.pane.GetContent(), "\n")
	if !sameInk(inkOf(t, lines[lineWith(t, lines, "notes")], "notes"), readyColor) {
		t.Error("a step that finished while the box was open was not redrawn")
	}

	m.snap.Skill = nil
	m.layout()
	if !strings.Contains(flatScreen(m), "2 of 8 done · ended") || !strings.Contains(m.pane.GetContent(), "synthesis") {
		t.Errorf("a skill that ended should keep its last diagram up:\n%s", screen(m))
	}
	send(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.panelOpen() {
		t.Error("esc did not collapse the box")
	}
}

func TestTheSkillUnderTheCursorShowsItsDiagramBesideTheBox(t *testing.T) {
	m, _ := harness(t, 140, 70)
	m.snap.Skill = deepResearchView()
	runAll(m, cmdE(m))
	if out := screen(m); !strings.Contains(out, "│ synthesis") || !strings.Contains(out, "1 of 8 done") {
		t.Fatalf("the skill under the cursor should show its diagram:\n%s", out)
	}
	send(m, tea.WindowSizeMsg{Width: 140, Height: 30})
	if out := screen(m); strings.Contains(out, "│ synthesis") || !strings.Contains(out, "synthesis "+skillGlyph) {
		t.Errorf("a diagram taller than the room should give way to the steps in order:\n%s", out)
	}
	if m.panelOpen() {
		t.Error("the popup opened the expanded box")
	}
	press(m, "esc")
	if strings.Contains(screen(m), "synthesis") {
		t.Errorf("the popup outlived the cursor:\n%s", screen(m))
	}
}

func TestADoneStageHoldingWaiversIsDrawnWaivedWithItsCount(t *testing.T) {
	m, _ := harness(t, 140, 40)
	m.snap.Skill = deepResearchView()
	m.snap.Skill.Nodes[0].Waived = 2
	drawSkill(t, m, m.openSkill())
	lines := strings.Split(m.pane.GetContent(), "\n")
	lineWith(t, lines, "done · 2 waived")
	if !sameInk(inkOf(t, lines[lineWith(t, lines, "scope")], "scope"), pendingColor) {
		t.Error("a done stage holding waivers is not drawn in the waived colour")
	}
}

func TestTheSkillPaneListsEachWaiverWithItsReason(t *testing.T) {
	m, _ := harness(t, 140, 40)
	m.snap.Skill = deepResearchView()
	m.snap.Skill.Waivers = []skills.Waiver{{Step: "each[ch-2].code.verify", Reason: "no tests in this repo"}}
	drawSkill(t, m, m.openSkill())
	lines := strings.Split(ansi.Strip(m.pane.GetContent()), "\n")
	at := lineWith(t, lines, "Waived")
	if at+2 >= len(lines) || lines[at+1] != "each[ch-2].code.verify" || lines[at+2] != "  no tests in this repo" {
		t.Errorf("the waiver is not listed as its path over its reason:\n%s", strings.Join(lines, "\n"))
	}
}

func TestTheRailCountsTheSkillsDoneNodes(t *testing.T) {
	m, _ := harness(t, 140, 30)
	m.setSidebar(false)
	m.snap.Skill = deepResearchView()
	if box := plainBox(m); !strings.Contains(box, skillGlyph+"1") {
		t.Errorf("the rail lacks the skill's count:\n%s", box)
	}
}

// lanesView is a flow whose parallel foreach each has unrolled into lanes a, b and c: a holds the open checklist, b
// waits first in the queue, and c has finished.
func lanesView() *session.SkillView {
	v := &session.SkillView{Name: "lanes", Nodes: []skills.NodeResult{
		{Name: "plan", State: skills.Done},
		{Name: "each", State: skills.Running},
		{Name: "each.code", State: skills.Pending},
		{Name: "each.land", State: skills.Pending},
		{Name: "each[a].code", State: skills.Done, Lane: "a"},
		{Name: "each[a].land", State: skills.Running, Lane: "a", Model: true},
		{Name: "each[b].code", State: skills.Done, Lane: "b"},
		{Name: "each[b].land", State: skills.Pending, Lane: "b", Queued: 1},
		{Name: "each[c].code", State: skills.Done, Lane: "c"},
		{Name: "each[c].land", State: skills.Done, Lane: "c"},
		{Name: "ship", State: skills.Pending},
	}}
	v.Edges = []skills.Edge{{From: "plan", To: "each"}, {From: "each", To: "each.code"}, {From: "each.code", To: "each.land"}}
	for _, id := range []string{"a", "b", "c"} {
		lp := "each[" + id + "]"
		v.Edges = append(v.Edges, skills.Edge{From: "each", To: lp + ".code"}, skills.Edge{From: lp + ".code", To: lp + ".land"},
			skills.Edge{From: lp + ".land", To: "ship"})
	}
	return v
}

// folded is v with its lane nodes gone, as a reopen leaves it.
func folded(v *session.SkillView) *session.SkillView {
	f := *v
	f.Nodes = nil
	for _, n := range v.Nodes {
		if n.Lane == "" {
			f.Nodes = append(f.Nodes, n)
		}
	}
	return &f
}

func TestAnUnrolledForeachDrawsItsLanesWithTheirMarksInPlaceOfItsOwnStages(t *testing.T) {
	d, nodes := skillDiagram(lanesView())
	if len(nodes) != len(d.Nodes) {
		t.Fatalf("%d nodes for %d boxes", len(nodes), len(d.Nodes))
	}
	lines := map[string]string{}
	for i, n := range nodes {
		if d.Nodes[i].Lines[0] != n.Name {
			t.Errorf("box %d is %q but its node is %s, so it would be painted in the wrong state", i, d.Nodes[i].Lines[0], n.Name)
		}
		lines[n.Name] = strings.Join(d.Nodes[i].Lines, "\n")
	}
	if _, ok := lines["each.code"]; ok {
		t.Error("the foreach's own code stage is drawn beside its lanes")
	}
	for name, want := range map[string]string{"each": "each 1/3", "each[a].land": "◆ open", "each[b].land": "⧗ queued #1"} {
		if !strings.Contains(lines[name], want) {
			t.Errorf("box %s is %q, want %q in it", name, lines[name], want)
		}
	}
	if len(d.Edges) != 10 {
		t.Errorf("%d edges, want plan → each and each lane's fork, step and join: %+v", len(d.Edges), d.Edges)
	}

	d, nodes = skillDiagram(folded(lanesView()))
	if len(nodes) != 5 || len(d.Edges) != 3 || nodeNames(nodes)[2] != "each.code" {
		t.Errorf("the folded flow draws %v with %d edges, want the foreach's own stages back with their edges", nodeNames(nodes), len(d.Edges))
	}
}

func nodeNames(nodes []skills.NodeResult) []string {
	var out []string
	for _, n := range nodes {
		out = append(out, n.Name)
	}
	return out
}

func TestTheSkillCountsHoldWhetherTheLanesAreThereOrNot(t *testing.T) {
	for _, v := range []*session.SkillView{lanesView(), folded(lanesView())} {
		m, _ := harness(t, 140, 30)
		m.sidebarOpen = true
		m.snap.Skill = v
		m.layout()
		if title, _ := skillProgress(v); !strings.HasSuffix(title, "1 of 5 done") {
			t.Errorf("with %d nodes the title is %q, want 1 of 5 done", len(v.Nodes), title)
		}
		if box := plainBox(m); !strings.Contains(box, "1/5") {
			t.Errorf("with %d nodes the skill row lacks 1/5:\n%s", len(v.Nodes), box)
		}
	}
	v := lanesView()
	v.Nodes[1].State = skills.Done
	if title, _ := skillProgress(v); !strings.HasSuffix(title, "4 of 5 done") {
		t.Errorf("with the foreach done the title is %q, want its own stages counted done with it", title)
	}
}

func TestTheStepsInOrderPutEachLaneOnARowOfItsOwn(t *testing.T) {
	v := lanesView()
	_, styles := skillProgress(v)
	var got []string
	for _, row := range chainRows(v, styles, 200) {
		got = append(got, ansi.Strip(row))
	}
	a := " " + skillGlyph + " "
	want := []string{"plan" + a + "each", "each[a].code" + a + "each[a].land", "each[b].code" + a + "each[b].land",
		"each[c].code" + a + "each[c].land", "ship"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("rows:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
