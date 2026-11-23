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
	if head, foot := runRows(m); !showsCrop(head, foot, runCrop(m.snap.Runs[0])) {
		t.Fatalf("a run that just finished shows %q over %q, want its ripe crop", head, foot)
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

func TestAFailedSubagentWilts(t *testing.T) {
	m, advance := finishing(t, subagent.Failed)
	advance(flourishFor)
	tick(m)
	if head, foot := runRows(m); !strings.Contains(head, cropWilted.art[0]) || !strings.Contains(foot, cropWilted.art[1]) {
		t.Errorf("a failed run still in the box shows %q over %q, want it wilted", head, foot)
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

func TestAFinishedSubagentShowsNoCrop(t *testing.T) {
	m := agentHarness(t, 100, subagent.Done)
	if head, foot := runRows(m); strings.ContainsAny(head+foot, "▀▄█┃") {
		t.Errorf("a run finished before the pane saw it live still shows %q over %q", head, foot)
	}
}

func TestEveryCropRowIsOneWidthAndMasked(t *testing.T) {
	all := []crop{cropSeed, cropSprout, cropWilted}
	for _, c := range crops {
		all = append(all, c, c.unripened())
	}
	for _, c := range all {
		for row := range 2 {
			if w := ansi.StringWidth(c.art[row]); w != aluxWide {
				t.Errorf("%s row %d %q is %d cells wide", c.name, row, c.art[row], w)
			}
			if len([]rune(c.mask[row])) != len([]rune(c.art[row])) {
				t.Errorf("%s row %d's mask %q does not cover its art %q", c.name, row, c.mask[row], c.art[row])
			}
		}
	}
}

func showsCrop(head, foot string, c crop) bool {
	return strings.Contains(head, c.art[0]) && strings.Contains(foot, c.art[1])
}

func TestANewRunGrowsFromSeedToItsUnripeCrop(t *testing.T) {
	m, s := harness(t, 100, 24)
	now := time.Now()
	m.now = func() time.Time { return now }
	roster := subagent.NewRoster(nil)
	s.Roster = roster
	s.ShowRunForTest(roster.AddForTest(subagent.Run{Agent: "research", Name: "code read", State: subagent.Running, Started: now}))
	m.sidebarOpen = true
	settle(m)
	unripe := runCrop(m.snap.Runs[0]).unripened()
	for _, stage := range []crop{cropSeed, cropSprout, unripe} {
		if head, foot := runRows(m); !showsCrop(head, foot, stage) {
			t.Errorf("at %s the run reads %q over %q, want %q over %q", now.Sub(m.snap.Runs[0].Started), head, foot, stage.art[0], stage.art[1])
		}
		now = now.Add(cropStage)
		tick(m)
	}
}

func TestTheCropSitsBetweenTheDotAndTheNameWithTheKindBesideItsFoot(t *testing.T) {
	m := agentHarness(t, 100, subagent.Running)
	c := runCrop(m.snap.Runs[0]).unripened()
	head, foot := runRows(m)
	if !strings.Contains(head, "● "+c.art[0]+" code read") {
		t.Errorf("the first row reads %q, want the %s's top between the dot and the name", head, c.name)
	}
	if strings.Contains(foot, stepCount(m.snap.Runs[0])) {
		t.Errorf("the second row still counts steps: %q", foot)
	}
	if !strings.Contains(foot, c.art[1]+" research") {
		t.Errorf("the second row does not put the kind beside the %s's foot: %q", c.name, foot)
	}
}

func TestACropKeepsItsSlotWhenAnEarlierRunsCropGoesAway(t *testing.T) {
	m, _ := tiledHarness(t, 140, running("first", 1, 40), running("second", 1, 40))
	first, second := m.snap.Runs[0], m.snap.Runs[1]
	if cropSlot(second) == 0 || cropSlot(second) == cropSlot(first) {
		t.Fatalf("slots %d and %d cannot tell a kept slot from a packed one", cropSlot(first), cropSlot(second))
	}
	m.snap.Runs = m.snap.Runs[1:]
	from := m.mainWidth() + cropSlot(second)*aluxWide
	layers := m.fieldLayers(m.mainWidth(), 0)
	if len(layers) == 0 {
		t.Fatal("the second run shows no crop")
	}
	for _, layer := range layers {
		if x := layer.GetX(); x < from || x >= from+aluxWide {
			t.Fatalf("the second run's crop has a cell at column %d, want it to stay in %d..%d", x, from, from+aluxWide-1)
		}
	}
}

func TestARunsCropGrowsAtTheFootInFrontOfTheAlux(t *testing.T) {
	m, _ := tiledHarness(t, 140, running("first", 1, 40))
	_, y := aluxCell(m)
	x := m.mainWidth() + cropSlot(m.snap.Runs[0])*aluxWide
	c := runCrop(m.snap.Runs[0]).unripened()
	lines := strings.Split(ansi.Strip(screen(m)), "\n")
	for row := range 2 {
		got := []rune(ansi.Cut(lines[y+1+row], x, x+aluxWide))
		for i, cell := range []rune(c.art[row]) {
			if cell != ' ' && got[i] != cell {
				t.Errorf("row %d of his patch reads %q, want the %s's %q in front of him", row, string(got), c.name, c.art[row])
				break
			}
		}
	}
}
