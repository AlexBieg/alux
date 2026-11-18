package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/alexbieg/alux/internal/agent"
	"github.com/alexbieg/alux/internal/attach"
	"github.com/alexbieg/alux/internal/procs"
	"github.com/alexbieg/alux/internal/registry"
	"github.com/alexbieg/alux/internal/session"
	"github.com/alexbieg/alux/internal/workers"
)

func TestTheMailboxDeliversInOrderAndNeverBlocksTheSender(t *testing.T) {
	ready := make(chan struct{})
	got := make(chan tea.Msg, 100)
	send := mailbox(ready, func(msg tea.Msg) { got <- msg })
	for i := range 100 {
		send(i)
	}
	close(ready)
	for want := range 100 {
		select {
		case msg := <-got:
			if msg != want {
				t.Fatalf("message %d arrived as %v", want, msg)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("message %d never arrived", want)
		}
	}
}

func TestAFinishWithNoTUIAttachedIsLeftUnseen(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "serve")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	s := session.New(&agent.Agent{}, nil)
	srv, err := attach.Listen(filepath.Join(dir, "s.sock"), s)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	reg := registry.New(filepath.Join(dir, "sessions"), "served", dir)
	publish, _ := servedState(s, srv, reg, nil)

	s.SetBusyForTest(true)
	publish()
	if got := reg.Own(); got.State != registry.Working || got.Unseen {
		t.Fatalf("while working: %+v", got)
	}
	s.SetBusyForTest(false)
	publish()
	if got := reg.Own(); got.State != registry.Idle || !got.Unseen {
		t.Fatalf("a finish with nobody attached was not left unseen: %+v", got)
	}
}

func TestATurnEndingWithABackgroundCommandBumpsOnlyOnceItsTasksFinish(t *testing.T) {
	var l turnLog
	l.observe(session.Snapshot{Busy: true}, nil)
	if l.observe(session.Snapshot{Procs: []procs.Info{{}}}, nil) {
		t.Fatal("bumped while a background command was still running")
	}
	if !l.observe(session.Snapshot{}, nil) || l.last.Turns != 1 {
		t.Fatalf("once the command finished: turns %d, want 1", l.last.Turns)
	}
	if l.observe(session.Snapshot{}, nil) {
		t.Error("bumped again with no turn in between")
	}
}

func TestAWorkingWaitingIdlePathBumpsOnce(t *testing.T) {
	var l turnLog
	bumps := 0
	for _, snap := range []session.Snapshot{{Busy: true}, {Busy: true, Pending: "run make", PromptSeq: 1}, {Busy: true}, {}, {}} {
		if l.observe(snap, nil) {
			bumps++
		}
	}
	if bumps != 1 || l.last.Turns != 1 {
		t.Errorf("%d bumps to turn %d, want one to turn 1", bumps, l.last.Turns)
	}
}

func TestTheCaptureIsThatTurnsReplyOrNoReplyNeverAnOlderOne(t *testing.T) {
	var l turnLog
	items := []session.Item{{Kind: session.KindUser, Text: "fix it"}, {Kind: session.KindAssistant, Text: "fixed "}}
	l.observe(session.Snapshot{Busy: true, Items: items}, nil)
	l.observe(session.Snapshot{Items: items}, func() string { return "done" })
	if l.last != (workers.Report{Turns: 1, How: "done", Text: "fixed"}) {
		t.Fatalf("first capture %+v", l.last)
	}
	items = append(items, session.Item{Kind: session.KindInfo, Text: "↻ a child reported — picking it up"})
	l.observe(session.Snapshot{Busy: true, Items: items}, nil)
	l.observe(session.Snapshot{Items: items}, func() string { return "" })
	if l.last != (workers.Report{Turns: 2, Text: "(no reply)"}) {
		t.Errorf("a woken turn with no reply captured %+v, want (no reply)", l.last)
	}
}

func TestLeavingAWorkerPaneNeverStopsTheWorker(t *testing.T) {
	if stopsOnQuit(registry.Info{Worker: "ABC-1"}, true) {
		t.Error("quitting a pane attached to a worker would stop the worker")
	}
	if !stopsOnQuit(registry.Info{}, true) {
		t.Error("quitting a pane attached to a session would not stop it")
	}
}
