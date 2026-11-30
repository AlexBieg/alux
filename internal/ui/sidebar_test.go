package ui

import (
	"encoding/json"
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/alexbieg/alux/internal/agent"
	"github.com/alexbieg/alux/internal/procs"
	"github.com/alexbieg/alux/internal/prs"
	"github.com/alexbieg/alux/internal/registry"
	"github.com/alexbieg/alux/internal/subagent"
	"github.com/charmbracelet/x/ansi"
)

func TestTheTodoListIsAGroupOfTheBoxAndACountOnTheRail(t *testing.T) {
	todos := []agent.TodoItem{
		{ID: 1, Text: "write the parser", Status: agent.TodoDone},
		{ID: 2, Text: "wire the sidebar", Status: agent.TodoActive},
		{ID: 3, Text: "ship it", Status: agent.TodoPending},
	}
	m, _ := harness(t, 140, 30)
	m.setSidebar(true)
	m.snap.Todos = todos
	box := plainBox(m)
	for _, want := range []string{"TODO", "☑ write the parser", "◐ wire the sidebar", "☐ ship it"} {
		if !strings.Contains(box, want) {
			t.Errorf("the box lacks %q:\n%s", want, box)
		}
	}
	m.setSidebar(false)
	if box := plainBox(m); !strings.Contains(box, todoGlyph+"1") {
		t.Errorf("the rail lacks the done count:\n%s", box)
	}

	m.snap.Todos = nil
	if box := plainBox(m); strings.Contains(box, todoGlyph) {
		t.Errorf("the rail draws a todo count for an empty list:\n%s", box)
	}
	m.setSidebar(true)
	if box := plainBox(m); strings.Contains(box, "TODO") {
		t.Errorf("the box draws a TODO group for an empty list:\n%s", box)
	}

	many := slices.Repeat([]agent.TodoItem{{Text: "old step", Status: agent.TodoDone}}, 30)
	m.snap.Todos = append(many, agent.TodoItem{Text: "LASTSTEP", Status: agent.TodoPending})
	box = plainBox(m)
	if !strings.Contains(box, "LASTSTEP") || !strings.Contains(box, "done") || strings.Count(box, "old step") == 30 {
		t.Errorf("a crowded box did not cut the done items first:\n%s", box)
	}
}

func colored(c color.Color, text string) string {
	return lipgloss.NewStyle().Foreground(c).Render(text)
}

func cmdS(m *Model) tea.Cmd {
	_, cmd := m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModSuper})
	return cmd
}

func cmdE(m *Model) tea.Cmd {
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'e', Mod: tea.ModSuper})
	return cmd
}

func TestEnterOnAServedSessionRowSwitchesToIt(t *testing.T) {
	for _, served := range []bool{true, false} {
		m, _ := harness(t, 140, 30)
		m.Registry = registry.New(t.TempDir(), "here", "/tmp/here")
		m.CanAttach = func(pid int) bool { return served && pid == 4242 }
		send(m, SessionsMsg{Sessions: []registry.Info{{PID: 4242, Name: "other", State: registry.Idle}}})
		cmdE(m)
		press(m, "enter")
		switch {
		case served && m.SwitchTo != 4242:
			t.Errorf("enter on a served session's row set SwitchTo %d, want 4242", m.SwitchTo)
		case !served && m.SwitchTo != 0:
			t.Errorf("enter on an unserved session's row set SwitchTo %d", m.SwitchTo)
		}
	}
}

func TestEnterOnAServedWorkerRowSwitchesToIt(t *testing.T) {
	m, _ := harness(t, 140, 30)
	m.Registry = registry.New(t.TempDir(), "here", "/tmp/here")
	m.CanAttach = func(pid int) bool { return pid == 4242 }
	send(m, SessionsMsg{Sessions: []registry.Info{{PID: 4242, Name: "headless", Worker: "ABC-1", State: registry.Working}}})
	cmdE(m)
	press(m, "enter")
	if m.SwitchTo != 4242 {
		t.Errorf("enter on a served worker's row set SwitchTo %d, want 4242", m.SwitchTo)
	}
}

func TestAWorkerRowIsDrawnIndentedStraightAfterItsParentsRow(t *testing.T) {
	m, _ := harness(t, 140, 30)
	m.Registry = registry.New(t.TempDir(), "here", "/tmp/here")
	m.setSidebar(true)
	send(m, SessionsMsg{Sessions: []registry.Info{
		{PID: 2, Name: "headless", Worker: "ABC-1", ParentSession: "p1", State: registry.Working},
		{PID: 1, Name: "repo", Topic: "pane", Session: "p1", State: registry.Working},
	}})
	box := plainBox(m)
	lines := strings.Split(box, "\n")
	parent := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "pane") })
	worker := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "ABC-1") })
	if parent < 0 || worker != parent+2 || !strings.HasPrefix(strings.TrimLeft(lines[worker], "│ "+attachedBar), "╰") {
		t.Errorf("the worker row does not follow its parent's row behind a bracket:\n%s", box)
	}
}

func TestAWaitingWorkerStaysUnderItsParentAndOutOfNeedsYou(t *testing.T) {
	m, _ := harness(t, 140, 30)
	m.Registry = registry.New(t.TempDir(), "here", "/tmp/here")
	m.setSidebar(true)
	send(m, SessionsMsg{Sessions: []registry.Info{
		{PID: 2, Name: "headless", Worker: "ABC-1", ParentSession: "p1", State: registry.Waiting},
		{PID: 1, Name: "repo", Topic: "pane", Session: "p1", State: registry.Working},
	}})
	box := plainBox(m)
	lines := strings.Split(box, "\n")
	parent := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "pane") })
	worker := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "ABC-1") })
	if strings.Contains(box, "NEEDS YOU") || parent < 0 || worker != parent+2 {
		t.Errorf("the waiting worker is not nested under its parent outside NEEDS YOU:\n%s", box)
	}
}

func TestThisSessionNamesTheBoxAndClosesTheSessionsListWithItsWorkersUnderIt(t *testing.T) {
	m, _ := harness(t, 140, 30)
	m.Registry = registry.New(t.TempDir(), "here", "/tmp/here")
	me, ws := "me", "pool-3"
	m.Registry.Publish(registry.Patch{Session: &me, Workspace: &ws})
	m.setSidebar(true)
	send(m, SessionsMsg{Sessions: []registry.Info{
		{PID: 2, Name: "headless", Worker: "ABC-1", ParentSession: "me", State: registry.Working},
		{PID: 3, Name: "pane", Session: "p1", State: registry.Working},
	}})
	m.snap.Topic = "fix the sidebar wrap on narrow panes"
	box, targets := m.sidebar()
	lines := strings.Split(ansi.Strip(box), "\n")
	at := func(s string) int {
		return slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, s) })
	}
	if !strings.HasPrefix(lines[0], panelLead+"pool-3 ") {
		t.Errorf("the box is not titled with this session's workspace:\n%s", ansi.Strip(box))
	}
	if sessions, other, self, worker := at("SESSIONS"), at("pane"), at("fix the sidebar"), at("ABC-1"); sessions < 0 || other < sessions || self < other || worker < self || worker != len(lines)-3 {
		t.Errorf("this session and its worker do not close the SESSIONS list:\n%s", ansi.Strip(box))
	}
	if targets[at("fix the sidebar")-1].session != "me" {
		t.Errorf("this session's row is not a stop for this session: %+v", targets[at("fix the sidebar")-1])
	}
	if self := at("fix the sidebar"); !strings.Contains(lines[self-1], "── you ─") || !strings.Contains(lines[self], attachedBar+"●") {
		t.Errorf("this session's row should sit under the you rule behind the attached bar:\n%s", ansi.Strip(box))
	}
	if self, other := at("fix the sidebar"), at("pane"); strings.Contains(lines[self]+lines[self+1], "▝") || !strings.Contains(lines[other]+lines[other+1], "▝") {
		t.Errorf("only other sessions' rows should draw an alux, not this one's:\n%s", ansi.Strip(box))
	}
}

func TestAnAttachedWorkerSitsNestedUnderItsParentBelowTheYouRule(t *testing.T) {
	m, _ := harness(t, 140, 30)
	m.Registry = registry.New(t.TempDir(), "here", "/tmp/here")
	worker, parent := "ABC-1", "p1"
	m.Registry.Publish(registry.Patch{Worker: &worker, ParentSession: &parent})
	m.setSidebar(true)
	send(m, SessionsMsg{Sessions: []registry.Info{
		{PID: 3, Name: "pane", Topic: "plan the release", Session: "p1", State: registry.Waiting},
		{PID: 4, Name: "other", State: registry.Working},
	}})
	lines := strings.Split(plainBox(m), "\n")
	at := func(s string) int {
		return slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, s) })
	}
	rule, top, me := at("── you ─"), at("plan the release"), at("ABC-1")
	if rule < 0 || at("other") > rule || top != rule+1 || me <= top || !strings.Contains(lines[me], attachedBar+"╰") {
		t.Errorf("the parent does not open the you section with this worker nested under it:\n%s", strings.Join(lines, "\n"))
	}
}

func TestAWorkerOfAWaitingParentNestsUnderItInNeedsYou(t *testing.T) {
	m, _ := harness(t, 140, 30)
	m.Registry = registry.New(t.TempDir(), "here", "/tmp/here")
	m.setSidebar(true)
	send(m, SessionsMsg{Sessions: []registry.Info{
		{PID: 2, Name: "headless", Worker: "ABC-1", ParentSession: "p1", State: registry.Working},
		{PID: 1, Name: "repo", Topic: "pane", Session: "p1", State: registry.Waiting},
	}})
	lines := strings.Split(plainBox(m), "\n")
	parent := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "pane") })
	worker := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "ABC-1") })
	sessions := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "SESSIONS") })
	if parent < 0 || worker != parent+2 || worker > sessions || !strings.Contains(lines[worker], "╰") {
		t.Errorf("the worker is not nested under its waiting parent in NEEDS YOU:\n%s", strings.Join(lines, "\n"))
	}
}

func TestACutSessionsListKeepsThisSessionLast(t *testing.T) {
	m, _ := harness(t, 140, 12)
	m.Registry = registry.New(t.TempDir(), "here", "/tmp/here")
	m.setSidebar(true)
	var others []registry.Info
	for i := range 12 {
		others = append(others, registry.Info{PID: 10 + i, Name: fmt.Sprintf("pane%d", i), State: registry.Working})
	}
	send(m, SessionsMsg{Sessions: others})
	box := plainBox(m)
	more, here := strings.Index(box, "more"), strings.LastIndex(box, " here")
	if more < 0 || here < more {
		t.Errorf("the cut list does not end with this session after its +N more row:\n%s", box)
	}
}

func TestTheCursorOnThisSessionsWorkerOpensItsPopup(t *testing.T) {
	m, _ := harness(t, 140, 30)
	m.Registry = registry.New(t.TempDir(), "here", "/tmp/here")
	me := "me"
	m.Registry.Publish(registry.Patch{Session: &me})
	send(m, SessionsMsg{Sessions: []registry.Info{{PID: 2, Name: "headless", Worker: "ABC-1", ParentSession: "me", State: registry.Working}}})
	cmdE(m)
	press(m, "down")
	if s, _, ok := m.focusedSession(); !ok || s.PID != 2 {
		t.Fatalf("the cursor on this session's worker finds no session for the popup: %+v %v", s, ok)
	}
	body := strings.TrimSuffix(strings.Repeat(strings.Repeat(" ", 140)+"\n", 30), "\n")
	if view := ansi.Strip(m.overlayPeek(body)); !strings.Contains(view, "headless") {
		t.Errorf("no popup for this session's worker:\n%s", view)
	}
}

func TestAPlainChildRowIsDrawnStraightAfterItsParentsRow(t *testing.T) {
	m, _ := harness(t, 140, 30)
	m.Registry = registry.New(t.TempDir(), "here", "/tmp/here")
	m.setSidebar(true)
	send(m, SessionsMsg{Sessions: []registry.Info{
		{PID: 2, Name: "repo", Topic: "kid", ParentSession: "p1", State: registry.Working},
		{PID: 1, Name: "repo", Topic: "pane", Session: "p1", State: registry.Working},
	}})
	lines := strings.Split(plainBox(m), "\n")
	parent := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "pane") })
	child := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "kid") })
	if parent < 0 || child != parent+2 || !strings.HasPrefix(strings.TrimLeft(lines[child], "│ "+attachedBar), "╰") {
		t.Errorf("the plain child row does not follow its parent's row behind a bracket:\n%s", strings.Join(lines, "\n"))
	}
}

func TestAChildOfAWorkerNestsUnderTheWorkersRow(t *testing.T) {
	m, _ := harness(t, 140, 30)
	m.Registry = registry.New(t.TempDir(), "here", "/tmp/here")
	m.setSidebar(true)
	send(m, SessionsMsg{Sessions: []registry.Info{
		{PID: 2, Name: "repo", Topic: "kid", ParentSession: "w1", State: registry.Working},
		{PID: 1, Name: "headless", Worker: "ABC-1", Session: "w1", State: registry.Working},
	}})
	lines := strings.Split(plainBox(m), "\n")
	parent := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "ABC-1") })
	child := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "kid") })
	if parent < 0 || child != parent+2 || !strings.HasPrefix(strings.TrimLeft(lines[child], "│ "+attachedBar), "╰") {
		t.Errorf("the child row does not follow its worker parent's row behind a bracket:\n%s", strings.Join(lines, "\n"))
	}
}

func TestAnUntitledSessionShowsTheDefaultTitleOverItsRepoName(t *testing.T) {
	m, _ := harness(t, 140, 30)
	m.Registry = registry.New(t.TempDir(), "here", "/tmp/here")
	m.setSidebar(true)
	send(m, SessionsMsg{Sessions: []registry.Info{{PID: 1, Name: "myrepo", Session: "p1", State: registry.Working}}})
	lines := strings.Split(plainBox(m), "\n")
	title := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, untitledSession) })
	if title < 0 || !strings.Contains(lines[title+1], "myrepo") {
		t.Errorf("the untitled session's row is not the default title over its repo name:\n%s", strings.Join(lines, "\n"))
	}
}

func TestAWorkerRowWearsItsSessionsHat(t *testing.T) {
	m, _ := harness(t, 140, 30)
	m.Registry = registry.New(t.TempDir(), "here", "/tmp/here")
	m.setSidebar(true)
	send(m, SessionsMsg{Sessions: []registry.Info{{PID: 1, Name: "headless", Worker: "ABC-1", Session: "w1", State: registry.Working}}})
	lines := strings.Split(plainBox(m), "\n")
	row := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "ABC-1") })
	if row < 0 || !strings.Contains(lines[row], ansi.Strip(sessionHat("w1"))) {
		t.Errorf("the worker's row has no alux in its session's hat:\n%s", strings.Join(lines, "\n"))
	}
}

func TestTheNestingRailReachesTheParentsDotPastEveryRowsLowerLines(t *testing.T) {
	m, _ := harness(t, 140, 30)
	m.Registry = registry.New(t.TempDir(), "here", "/tmp/here")
	m.setSidebar(true)
	send(m, SessionsMsg{Sessions: []registry.Info{
		{PID: 2, Name: "headless", Worker: "ABC-1", Workspace: "pool-2", ParentSession: "p1", State: registry.Idle},
		{PID: 3, Name: "headless", Worker: "ABC-2", Workspace: "pool-3", ParentSession: "p1", State: registry.Idle},
		{PID: 1, Name: "pane", Topic: "a topic", Session: "p1", State: registry.Working},
	}})
	lines := strings.Split(plainBox(m), "\n")
	parent := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "a topic") })
	last := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "ABC-2") })
	if parent < 0 || last <= parent+1 {
		t.Fatalf("the parent and its last child are not drawn in order:\n%s", strings.Join(lines, "\n"))
	}
	col := slices.Index([]rune(lines[parent]), []rune(dot)[0])
	for y := parent + 1; y <= last; y++ {
		row := []rune(lines[y])
		want := "│├"
		if y == last {
			want = "╰"
		}
		if col >= len(row) || !strings.ContainsRune(want, row[col]) {
			t.Errorf("row %d breaks the rail under the parent's dot:\n%s", y, strings.Join(lines, "\n"))
		}
	}
}

func TestAnIdleSessionWithTasksRunningSaysHowManyInsteadOfIdle(t *testing.T) {
	m, _ := harness(t, 140, 30)
	m.Registry = registry.New(t.TempDir(), "here", "/tmp/here")
	m.setSidebar(true)
	send(m, SessionsMsg{Sessions: []registry.Info{{PID: 4242, Name: "other", State: registry.Idle, Tasks: 2}}})
	box, _ := m.sidebar()
	lines := strings.Split(ansi.Strip(box), "\n")
	i := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "other") })
	if row := strings.Join(lines[i:i+2], "\n"); !strings.Contains(row, "2 tasks") || strings.Contains(row, "idle") {
		t.Errorf("the running box shows an idle session with two tasks as\n%s", row)
	}
}

func TestEverySessionWorkerAndAgentRowNamesItsModelFamily(t *testing.T) {
	agent := running("probe", 1, 40)
	agent.Model = "claude-haiku-5-5"
	m, _ := tiledHarness(t, 140, agent)
	m.Registry = registry.New(t.TempDir(), "here", "/tmp/here")
	own := "claude-opus-5-5"
	m.Registry.Publish(registry.Patch{Model: &own})
	send(m, SessionsMsg{Sessions: []registry.Info{
		{PID: 4242, Name: "other", State: registry.Idle, Model: "claude-opus-5-5"},
		{PID: 4343, Name: "headless", Worker: "ABC-1", State: registry.Working, Model: "claude-sonnet-5-5"},
	}})
	box := plainBox(m)
	for _, want := range []string{"working · sonnet", "research·haiku"} {
		if !strings.Contains(box, want) {
			t.Errorf("the running box has no %q:\n%s", want, box)
		}
	}
	if n := strings.Count(box, "idle · opus"); n != 2 {
		t.Errorf("want both sessions' rows to say idle · opus, found %d:\n%s", n, box)
	}
}

func TestSpawnSwitchesThePaneToTheNewSessionWithoutQueueingIt(t *testing.T) {
	m, s := harness(t, 140, 30)
	m.Spawn = func() (int, error) { return 4242, nil }
	batch, _ := typeLine(m, "/spawn")().(tea.BatchMsg)
	for _, cmd := range batch {
		runCmd(m, cmd)
	}
	if m.SwitchTo != 4242 || len(s.Snapshot().Queued) != 0 {
		t.Errorf("/spawn set SwitchTo %d with %d queued, want 4242 and none", m.SwitchTo, len(s.Snapshot().Queued))
	}
}

func TestKillAndQuitCloseThePaneForTheSessionToBeStoppedWithoutQueueingIt(t *testing.T) {
	for line, only := range map[string]bool{"/kill": false, "/quit": true} {
		m, s := harness(t, 140, 30)
		m.CanKill = true
		typeLine(m, line)
		if !m.Kill || m.KillOnly != only || len(s.Snapshot().Queued) != 0 {
			t.Errorf("%s set Kill %t KillOnly %t with %d queued, want true, %t and none", line, m.Kill, m.KillOnly, len(s.Snapshot().Queued), only)
		}
	}
}

func TestCtrlCKillsTheSessionAndClosesThePaneAndDetachLeavesItRunning(t *testing.T) {
	m, _ := harness(t, 140, 30)
	m.CanKill = true
	m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	if !m.quit || !m.Kill || !m.KillOnly {
		t.Errorf("ctrl+c set quit %t Kill %t KillOnly %t, want true, true, true", m.quit, m.Kill, m.KillOnly)
	}

	m, s := harness(t, 140, 30)
	m.CanKill = true
	typeLine(m, "/detach")
	if !m.quit || m.Kill || len(s.Snapshot().Queued) != 0 {
		t.Errorf("/detach set quit %t Kill %t with %d queued, want true, false and none", m.quit, m.Kill, len(s.Snapshot().Queued))
	}
}

func TestXTwiceOnASessionOrWorkerRowStopsThatSession(t *testing.T) {
	for _, s := range []registry.Info{
		{PID: 7, Name: "headless", Worker: "ABC-42", State: registry.Working},
		{PID: 8, Name: "other", State: registry.Idle},
	} {
		m, _ := harness(t, 140, 30)
		m.Registry = registry.New(t.TempDir(), "here", "/tmp/here")
		var stopped []int
		m.StopSession = func(pid int) error {
			stopped = append(stopped, pid)
			return nil
		}
		send(m, SessionsMsg{Sessions: []registry.Info{s}})
		cmdE(m)
		press(m, "x")
		if len(stopped) != 0 {
			t.Fatalf("one x on %s stopped %v", s.Name, stopped)
		}
		if cmd := press(m, "x"); cmd != nil {
			send(m, cmd())
		}
		if !slices.Equal(stopped, []int{s.PID}) {
			t.Errorf("x twice on %s stopped %v, want %d", s.Name, stopped, s.PID)
		}
	}
}

// cursorOn is the target of the item the box's cursor is drawn on.
func cursorOn(t *testing.T, m *Model) sideTarget {
	t.Helper()
	_, targets := m.sidebar()
	stops := sideStops(targets)
	i := m.focusedStop(stops)
	if !m.sideFocused() || i < 0 {
		t.Fatalf("the box has no cursor:\n%s", plainBox(m))
	}
	return stops[i].target
}

func TestCmdEFocusesTheBoxAndEnterOpensTheRunUnderTheCursor(t *testing.T) {
	m, ids := tiledHarness(t, 140, running("first", 1, 40), running("second", 2, 40))
	cmdE(m)
	if got := cursorOn(t, m); got != (sideTarget{run: ids[0]}) {
		t.Fatalf("the cursor starts on %+v, want the first run", got)
	}
	press(m, "j")
	if m.input.Value() != "" {
		t.Errorf("j reached the prompt as %q while the box had the keys", m.input.Value())
	}
	press(m, "enter")
	if m.runView == nil || m.runView.id != ids[1] {
		t.Fatalf("enter on the second run opened %+v", m.runView)
	}
	if m.sideFocus.on {
		t.Error("the box kept the keys after opening a run")
	}
}

func TestTheCursorWrapsAtBothEnds(t *testing.T) {
	m, ids := tiledHarness(t, 140, running("first", 1, 40), running("second", 2, 40))
	cmdE(m)
	press(m, "up")
	if got := cursorOn(t, m); got != (sideTarget{run: ids[1]}) {
		t.Fatalf("up from the first item went to %+v, want the last", got)
	}
	press(m, "down")
	if got := cursorOn(t, m); got != (sideTarget{run: ids[0]}) {
		t.Errorf("down from the last item went to %+v, want the first", got)
	}
}

func TestTheCursorFollowsARunThatMovesToNeedsYou(t *testing.T) {
	m, s := harness(t, 140, 40)
	roster := subagent.NewRoster(nil)
	s.Roster = roster
	var ids []int
	for _, name := range []string{"a", "b", "c"} {
		ids = append(ids, roster.AddForTest(running(name, 1, 40)))
	}
	settle(m)
	cmdE(m)
	press(m, "down")
	press(m, "down")
	roster.SetStateForTest(ids[2], subagent.Waiting)
	settle(m)
	if got := cursorOn(t, m); got != (sideTarget{run: ids[2]}) {
		t.Fatalf("the cursor is on %+v after its run moved to NEEDS YOU:\n%s", got, plainBox(m))
	}
	press(m, "enter")
	if m.runView == nil || m.runView.id != ids[2] {
		t.Errorf("enter opened %+v, want run %d", m.runView, ids[2])
	}
}

func TestCmdEFromTheRailOpensTheBoxAndEscGivesTheKeysBack(t *testing.T) {
	m, _ := tiledHarness(t, 140, running("first", 1, 40))
	m.setSidebar(false)
	cmdE(m)
	if !m.sidebarDrawnOpen() || !m.sideFocused() {
		t.Fatalf("cmd+e on the rail left open=%v focused=%v", m.sidebarDrawnOpen(), m.sideFocused())
	}
	if !strings.Contains(screen(m), sideFocusHint) {
		t.Errorf("the status line does not say how to drive the box:\n%s", screen(m))
	}
	press(m, "esc")
	typeText(m, "x")
	if m.sideFocused() || m.input.Value() != "x" {
		t.Errorf("after esc focused=%v prompt=%q, want the prompt to have the keys", m.sideFocused(), m.input.Value())
	}
	cmdE(m)
	press(m, "q")
	if m.sideFocused() || m.input.Value() != "x" {
		t.Errorf("after q focused=%v prompt=%q, want the keys back with q not typed", m.sideFocused(), m.input.Value())
	}
}

func TestCmdEOverARunViewShowsTheBox(t *testing.T) {
	m, ids := tiledHarness(t, 140, running("first", 1, 40), running("second", 2, 40))
	m.openRun(ids[0])
	cmdE(m)
	if m.runView != nil || !m.sideFocused() {
		t.Fatalf("cmd+e over a run view left view=%v focused=%v", m.runView, m.sideFocused())
	}
}

func TestCmdEWithNothingRunningSaysSo(t *testing.T) {
	m, _ := harness(t, 140, 30)
	cmdE(m)
	if m.sideFocused() || !strings.Contains(screen(m), nothingToOpen) {
		t.Errorf("an empty box took focus=%v:\n%s", m.sideFocused(), screen(m))
	}
}

// boxColumn is the screen column the box's left border is drawn in on row y, -1 when it is not.
func boxColumn(m *Model, y int) int {
	row := []rune(strings.Split(screen(m), "\n")[y])
	at := m.mainWidth()
	if at < len(row) && strings.ContainsRune("╭│╰", row[at]) {
		return at
	}
	return -1
}

func TestTheBoxStartsOpen(t *testing.T) {
	m, _ := harness(t, 140, 30)
	if !m.sidebarOpen || m.sidebarWidth() != sidebarWide {
		t.Fatalf("the box starts %d wide, open=%v; want it open", m.sidebarWidth(), m.sidebarOpen)
	}
}

func TestAnEmptyRailShowsADot(t *testing.T) {
	m, _ := harness(t, 140, 30)
	m.setSidebar(false)
	if got := strings.Split(plainBox(m), "\n"); len(got) != 3 || got[1] != "│ · │" {
		t.Errorf("an empty rail reads:\n%s", plainBox(m))
	}
}

func TestCtrlSOpensAndCollapsesTheBoxAndTheMainColumnFollows(t *testing.T) {
	m, s := harness(t, 140, 30)
	m.setSidebar(false)
	s.Show("hello")
	settle(m)
	rail := m.mainWidth()
	cmdS(m)
	if !m.sidebarOpen || m.mainWidth() != rail-(sidebarWide-sidebarRail) || m.viewport.Width() != m.mainWidth() {
		t.Fatalf("after cmd+s open=%v main=%d viewport=%d, want open with main %d", m.sidebarOpen, m.mainWidth(), m.viewport.Width(), rail-27)
	}
	if !strings.Contains(strings.Split(screen(m), "\n")[m.sidebarTop()], "╭─ running ─") {
		t.Errorf("the open box has no titled top edge:\n%s", screen(m))
	}
	cmdS(m)
	if m.sidebarOpen || m.mainWidth() != rail {
		t.Errorf("a second cmd+s left open=%v main=%d", m.sidebarOpen, m.mainWidth())
	}
}

func TestClickingTheRailOpensAndTheTitleCollapses(t *testing.T) {
	m, _ := harness(t, 140, 30)
	m.setSidebar(false)
	clickAt(m, m.mainWidth()+2, m.sidebarTop()+1)
	if !m.sidebarOpen {
		t.Fatal("a click on the rail did not open the box")
	}
	clickAt(m, m.mainWidth()+1, m.sidebarTop())
	if !m.sidebarOpen {
		t.Fatal("a click on the corner, not the title, collapsed the box")
	}
	x := screenXOf(t, m, m.sidebarTop(), "running")
	clickAt(m, x+3, m.sidebarTop())
	if m.sidebarOpen {
		t.Error("a click on the title did not collapse the box")
	}
}

func TestANarrowScreenRefusesToOpenTheBox(t *testing.T) {
	for _, how := range []struct {
		name string
		do   func(m *Model) tea.Cmd
	}{
		{"cmd+s", cmdS},
		{"cmd+e", cmdE},
		{"rail click", func(m *Model) tea.Cmd {
			_, cmd := m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: m.mainWidth() + 2, Y: m.sidebarTop() + 1})
			return cmd
		}},
	} {
		t.Run(how.name, func(t *testing.T) {
			m, _ := harness(t, 80, 30)
			m.setSidebar(false)
			how.do(m)
			if m.sidebarOpen || m.sidebarWidth() != sidebarRail {
				t.Errorf("a %d-column screen opened the box", m.width)
			}
			if !strings.Contains(screen(m), "too narrow to open the running box") {
				t.Errorf("no notice said why:\n%s", screen(m))
			}
		})
	}
}

func TestShrinkingPastTheMinimumDrawsTheRailAndKeepsTheMode(t *testing.T) {
	m, _ := harness(t, 140, 30)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	if !m.sidebarOpen || m.sidebarWidth() != sidebarRail || boxColumn(m, m.sidebarTop()) != 75 {
		t.Fatalf("at 80 columns open=%v width=%d; want the rail drawn with the mode kept", m.sidebarOpen, m.sidebarWidth())
	}
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	if m.sidebarWidth() != sidebarWide {
		t.Errorf("widening again did not bring the open box back")
	}
}

func TestClickingAnAgentRowOpensItsRun(t *testing.T) {
	m, ids := tiledHarness(t, 140, running("first", 1, 40), running("second", 2, 40))
	_, row := boxLine(t, m, sideTarget{run: ids[1]})
	clickAt(m, m.mainWidth()+8, m.sidebarTop()+2+row)
	if m.runView == nil || m.runView.id != ids[1] {
		t.Fatalf("clicking the second line of run %d's row opened %+v", ids[1], m.runView)
	}
}

func TestClickingAnAgentRowWhileARunIsExpandedSwitchesTheViewToIt(t *testing.T) {
	m, ids := tiledHarness(t, 140, running("first", 1, 40), running("second", 2, 40))
	m.openRun(ids[0])
	_, row := boxLine(t, m, sideTarget{run: ids[1]})
	clickAt(m, m.mainWidth()+8, m.sidebarTop()+2+row)
	if m.runView == nil || m.runView.id != ids[1] {
		t.Fatalf("clicking run %d's row with run %d expanded left %+v", ids[1], ids[0], m.runView)
	}
}

func TestClickingOneOfMyPRsOpensItInTheBrowser(t *testing.T) {
	var opened []string
	was := openURL
	openURL = func(url string) error { opened = append(opened, url); return nil }
	t.Cleanup(func() { openURL = was })
	m, _ := harness(t, 140, 30)
	m.sidebarOpen = true
	send(m, PRsMsg{States: []prs.RepoState{{Repo: "acme/web", Queue: prs.Queue{
		Review: []prs.Item{pr(7, "theirs")},
		Mine:   []prs.Item{pr(1, "first"), pr(2, "second")},
	}}}})
	if box, _ := m.sidebar(); strings.Contains(box, "theirs") {
		t.Errorf("a PR waiting on review is listed with mine:\n%s", box)
	}
	line, row := boxLine(t, m, sideTarget{url: "https://github.com/acme/web/pull/second"})
	if !strings.Contains(line, "second") || strings.Contains(line, "#2") {
		t.Errorf("the row reads %q", ansi.Strip(line))
	}
	runCmd(m, m.onSidebarClick(m.mainWidth()+8, m.sidebarTop()+1+row))
	if len(opened) != 1 || opened[0] != "https://github.com/acme/web/pull/second" {
		t.Fatalf("opened %v, want the second PR", opened)
	}
}

func TestLOnOneOfMyPRsPutsItInFrontOfTheDraftAndGivesTheKeysBack(t *testing.T) {
	m, _ := harness(t, 140, 30)
	m.sidebarOpen = true
	send(m, PRsMsg{States: []prs.RepoState{{Repo: "acme/web", Queue: prs.Queue{Mine: []prs.Item{pr(1, "first"), pr(2, "second")}}}}})
	m.input.SetValue("why so big?")
	cmdE(m)
	press(m, "down")
	press(m, "l")
	want := `About acme/web#2 "second" (https://github.com/acme/web/pull/second): why so big?`
	if got := m.input.Value(); got != want {
		t.Errorf("prompt = %q, want %q", got, want)
	}
	if m.sideFocused() {
		t.Error("l left the box holding the keys")
	}
}

func TestCOnOneOfMyPRsClaimsItAndKeepsTheKeys(t *testing.T) {
	m, _ := harness(t, 140, 30)
	m.sidebarOpen = true
	send(m, PRsMsg{States: []prs.RepoState{{Repo: "acme/web", Queue: prs.Queue{Mine: []prs.Item{pr(1, "first"), pr(2, "second")}}}}})
	cmdE(m)
	press(m, "down")
	press(m, "c")
	if got := submitted(t, m, "/claim"); got != "/claim acme/web#2" {
		t.Errorf("c sent %q, want /claim acme/web#2", got)
	}
	if !m.sideFocused() {
		t.Error("c gave the keys back")
	}
}

func TestOOnOneOfMyPRsOpensItInTheBrowser(t *testing.T) {
	var opened []string
	was := openURL
	openURL = func(url string) error { opened = append(opened, url); return nil }
	t.Cleanup(func() { openURL = was })
	m, _ := harness(t, 140, 30)
	m.sidebarOpen = true
	send(m, PRsMsg{States: []prs.RepoState{{Repo: "acme/web", Queue: prs.Queue{Mine: []prs.Item{pr(1, "first"), pr(2, "second")}}}}})
	cmdE(m)
	press(m, "down")
	runCmd(m, press(m, "o"))
	if len(opened) != 1 || opened[0] != "https://github.com/acme/web/pull/second" {
		t.Errorf("opened %v, want the second PR", opened)
	}
}

func TestThePRUnderTheCursorShowsItsDetailsBesideTheBox(t *testing.T) {
	m, _ := harness(t, 140, 30)
	m.sidebarOpen = true
	send(m, PRsMsg{States: []prs.RepoState{{Repo: "acme/web", Queue: prs.Queue{Mine: []prs.Item{
		pr(1, "first"), pr(2, "[ABC-12] add the export retry with backoff ENDWORD")}}}}})
	cmdE(m)
	if strings.Contains(screen(m), "ENDWORD") {
		t.Fatalf("the second PR's details show with the cursor on the first:\n%s", screen(m))
	}
	press(m, "down")
	if s := screen(m); !strings.Contains(s, "ENDWORD") || !strings.Contains(s, "acme/web#2") {
		t.Errorf("the PR under the cursor should show in full beside the box:\n%s", s)
	}
	press(m, "esc")
	if strings.Contains(screen(m), "ENDWORD") {
		t.Errorf("the details outlived the cursor:\n%s", screen(m))
	}
}

// runAll runs cmd and every command a batch holds, feeding each message back and following a transcript read's next read.
func runAll(m *Model, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case nil:
	case tea.BatchMsg:
		for _, c := range msg {
			runAll(m, c)
		}
	case sessionTranscriptMsg:
		_, next := m.Update(msg)
		runAll(m, next)
	default:
		m.Update(msg)
	}
}

func TestTheSessionUnderTheCursorShowsItsLiveTranscriptBesideTheBox(t *testing.T) {
	log := filepath.Join(t.TempDir(), "other.jsonl")
	say := func(text string) {
		f, err := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		line, _ := json.Marshal(subagent.TranscriptEvent{Kind: subagent.TranscriptText, Text: text})
		f.Write(append(line, '\n'))
	}
	m, _ := harness(t, 140, 30)
	m.Registry = registry.New(t.TempDir(), "here", "/tmp/here")
	other := registry.Info{PID: 4242, Name: "other", State: registry.Working, Transcript: log, UpdatedAt: 1}
	say("FIRSTWORD")
	send(m, SessionsMsg{Sessions: []registry.Info{other}})
	runAll(m, cmdE(m))
	if !strings.Contains(screen(m), "FIRSTWORD") {
		t.Fatalf("the session under the cursor should show its transcript:\n%s", screen(m))
	}
	say("SECONDWORD")
	other.UpdatedAt = 2
	_, cmd := m.Update(SessionsMsg{Sessions: []registry.Info{other}})
	runAll(m, cmd)
	if !strings.Contains(screen(m), "SECONDWORD") {
		t.Errorf("the popup should follow the session as it moves:\n%s", screen(m))
	}
	press(m, "esc")
	if strings.Contains(screen(m), "SECONDWORD") {
		t.Errorf("the popup outlived the cursor:\n%s", screen(m))
	}
}

func TestTheAgentUnderTheCursorShowsItsTaskAndTrailBesideTheBox(t *testing.T) {
	m, s := harness(t, 140, 30)
	s.Roster = subagent.NewRoster(nil)
	s.Roster.AddForTest(subagent.Run{Agent: "research", Name: "first", State: subagent.Running, Task: "FIRSTTASK"})
	s.Roster.AddForTest(subagent.Run{Agent: "coder", Name: "second", State: subagent.Running, Task: "SECONDTASK",
		Trail: []subagent.Entry{{Kind: subagent.EntryTool, Text: "TRAILSTEP"}}})
	settle(m)
	cmdE(m)
	if out := screen(m); !strings.Contains(out, "FIRSTTASK") || strings.Contains(out, "SECONDTASK") {
		t.Fatalf("the popup should show only the run under the cursor:\n%s", out)
	}
	press(m, "down")
	if out := screen(m); !strings.Contains(out, "SECONDTASK") || !strings.Contains(out, "TRAILSTEP") {
		t.Errorf("the popup should follow the cursor to the next run, trail and all:\n%s", out)
	}
	press(m, "esc")
	if strings.Contains(screen(m), "SECONDTASK") {
		t.Errorf("the popup outlived the cursor:\n%s", screen(m))
	}
}

func TestTheCommandUnderTheCursorShowsItsOutputBesideTheBox(t *testing.T) {
	m, _ := harness(t, 140, 30)
	m.snap.Procs = []procs.Info{
		{Command: "make first", Call: "c1", Tail: "FIRSTOUT"},
		{Command: "make second", Call: "c2", Tail: "old line\nSECONDOUT\n"},
	}
	cmdE(m)
	if out := screen(m); !strings.Contains(out, "FIRSTOUT") || strings.Contains(out, "SECONDOUT") {
		t.Fatalf("the popup should show only the command under the cursor:\n%s", out)
	}
	press(m, "down")
	if out := screen(m); !strings.Contains(out, "SECONDOUT") {
		t.Errorf("the popup should follow the cursor to the next command:\n%s", out)
	}
	press(m, "esc")
	if strings.Contains(screen(m), "SECONDOUT") {
		t.Errorf("the popup outlived the cursor:\n%s", screen(m))
	}
}

func TestARunWaitingToLandShowsItsFilesBesideTheBox(t *testing.T) {
	m, s := harness(t, 140, 30)
	s.Roster = subagent.NewRoster(nil)
	s.Roster.AddForTest(subagent.Run{Agent: "coder", Name: "fix", State: subagent.Done, Ended: time.Now(),
		Kept: []string{"internal/KEPTFILE.go", "internal/OTHERFILE.go"}, Result: "REPORTWORD"})
	settle(m)
	cmdE(m)
	if out := screen(m); !strings.Contains(out, "KEPTFILE") || !strings.Contains(out, "OTHERFILE") || !strings.Contains(out, "REPORTWORD") {
		t.Errorf("the popup should list the files waiting to land and the report:\n%s", out)
	}
}

func TestMyStacksAndLonePRsHangInLanesOffOneNodeForTheirBranch(t *testing.T) {
	m, _ := harness(t, 140, 30)
	m.sidebarOpen = true
	on := func(n int, title, head, base string) prs.Item {
		it := pr(n, title)
		it.Head, it.Base = head, base
		return it
	}
	mine := []prs.Item{on(6, "six", "f", "main"), on(5, "five", "e", "c"), on(4, "four", "d", "b"), on(7, "seven", "g", "main"), on(3, "three", "c", "a"), on(2, "two", "b", "a")}
	one := on(1, "one", "a", "main").PR
	send(m, PRsMsg{States: []prs.RepoState{{Repo: "acme/web", Queue: prs.Queue{Mine: mine}, Stack: []prs.PR{one}}}})
	box := plainBox(m)
	if n := strings.Count(box, "◆ main"); n != 1 {
		t.Fatalf("main is drawn %d times, want one node for every PR to branch off:\n%s", n, box)
	}
	if strings.Count(box, "├─╯") != 1 {
		t.Errorf("only the fork should cost a join row, not each lone PR:\n%s", box)
	}
	want := []string{"● four", "● two", "│ ● five", "│ ● three", "├─╯", "· one", "├ ● six", "├ ● seven", "◆ main"}
	at := strings.Index(box, "MY PRS")
	for _, w := range want {
		i := strings.Index(box[at:], w)
		if at < 0 || i < 0 {
			t.Fatalf("%q is missing or out of order in the stack's lanes:\n%s", w, box)
		}
		at += i + len(w)
	}
}

func TestMyPRsFromSeveralReposAreHeadedByTheirRepo(t *testing.T) {
	m, _ := harness(t, 140, 30)
	m.sidebarOpen = true
	send(m, PRsMsg{States: []prs.RepoState{
		{Repo: "acme/web", Queue: prs.Queue{Mine: []prs.Item{pr(1, "webpr")}}},
		{Repo: "acme/api", Queue: prs.Queue{Mine: []prs.Item{pr(2, "apipr")}}},
	}})
	box := plainBox(m)
	at := strings.Index(box, "MY PRS")
	for _, w := range []string{"── acme/web ─", "webpr", "── acme/api ─", "apipr"} {
		i := strings.Index(box[at:], w)
		if at < 0 || i < 0 {
			t.Fatalf("%q is missing or out of order:\n%s", w, box)
		}
		at += i + len(w)
	}

	send(m, PRsMsg{States: []prs.RepoState{{Repo: "acme/web", Queue: prs.Queue{Mine: []prs.Item{pr(1, "webpr")}}}}})
	if box := plainBox(m); strings.Contains(box, "acme/web") {
		t.Errorf("one repo needs no heading:\n%s", box)
	}
}

func TestAClaimedPRShowsTheClaimGlyphAtTheRowsEnd(t *testing.T) {
	m, _ := harness(t, 140, 30)
	m.sidebarOpen = true
	send(m, PRsMsg{States: []prs.RepoState{{Repo: "acme/web", Queue: prs.Queue{Mine: []prs.Item{pr(1, "held"), pr(2, "free")}},
		Claims: map[int]bool{1: true}}}})
	box := plainBox(m)
	ends := func(title string) bool {
		for _, line := range strings.Split(box, "\n") {
			if strings.Contains(line, title) {
				return strings.HasSuffix(strings.TrimRight(line, " │"), claimGlyph)
			}
		}
		t.Fatalf("no row for %q:\n%s", title, box)
		return false
	}
	if !ends("held") || ends("free") {
		t.Errorf("only the claimed PR's row should end in %s:\n%s", claimGlyph, box)
	}
}

func TestAPRRowAfterATreeStillReachesTheBoxsEdge(t *testing.T) {
	m, _ := harness(t, 140, 30)
	m.sidebarOpen = true
	on := func(n int, title, head, base string) prs.Item {
		it := pr(n, title)
		it.Head, it.Base = head, base
		return it
	}
	mine := []prs.Item{on(1, "lone", "c", "main"), on(2, "lower", "a", "main"), on(3, "upper", "b", "a")}
	send(m, PRsMsg{States: []prs.RepoState{{Repo: "acme/web", Queue: prs.Queue{Mine: mine},
		Claims: map[int]bool{1: true, 3: true}}}})
	box := plainBox(m)
	glyphAt := func(title string) int {
		for _, line := range strings.Split(box, "\n") {
			if strings.Contains(line, title) {
				return ansi.StringWidth(line[:strings.LastIndex(line, claimGlyph)])
			}
		}
		t.Fatalf("no row for %q:\n%s", title, box)
		return 0
	}
	if treed, bare := glyphAt("lone"), glyphAt("upper"); treed != bare {
		t.Errorf("the claim glyph after a tree is at column %d, without one at %d:\n%s", treed, bare, box)
	}
}

func TestTheCursorOnASessionColoursTheClaimGlyphOfOnlyThePRsItHolds(t *testing.T) {
	m, _ := harness(t, 140, 30)
	m.Registry = registry.New(t.TempDir(), "here", "/tmp/here")
	m.others = []registry.Info{{PID: 2, Name: "other", Session: "s2", State: registry.Idle}, {PID: 3, Name: "third", Session: "s3", State: registry.Idle}}
	send(m, PRsMsg{States: []prs.RepoState{{Repo: "acme/web", Queue: prs.Queue{Mine: []prs.Item{pr(1, "held"), pr(2, "free")}},
		Claims: map[int]bool{1: false, 2: false}, Holders: map[int]string{1: "s2", 2: "s3"}}}})
	cyan := lipgloss.NewStyle().Foreground(heldColor).Render(claimGlyph)
	marked := func(title string) bool {
		box, _ := m.sidebar()
		for _, line := range strings.Split(box, "\n") {
			if strings.Contains(ansi.Strip(line), title) {
				return strings.Contains(line, cyan)
			}
		}
		t.Fatalf("no row for %q:\n%s", title, ansi.Strip(box))
		return false
	}
	m.focusSidebar()
	if _, _, ok := m.focusedTarget(); !ok || !marked("held") || marked("free") {
		t.Errorf("with the cursor on the session, only the PR it holds should have a cyan claim glyph:\n%s", plainBox(m))
	}
	press(m, "down")
	press(m, "down")
	if marked("held") {
		t.Errorf("the cyan glyph outlived the cursor leaving the session:\n%s", plainBox(m))
	}
}

func TestAWaitingRunNeedsYouAndIsNotAlsoAnAgent(t *testing.T) {
	waiting := running("asks a question", 5, 40)
	waiting.State = subagent.Waiting
	m, ids := tiledHarness(t, 140, running("busy", 1, 40), waiting)
	box := strings.Split(plainBox(m), "\n")
	need, agents := -1, -1
	for i, line := range box {
		switch {
		case strings.Contains(line, "NEEDS YOU"):
			need = i
		case strings.Contains(line, "AGENTS"):
			agents = i
		}
	}
	if need < 0 || agents < need {
		t.Fatalf("NEEDS YOU does not come before AGENTS:\n%s", plainBox(m))
	}
	if got := strings.Count(plainBox(m), "asks a question"); got != 1 {
		t.Errorf("the waiting run is listed %d times:\n%s", got, plainBox(m))
	}
	_, row := boxLine(t, m, sideTarget{run: ids[1]})
	if row+1 > agents {
		t.Errorf("the waiting run is under AGENTS, not NEEDS YOU:\n%s", plainBox(m))
	}
	clickAt(m, m.mainWidth()+8, m.sidebarTop()+1+row)
	if m.runView == nil || m.runView.id != ids[1] {
		t.Errorf("clicking the NEEDS YOU row did not open run %d", ids[1])
	}
}

func TestClickingAToLandRowScrollsToItsRun(t *testing.T) {
	m, s := harness(t, 140, 24)
	roster := subagent.NewRoster(nil)
	s.Roster = roster
	id := roster.AddForTest(subagent.Run{Agent: "coder", Name: "wrap fix", State: subagent.Done,
		Started: time.Now().Add(-time.Minute), Ended: time.Now(), Kept: []string{"a.go", "b.go"}})
	s.ShowRunForTest(id)
	for range 60 {
		s.Show("filler")
	}
	m.sidebarOpen = true
	settle(m)

	line, row := boxLine(t, m, sideTarget{run: id, scroll: true})
	if plain := ansi.Strip(line); !strings.Contains(plain, landGlyph+" wrap fix") || !strings.Contains(plain, "2 files") {
		t.Errorf("the to-land row reads %q", plain)
	}
	if !m.follow {
		t.Fatal("the pane is not at the bottom, so the test proves nothing")
	}
	clickAt(m, m.mainWidth()+8, m.sidebarTop()+1+row)
	item, _ := m.itemFor(sideTarget{run: id})
	if m.runView != nil || m.follow || m.viewport.YOffset() != m.content.first[item] {
		t.Errorf("the click left view=%v following=%v at line %d, want the run's line %d", m.runView, m.follow, m.viewport.YOffset(), m.content.first[item])
	}
}

func TestACrowdedBoxGoesToOneLineAgentsThenCutsTheLargestGroup(t *testing.T) {
	waiting := running("needs me", 5, 40)
	waiting.State = subagent.Waiting
	runs := []subagent.Run{waiting}
	for i := range 6 {
		runs = append(runs, running(fmt.Sprintf("task %d", i), 3, 40))
	}
	m, _ := tiledHarness(t, 140, runs...)
	if strings.Contains(plainBox(m), "+") {
		t.Fatalf("40 rows should hold seven runs uncut:\n%s", plainBox(m))
	}

	m.Update(tea.WindowSizeMsg{Width: 140, Height: 18})
	box := plainBox(m)
	if slices.ContainsFunc(runHats, func(h string) bool { return strings.Contains(box, h) }) || strings.Contains(box, "more") {
		t.Errorf("a box that fits once its agents are one line each still cut or kept two-line rows:\n%s", box)
	}

	m.Update(tea.WindowSizeMsg{Width: 140, Height: 14})
	box = plainBox(m)
	if !strings.Contains(box, "needs me") || !strings.Contains(box, "+") || !strings.Contains(box, "more") {
		t.Errorf("a box past its cap should keep NEEDS YOU and end AGENTS with +N more:\n%s", box)
	}
	if got, cap := len(strings.Split(box, "\n")), m.sidebarCap(); got > cap {
		t.Errorf("the box is %d rows, past its cap of %d", got, cap)
	}
}

func TestADragIntoTheBoxStopsAtTheMainColumn(t *testing.T) {
	m, s := harness(t, 140, 24)
	s.Show(strings.Repeat("word ", 40))
	settle(m)
	y := rowOf(t, m, "word")
	clickAt(m, 2, y)
	send(m, tea.MouseMotionMsg{Button: tea.MouseLeft, X: m.width - 2, Y: y})
	if m.sel.head.col > m.mainWidth()-2 {
		t.Errorf("the drag reached column %d, past the main column's last %d", m.sel.head.col, m.mainWidth()-2)
	}
}

func TestTheBoxSitsInOneColumnOnEveryRow(t *testing.T) {
	m, _ := tiledHarness(t, 140, running("first", 1, 40))
	box, _ := m.sidebar()
	top := m.sidebarTop()
	for y := top; y < top+len(strings.Split(box, "\n")); y++ {
		if got := boxColumn(m, y); got != m.mainWidth() {
			t.Errorf("row %d has the box's border at %d, want %d:\n%s", y, got, m.mainWidth(), screen(m))
		}
	}
}

func TestTheRailCountsEachKindInItsMostUrgentColour(t *testing.T) {
	waiting := running("asks", 5, 40)
	waiting.State = subagent.Waiting
	m, s := harness(t, 140, 30)
	roster := subagent.NewRoster(nil)
	s.Roster = roster
	roster.AddForTest(running("a", 1, 40))
	roster.AddForTest(running("b", 1, 40))
	roster.AddForTest(waiting)
	roster.AddForTest(subagent.Run{Agent: "coder", State: subagent.Done, Ended: time.Now(), Kept: []string{"a.go"}})
	m.setSidebar(false)
	settle(m)
	rows := strings.Split(plainBox(m), "\n")
	want := []string{"│!1 │", "│●2 │", "│" + landGlyph + "1 │"}
	for i, w := range want {
		if rows[i+1] != w {
			t.Errorf("rail row %d is %q, want %q:\n%s", i, rows[i+1], w, plainBox(m))
		}
	}
	if box, _ := m.sidebar(); !strings.Contains(box, colored(runColor(subagent.Running), dot)) {
		t.Errorf("the agents' glyph is not in a running run's colour")
	}
}
