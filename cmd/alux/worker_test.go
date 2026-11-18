package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexbieg/alux/internal/agent"
	"github.com/alexbieg/alux/internal/orchestrator"
	"github.com/alexbieg/alux/internal/registry"
	"github.com/alexbieg/alux/internal/session"
	"github.com/alexbieg/alux/internal/skillrun"
	"github.com/alexbieg/alux/internal/workers"
)

func TestAnIdleWorkerWithASkillOpenIsStalledOnlyWhenNoSubagentOfItsOwnIsLive(t *testing.T) {
	idle := session.Snapshot{Skill: &session.SkillView{Name: "dev-cycle"}}
	if got := workerState(idle, "", 1); got != "running" {
		t.Errorf("idle while its coder runs reads %q, want running", got)
	}
	if got := workerState(idle, "", 0); got != "stalled" {
		t.Errorf("idle with nothing running reads %q, want stalled", got)
	}
}

func TestAnIdleWorkerWithNoSkillRunReadsIdleOnlyOnceNothingIsQueued(t *testing.T) {
	if got := workerState(session.Snapshot{}, "", 0); got != "idle" {
		t.Errorf("a finished skill-less turn reads %q, want idle", got)
	}
	queued := session.Snapshot{Queued: []session.Queued{{Text: "the task"}}}
	if got := workerState(queued, "", 0); got != "running" {
		t.Errorf("a task not yet picked up reads %q, want running", got)
	}
}

func TestAWorkerEndsOnlyOnceItsSkillRunClosedAndTheSessionIsIdle(t *testing.T) {
	dir := t.TempDir()
	s := session.New(&agent.Agent{}, nil)
	run := &workerRun{key: "ABC-1", dir: dir, s: s, reg: registry.New(filepath.Join(dir, "sessions"), "t", dir), finished: make(chan workers.Final, 1)}
	s.SetBusyForTest(true)
	run.ended = skillrun.Finished
	run.publish()
	if _, err := os.Stat(filepath.Join(dir, "final.json")); err == nil {
		t.Fatal("the worker ended while its closing turn was still running")
	}
	s.PushAssistantForTest("PR is up.")
	s.SetBusyForTest(false)
	run.publish()
	run.publish()
	var final workers.Final
	if err := workers.ReadJSON(filepath.Join(dir, "final.json"), &final); err != nil || final.State != workers.Done || final.Message != "PR is up." {
		t.Fatalf("final.json = %+v, %v", final, err)
	}
	if got := <-run.finished; got != final || len(run.finished) != 0 {
		t.Fatalf("finished %+v, and %d more", got, len(run.finished))
	}
}

const adoptSelf = "1111111111111111"

func adoptable(t *testing.T) (*workerRun, *parentage, workers.Meta) {
	t.Helper()
	dir := t.TempDir()
	meta := workers.Meta{V: workers.Version, Origin: "acme/app", PID: 41, Session: adoptSelf, Mode: "auto", Log: "w.log", ParentSession: "aaaaaaaaaaaaaaaa"}
	if err := workers.WriteJSON(filepath.Join(dir, "worker.json"), meta); err != nil {
		t.Fatal(err)
	}
	run := &workerRun{key: "ABC-1", dir: dir, reg: registry.New(filepath.Join(dir, "sessions"), "t", dir)}
	p := newParentage(adoptSelf, meta.ParentSession, run.reg)
	p.onChange = run.recordParent
	return run, p, meta
}

func TestAWorkerRefusesAdoptionWhileItsParentIsLive(t *testing.T) {
	run, p, meta := adoptable(t)
	err := p.adopt("bbbbbbbbbbbbbbbb", []registry.Info{{Session: "aaaaaaaaaaaaaaaa"}})
	if err == nil || !strings.Contains(err.Error(), "aaaaaaaaaaaaaaaa") {
		t.Fatalf("adopting from a live parent returned %v, want a refusal naming it", err)
	}
	var got workers.Meta
	if err := workers.ReadJSON(filepath.Join(run.dir, "worker.json"), &got); err != nil || got != meta {
		t.Errorf("worker.json after a refusal = %+v, %v", got, err)
	}
}

func TestAdoptionIsRefusedWhenTheParentHasALiveParentOrIsTheTargetsChild(t *testing.T) {
	cases := map[string][]registry.Info{
		"parent has a live parent":     {{Session: "bbbbbbbbbbbbbbbb", ParentSession: "cccccccccccccccc"}, {Session: "cccccccccccccccc"}},
		"parent is the target's child": {{Session: "bbbbbbbbbbbbbbbb", ParentSession: adoptSelf}},
		"target has a live child":      {{Session: "bbbbbbbbbbbbbbbb"}, {Session: "dddddddddddddddd", ParentSession: adoptSelf}},
	}
	for name, others := range cases {
		t.Run(name, func(t *testing.T) {
			run, p, _ := adoptable(t)
			p.parent = ""
			if err := p.adopt("bbbbbbbbbbbbbbbb", others); err == nil {
				t.Fatal("the adoption went through, making the tree two levels deep")
			}
			if got := run.reg.Own().ParentSession; got != "" {
				t.Errorf("a refused adoption published parent %q", got)
			}
		})
	}
}

func TestAdoptingAnOrphanPublishesAndRecordsTheNewParent(t *testing.T) {
	run, p, meta := adoptable(t)
	if err := p.adopt("bbbbbbbbbbbbbbbb", nil); err != nil {
		t.Fatal(err)
	}
	if got := run.reg.Own().ParentSession; got != "bbbbbbbbbbbbbbbb" {
		t.Errorf("registry publishes parent %q", got)
	}
	var got workers.Meta
	if err := workers.ReadJSON(filepath.Join(run.dir, "worker.json"), &got); err != nil {
		t.Fatal(err)
	}
	meta.ParentSession = "bbbbbbbbbbbbbbbb"
	if got != meta {
		t.Errorf("worker.json = %+v, want %+v", got, meta)
	}
}

func TestTakingTheParentEnvRemovesItFromTheEnvironment(t *testing.T) {
	t.Setenv(parentEnv, "aaaaaaaaaaaaaaaa")
	if got := takeParentEnv(); got != "aaaaaaaaaaaaaaaa" {
		t.Errorf("read %q", got)
	}
	if v, ok := os.LookupEnv(parentEnv); ok {
		t.Errorf("%s=%q is still set, so a session started from this one's shell would become its child", parentEnv, v)
	}
}

func TestTheParentEndedNoteFiresOnTheSecondAbsentTickOnly(t *testing.T) {
	const parent = "aaaaaaaaaaaaaaaa"
	live := []registry.Info{{Session: parent, Name: "fix\nthe build"}}
	var w parentWatch
	steps := []struct {
		parent string
		others []registry.Info
		ended  bool
	}{
		{parent, live, false},
		{parent, nil, false},
		{parent, nil, true},
		{parent, nil, false},
		{parent, live, false},
		{parent, nil, false},
		{"bbbbbbbbbbbbbbbb", nil, false},
		{"bbbbbbbbbbbbbbbb", nil, false},
	}
	for i, st := range steps {
		name, ended := w.tick(st.parent, st.others)
		if ended != st.ended {
			t.Fatalf("tick %d: ended %t, want %t", i, ended, st.ended)
		}
		if ended && name != "fixthe build "+parent {
			t.Errorf("tick %d named the parent %q", i, name)
		}
	}
}

func TestAParentAlreadyDeadAtStartIsReportedOnce(t *testing.T) {
	var w parentWatch
	var fired int
	for range 4 {
		if _, ended := w.tick("aaaaaaaaaaaaaaaa", nil); ended {
			fired++
		}
	}
	if fired != 1 {
		t.Errorf("a dead parent at start was reported %d times, want once", fired)
	}
}

func TestWorkerStartIsRefusedForTheChildOfAnOrphanedWorker(t *testing.T) {
	others := []registry.Info{{Session: "aaaaaaaaaaaaaaaa", Worker: "ABC-1"}}
	d := workerDeps{origin: t.TempDir(), gate: func() error { return parentRefusal("aaaaaaaaaaaaaaaa", others) }}
	_, err := startWorker(context.Background(), workerStartInput{Task: "go"}, d, func(string, string, string) bool {
		t.Error("asked the user, though the session's worker parent is live")
		return true
	})
	if err == nil || !strings.Contains(err.Error(), "this session has a parent (aaaaaaaaaaaaaaaa)") {
		t.Errorf("worker_start under a live worker parent gave %v", err)
	}
}

func TestParentNameIsOneLineCappedAndEndsWithTheID(t *testing.T) {
	others := []registry.Info{{Session: "aaaaaaaaaaaaaaaa", Name: "\x1b[31m" + strings.Repeat("x", 50) + "\r\n"}}
	want := "[31m" + strings.Repeat("x", 36) + " aaaaaaaaaaaaaaaa"
	if got := parentName("aaaaaaaaaaaaaaaa", others); got != want {
		t.Errorf("parentName = %q, want %q", got, want)
	}
	if got := parentName("aaaaaaaaaaaaaaaa", nil); got != "aaaaaaaaaaaaaaaa" {
		t.Errorf("an absent parent is named %q, want its bare id", got)
	}
}

func TestWorkerFlagsAreRefusedWithoutServeOrModeWithHereOrWithoutASlot(t *testing.T) {
	cases := []struct {
		name         string
		here, serve  bool
		worker, mode string
		slot         *orchestrator.Slot
		wantErr      bool
	}{
		{"no serve", false, false, "abc-1", "local", &orchestrator.Slot{}, true},
		{"no mode", false, true, "abc-1", "", &orchestrator.Slot{}, true},
		{"unknown mode", false, true, "abc-1", "yolo", &orchestrator.Slot{}, true},
		{"with --here", true, true, "abc-1", "local", &orchestrator.Slot{}, true},
		{"no slot", false, true, "abc-1", "local", nil, true},
		{"complete", false, true, "abc-1", "read-only", &orchestrator.Slot{}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			key, mode, err := checkWorker(c.here, c.serve, c.worker, c.mode)
			if err == nil {
				err = requireSlot(true, c.slot)
			}
			if (err != nil) != c.wantErr {
				t.Fatalf("err %v, want error %t", err, c.wantErr)
			}
			if !c.wantErr && (key != "ABC-1" || mode != session.ModeReadOnly) {
				t.Fatalf("got %q %q", key, mode)
			}
		})
	}
}
