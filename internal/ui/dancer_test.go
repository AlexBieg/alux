package ui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alexbieg/alux/internal/subagent"
	"github.com/charmbracelet/x/ansi"
)

func agentHarness(t *testing.T, width int, state subagent.State) *Model {
	t.Helper()
	m, s := harness(t, width, 24)
	roster := subagent.NewRoster(nil)
	s.Roster = roster
	s.ShowRunForTest(roster.AddForTest(subagent.Run{Agent: "research", Name: "code read", State: state, Task: "read the code",
		Step: 12, MaxSteps: 30, Started: time.Now().Add(-time.Minute)}))
	m.sidebarOpen = true
	settle(m)
	return m
}

const runHead = "code read · research"

// runRows is the run's two rows in the running box, empty when the run has none.
func runRows(m *Model) (string, string) {
	box, targets := m.sidebar()
	lines := strings.Split(ansi.Strip(box), "\n")
	for i, tg := range targets {
		if tg.run != 0 && !tg.scroll {
			return lines[i+1], lines[i+2]
		}
	}
	return "", ""
}

// finishing starts a subagent running against a clock the test moves, then ends it in state.
func finishing(t *testing.T, state subagent.State) (*Model, func(time.Duration)) {
	t.Helper()
	m := agentHarness(t, 100, subagent.Running)
	now := time.Now()
	m.now = func() time.Time { return now }
	roster(m).SetStateForTest(m.snap.Runs[0].ID, state)
	settle(m)
	return m, func(d time.Duration) { now = now.Add(d) }
}

func TestAFinishedSubagentStaysABeatThenLeavesTheBox(t *testing.T) {
	m, advance := finishing(t, subagent.Done)
	if head, foot := runRows(m); !showsMini(head, foot, runMini(m.snap.Runs[0]).cheering()) {
		t.Fatalf("a run that just finished shows %q over %q, want its mini cheering", head, foot)
	}
	top := m.transcriptTop()

	advance(flourishFor)
	tick(m)
	if box := plainBox(m); strings.Contains(box, runHead) {
		t.Errorf("after the window the run is still in the box:\n%s", box)
	}
	if !strings.Contains(screen(m), runHead) || m.transcriptTop() != top {
		t.Errorf("the transcript moved when the run left the box:\n%s", screen(m))
	}
}

func TestAFailedSubagentSlumps(t *testing.T) {
	m, advance := finishing(t, subagent.Failed)
	advance(flourishFor)
	tick(m)
	if head, foot := runRows(m); !showsMini(head, foot, runMini(m.snap.Runs[0]).slumped()) {
		t.Errorf("a failed run still in the box shows %q over %q, want its mini slumped", head, foot)
	}
}

func TestTheTranscriptHeadShowsNoAlux(t *testing.T) {
	for _, state := range []subagent.State{subagent.Running, subagent.Idle, subagent.Waiting} {
		m := agentHarness(t, 80, state)
		head := ansi.Cut(ansi.Strip(rowWith(t, m, runHead)), 0, m.mainWidth())
		if strings.ContainsAny(head, "▝▘") {
			t.Errorf("%s: the transcript head %q shows him, who belongs in the running box", state, head)
		}
	}
}

func TestSessionsSideBySideDoNotGlanceTogether(t *testing.T) {
	var a, b []string
	for tick := range 10 * gazeHold {
		a = append(a, gaze(1, tick))
		b = append(b, gaze(2, tick))
	}
	if slices.Equal(a, b) {
		t.Errorf("runs 1 and 2 look the same way on every tick: %v", a)
	}
}

func TestAFinishedSubagentShowsNoMini(t *testing.T) {
	m := agentHarness(t, 100, subagent.Done)
	if head, foot := runRows(m); strings.ContainsAny(head+foot, "▀▄█┃") {
		t.Errorf("a run finished before the pane saw it live still shows %q over %q", head, foot)
	}
}

func TestEveryMiniPoseIsOneWidthAndMasked(t *testing.T) {
	hats := map[string]bool{}
	for id := range 200 {
		c := runMini(subagent.Run{ID: id})
		hats[c.hatCells()] = true
		for _, pose := range []mini{c, c.cheering(), c.slumped()} {
			for row := range 2 {
				if w := ansi.StringWidth(pose.art[row]); w != aluxWide {
					t.Errorf("row %d %q is %d cells wide", row, pose.art[row], w)
				}
				if len([]rune(pose.mask[row])) != len([]rune(pose.art[row])) {
					t.Errorf("row %d's mask %q does not cover its art %q", row, pose.mask[row], pose.art[row])
				}
			}
		}
	}
	if len(hats) != len(miniHats) {
		t.Errorf("200 runs wore %d of the %d mini hats", len(hats), len(miniHats))
	}
}

func showsMini(head, foot string, c mini) bool {
	return strings.Contains(head, c.art[0]) && strings.Contains(foot, c.art[1])
}

func TestTheMiniSitsBetweenTheDotAndTheNameWithTheKindBesideItsFace(t *testing.T) {
	m := agentHarness(t, 100, subagent.Running)
	c := runMini(m.snap.Runs[0])
	head, foot := runRows(m)
	if !strings.Contains(head, "● "+c.art[0]+" code read") {
		t.Errorf("the first row reads %q, want the mini's hat between the dot and the name", head)
	}
	if strings.Contains(foot, stepCount(m.snap.Runs[0])) {
		t.Errorf("the second row still counts steps: %q", foot)
	}
	if !strings.Contains(foot, c.art[1]+" research") {
		t.Errorf("the second row does not put the kind beside the mini's face: %q", foot)
	}
}

func TestAMiniKeepsItsSlotWhenAnEarlierRunsMiniGoesAway(t *testing.T) {
	m, _ := tiledHarness(t, 140, running("first", 1, 40), running("second", 1, 40))
	first, second := m.snap.Runs[0], m.snap.Runs[1]
	if miniSlot(second) == 0 || miniSlot(second) == miniSlot(first) {
		t.Fatalf("slots %d and %d cannot tell a kept slot from a packed one", miniSlot(first), miniSlot(second))
	}
	m.snap.Runs = m.snap.Runs[1:]
	from := m.mainWidth() + miniSlot(second)*aluxWide
	layers := m.miniLayers(m.mainWidth(), 0)
	if len(layers) == 0 {
		t.Fatal("the second run shows no mini")
	}
	for _, layer := range layers {
		if x := layer.GetX(); x < from || x >= from+aluxWide {
			t.Fatalf("the second run's mini has a cell at column %d, want it to stay in %d..%d", x, from, from+aluxWide-1)
		}
	}
}

func TestARunsMiniStandsAtTheFootInFrontOfTheAlux(t *testing.T) {
	m, _ := tiledHarness(t, 140, running("first", 1, 40))
	_, y := aluxCell(m)
	x := m.mainWidth() + miniSlot(m.snap.Runs[0])*aluxWide
	c := runMini(m.snap.Runs[0])
	lines := strings.Split(ansi.Strip(screen(m)), "\n")
	for row := range 2 {
		got := []rune(ansi.Cut(lines[y+1+row], x, x+aluxWide))
		for i, cell := range []rune(c.art[row]) {
			if cell != ' ' && got[i] != cell {
				t.Errorf("row %d of his patch reads %q, want the mini's %q in front of him", row, string(got), c.art[row])
				break
			}
		}
	}
}
