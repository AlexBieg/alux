package commands

import (
	"fmt"
	"strings"
	"testing"

	"github.com/alexbieg/alux/internal/registry"
	"github.com/alexbieg/alux/internal/workers"
)

func TestWorkersSendHandsTheRestOfTheLineToTheNamedWorker(t *testing.T) {
	var sent []string
	SendWorker = func(pid int, text string) error {
		sent = append(sent, fmt.Sprintf("%d %s", pid, text))
		return nil
	}
	t.Cleanup(func() { SendWorker = nil })
	ctx := Context{Workers: func() []workers.Worker {
		return []workers.Worker{{Key: "ABC-1", PID: 41, State: "running"}}
	}}
	if got := run(t, "workers", "send abc-1 hi there", ctx); got != "sent to ABC-1" {
		t.Errorf("send to a live worker showed %q", got)
	}
	if len(sent) != 1 || sent[0] != "41 hi there" {
		t.Errorf("sent %v, want hi there to pid 41", sent)
	}
}

func TestWorkersStopStopsTheNamedWorkersPID(t *testing.T) {
	var stopped []int
	StopWorker = func(pid int) error {
		stopped = append(stopped, pid)
		return nil
	}
	t.Cleanup(func() { StopWorker = nil })
	if got := run(t, "workers", "stop abc-1", liveWorker); got != "stopped ABC-1" {
		t.Errorf("stopping a live worker showed %q", got)
	}
	if len(stopped) != 1 || stopped[0] != 41 {
		t.Errorf("stopped %v, want pid 41", stopped)
	}
}

func TestWorkersCompletesVerbsThenOnlyLiveKeysAfterStop(t *testing.T) {
	WorkerList = func() []workers.Worker {
		return []workers.Worker{{Key: "ABC-1", State: "idle"}, {Key: "ABC-2", State: "done"}}
	}
	t.Cleanup(func() { WorkerList = nil })
	if _, got := Complete("/workers st"); len(got) != 1 || got[0].Value != "stop" {
		t.Errorf("/workers st completed to %v, want stop", got)
	}
	if _, got := Complete("/workers stop "); len(got) != 1 || got[0].Value != "ABC-1" {
		t.Errorf("/workers stop completed to %v, want only the live ABC-1", got)
	}
}

func adoptingAs(t *testing.T, own registry.Info) *[]string {
	t.Helper()
	var adopted []string
	AdoptWorker = func(pid int, parent string) error {
		adopted = append(adopted, fmt.Sprintf("%d %s", pid, parent))
		return nil
	}
	Own = func() registry.Info { return own }
	t.Cleanup(func() { AdoptWorker, Own = nil, nil })
	return &adopted
}

var liveWorker = Context{Workers: func() []workers.Worker {
	return []workers.Worker{{Key: "ABC-1", PID: 41, State: "idle"}}
}}

func TestWorkersAdoptSendsThisSessionIDToTheNamedWorker(t *testing.T) {
	adopted := adoptingAs(t, registry.Info{Session: "bbbbbbbbbbbbbbbb"})
	if got := run(t, "workers", "adopt abc-1", liveWorker); got != "adopted ABC-1" {
		t.Errorf("adopting a live worker showed %q", got)
	}
	if len(*adopted) != 1 || (*adopted)[0] != "41 bbbbbbbbbbbbbbbb" {
		t.Errorf("adopted %v, want this session's id sent to pid 41", *adopted)
	}
}

func TestWorkersAdoptFromAPaneWhoseSessionHasAParentIsRefused(t *testing.T) {
	adopted := adoptingAs(t, registry.Info{Session: "bbbbbbbbbbbbbbbb", ParentSession: "cccccccccccccccc"})
	if got := run(t, "workers", "adopt ABC-1", liveWorker); !strings.HasPrefix(got, "could not adopt ABC-1: ") {
		t.Errorf("adopting from a session with a parent showed %q", got)
	}
	if len(*adopted) != 0 {
		t.Errorf("a session with a parent asked to adopt: %v", *adopted)
	}
}

func TestWorkersAdoptByPIDReachesAPlainSessionTheLedgerDoesNotList(t *testing.T) {
	adopted := adoptingAs(t, registry.Info{Session: "bbbbbbbbbbbbbbbb"})
	if got := run(t, "workers", "adopt 4242", liveWorker); got != "adopted pid 4242" {
		t.Errorf("adopting a plain session by pid showed %q", got)
	}
	if len(*adopted) != 1 || (*adopted)[0] != "4242 bbbbbbbbbbbbbbbb" {
		t.Errorf("adopted %v, want this session's id sent to pid 4242", *adopted)
	}
}
