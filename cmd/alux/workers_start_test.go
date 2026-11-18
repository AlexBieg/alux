package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/alexbieg/alux/internal/registry"
)

func startable(t *testing.T) workerDeps {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	config := filepath.Join(home, ".config", "alux")
	if err := os.MkdirAll(config, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config, "settings.json"), []byte(`{"max_workers": 1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	return workerDeps{origin: t.TempDir(), exe: "/bin/true", mode: "local", spawn: func(cmd *exec.Cmd) error {
		child := exec.Command("sleep", "60")
		if err := child.Start(); err != nil {
			return err
		}
		t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
		cmd.Process = child.Process
		return nil
	}}
}

func TestWorkerStartIsRefusedWhileTheSessionsParentIsLiveAndWorksOnceItIsGone(t *testing.T) {
	d := startable(t)
	spawn := d.spawn
	spawned := 0
	d.spawn = func(cmd *exec.Cmd) error { spawned++; return spawn(cmd) }
	const parent = "aaaaaaaaaaaaaaaa"
	others := []registry.Info{{Session: parent}}
	d.gate = func() error { return parentRefusal(parent, others) }
	asked := 0
	yes := func(string, string, string) bool { asked++; return true }

	if _, err := startWorker(context.Background(), workerStartInput{Key: "ABC-1", Task: "go"}, d, yes); err == nil || asked != 0 {
		t.Fatalf("with a live parent: %v after asking %d times", err, asked)
	}

	others = nil
	adoptedMeanwhile := func(string, string, string) bool { others = []registry.Info{{Session: parent}}; return true }
	if _, err := startWorker(context.Background(), workerStartInput{Key: "ABC-1", Task: "go"}, d, adoptedMeanwhile); err == nil || spawned != 0 {
		t.Fatalf("adopted while the user decided: %v, %d spawned", err, spawned)
	}

	others = nil
	if out, err := startWorker(context.Background(), workerStartInput{Key: "ABC-1", Task: "go"}, d, yes); err != nil || spawned != 1 {
		t.Fatalf("with the parent gone: %q, %v, %d spawned", out, err, spawned)
	}
}

func TestWorkerStartRefusesAWorkerPastMaxWorkers(t *testing.T) {
	d := startable(t)
	yes := func(string, string, string) bool { return true }

	out, err := startWorker(context.Background(), workerStartInput{Key: "abc-1", Task: "first"}, d, yes)
	if err != nil || !strings.HasPrefix(out, "worker ABC-1 started: pid ") {
		t.Fatalf("the first worker gave %q, %v", out, err)
	}
	_, err = startWorker(context.Background(), workerStartInput{Key: "ABC-2", Task: "second"}, d, yes)
	if err == nil || !strings.Contains(err.Error(), "MaxWorkers is 1") || !strings.Contains(err.Error(), "settings.json") {
		t.Errorf("a second worker past max_workers 1 gave %v", err)
	}
}

func TestTheCapRefusalMarksAnIdleChildOfThisSession(t *testing.T) {
	d := startable(t)
	d.parent = "aaaaaaaaaaaaaaaa"
	yes := func(string, string, string) bool { return true }
	if _, err := startWorker(context.Background(), workerStartInput{Key: "ABC-1", Task: "first"}, d, yes); err != nil {
		t.Fatal(err)
	}
	d.others = func() []registry.Info {
		return []registry.Info{{Worker: "ABC-1", ParentSession: d.parent, Origin: d.origin, WorkerState: "idle"}}
	}
	_, err := startWorker(context.Background(), workerStartInput{Key: "ABC-2", Task: "second"}, d, yes)
	if err == nil || !strings.Contains(err.Error(), "(ABC-1 (idle child of this session))") {
		t.Errorf("the cap refusal gave %v, want ABC-1 marked as an idle child", err)
	}
	_, err = startWorker(context.Background(), workerStartInput{Key: "ABC-1", Task: "again"}, d, yes)
	if err == nil || !strings.Contains(err.Error(), "already running; stop it first") {
		t.Errorf("restarting a live idle worker's key gave %v", err)
	}
}

func TestAWorkerThatExitsBeforeRegisteringIsReportedWithItsLog(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	logPath := filepath.Join(t.TempDir(), "T-1.log")
	if err := os.WriteFile(logPath, []byte("alux: moving to base main: trunk main@origin does not resolve\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("true")
	if err := startProcess(cmd); err != nil {
		t.Fatal(err)
	}
	err := awaitWorker("T-1", cmd.Process.Pid, logPath)
	if err == nil || !strings.Contains(err.Error(), "exited before it registered") || !strings.Contains(err.Error(), "does not resolve") {
		t.Errorf("a worker that died at start gave %v", err)
	}
}

func TestAWorkerRunsInItsOwnSessionFromTheDefaultWorkspace(t *testing.T) {
	cmd := workerCommand("/bin/alux", "/repo", "ABC-1", "auto", "main", "fix it", "")
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setsid {
		t.Error("the worker shares the TUI's session, so closing its pane would hang it up")
	}
	if cmd.Dir != "/repo" {
		t.Errorf("the worker starts in %s, want the default workspace", cmd.Dir)
	}
	want := []string{"/bin/alux", "--serve", "--worker", "ABC-1", "--mode", "auto", "--base", "main", "--prompt", "fix it"}
	if !slices.Equal(cmd.Args, want) {
		t.Errorf("argv %q, want %q", cmd.Args, want)
	}
}
