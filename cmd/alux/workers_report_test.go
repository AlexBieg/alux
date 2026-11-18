package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/alexbieg/alux/internal/registry"
	"github.com/alexbieg/alux/internal/workers"
)

type offered struct {
	key   string
	turns int
}

// fetcherFor is a fetcher whose children report the turns published in their registry entries.
func fetcherFor(t *testing.T) (*reportFetcher, *[]offered, map[int]int) {
	t.Helper()
	var got []offered
	turns := map[int]int{}
	f := &reportFetcher{
		report: func(pid int) (workers.Report, error) {
			return workers.Report{Turns: turns[pid], Text: fmt.Sprintf("reply %d", turns[pid])}, nil
		},
		offer: func(key, _ string, turns int, _ string) bool { got = append(got, offered{key, turns}); return true },
		wake:  func() {},
		after: func(time.Duration, func()) { t.Error("retried, though every fetch succeeded") },
	}
	return f, &got, turns
}

func tick(f *reportFetcher, turns map[int]int, children ...registry.Info) {
	for _, c := range children {
		turns[c.PID] = c.Turns
	}
	f.record(children)
	f.fetch()
}

func TestAChildSeenOnTheFirstTickIsNotReplayedAndANewTurnIsDeliveredOnce(t *testing.T) {
	f, got, turns := fetcherFor(t)
	present := registry.Info{PID: 41, Session: "c1", Worker: "ABC-1", ParentSession: replySelf, Turns: 3}
	tick(f, turns, present)
	if len(*got) != 0 {
		t.Fatalf("a child present on the first tick replayed %+v", *got)
	}
	present.Turns = 4
	tick(f, turns, present)
	tick(f, turns, present)
	if want := []offered{{"ABC-1", 4}}; fmt.Sprint(*got) != fmt.Sprint(want) {
		t.Fatalf("after one new turn offered %+v, want %+v", *got, want)
	}
	if !f.covered("c1", 4) {
		t.Error("the delivered turn is not counted as covered")
	}

	adopted := registry.Info{PID: 43, Session: "c2", ParentSession: replySelf, Turns: 5}
	tick(f, turns, present, adopted)
	if len(*got) != 1 {
		t.Errorf("a child adopted after the first tick replayed its earlier turns: %+v", *got)
	}
}

func TestAChildThisSessionStartedReportsItsFirstTurn(t *testing.T) {
	f, got, turns := fetcherFor(t)
	tick(f, turns)
	f.markFresh("ABC-2")
	tick(f, turns, registry.Info{PID: 44, Session: "c3", Worker: "ABC-2", ParentSession: replySelf, Turns: 1})
	if want := []offered{{"ABC-2", 1}}; fmt.Sprint(*got) != fmt.Sprint(want) {
		t.Errorf("a worker this session started offered %+v, want %+v", *got, want)
	}
}

func idleChildEntry() registry.Info {
	return registry.Info{PID: 42, Session: "c1", Worker: "ABC-1", ParentSession: replySelf, Origin: "/repo", WorkerState: "idle", Detached: true, Turns: 2}
}

func TestStopSkipsAskingOnlyWhenEveryConditionHolds(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cases := []struct {
		name      string
		edit      func(*registry.Info)
		delivered bool
		key       string
		asks      bool
	}{
		{"idle own detached child, report delivered", func(*registry.Info) {}, true, "ABC-1", false},
		{"plain child, idle", func(o *registry.Info) { o.Worker, o.WorkerState, o.State = "", "", registry.Idle }, true, "42", false},
		{"stalled", func(o *registry.Info) { o.WorkerState = "stalled" }, true, "ABC-1", true},
		{"attached", func(o *registry.Info) { o.Detached = false }, true, "ABC-1", true},
		{"report undelivered", func(*registry.Info) {}, false, "ABC-1", true},
		{"tasks running", func(o *registry.Info) { o.Tasks = 1 }, true, "ABC-1", true},
		{"another session's child", func(o *registry.Info) { o.ParentSession = "session-2" }, true, "ABC-1", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			entry := idleChildEntry()
			c.edit(&entry)
			asked, stopped := 0, 0
			d := stopDeps{origin: "/repo", self: replySelf,
				others:    func() []registry.Info { return []registry.Info{entry} },
				delivered: func(registry.Info) bool { return c.delivered },
				stop:      func(pid int) error { stopped = pid; return nil }}
			out, err := stopWorker(c.key, d, func(string, string, string) bool { asked++; return true })
			if err != nil {
				t.Fatal(err)
			}
			if (asked > 0) != c.asks || stopped != 42 {
				t.Errorf("asked %d times and stopped pid %d, want asking %t and pid 42", asked, stopped, c.asks)
			}
			if unasked := strings.Contains(out, "without asking"); unasked == c.asks {
				t.Errorf("result %q", out)
			}
		})
	}
}

func TestStopRefusesWhenThePIDNoLongerMapsToTheSameSession(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	reads, stopped := 0, false
	d := stopDeps{origin: "/repo", self: replySelf,
		others: func() []registry.Info {
			reads++
			entry := idleChildEntry()
			if reads > 1 {
				entry.Session = "c9"
			}
			return []registry.Info{entry}
		},
		delivered: func(registry.Info) bool { return true },
		stop:      func(int) error { stopped = true; return nil }}
	if _, err := stopWorker("ABC-1", d, nil); err == nil || stopped {
		t.Errorf("a pid now running another session gave %v, stopped %t", err, stopped)
	}
}
