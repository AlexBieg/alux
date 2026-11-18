package ui

import (
	"strings"
	"testing"

	"github.com/alexbieg/alux/internal/ask"
	"github.com/alexbieg/alux/internal/registry"
	"github.com/alexbieg/alux/internal/workers"
)

type answer struct {
	pid     int
	id      string
	approve bool
}

// parkWorker has pid 99 report p as parked and returns where m's answers to it land.
func parkWorker(m *Model, p workers.Prompt) *[]answer {
	var answers []answer
	m.ParkedPrompt = func(pid int) (workers.Prompt, bool) { return p, pid == 99 }
	m.AnswerPrompt = func(pid int, id string, approve bool, _ *ask.Answer) (bool, error) {
		answers = append(answers, answer{pid, id, approve})
		return true, nil
	}
	return &answers
}

func workerWaiting(key, promptID string) SessionsMsg {
	return SessionsMsg{Sessions: []registry.Info{{PID: 99, Name: "headless", Worker: key, PromptID: promptID, State: registry.Waiting}}}
}

func TestYAnswersTheWorkerPromptOnScreenWhenTheOwnSessionParksBehindIt(t *testing.T) {
	m, s := harness(t, 80, 40)
	answers := parkWorker(m, workers.Prompt{ID: "99-1", Kind: "approval", Label: "$ make worker"})
	send(m, workerWaiting("ABC-1", "99-1"))
	if out := screen(m); !strings.Contains(out, "[ABC-1]") || !strings.Contains(out, "make worker") {
		t.Fatalf("the worker prompt is not on screen:\n%s", out)
	}

	own := s.ParkForTest("$ own command")
	settle(m)
	if out := screen(m); !strings.Contains(out, "[ABC-1]") || strings.Contains(out, "own command") {
		t.Fatalf("the own park took the screen from the worker prompt:\n%s", out)
	}

	press(m, "y")
	if len(*answers) != 1 || (*answers)[0] != (answer{99, "99-1", true}) {
		t.Errorf("answers %+v, want 99-1 approved at pid 99", *answers)
	}
	select {
	case ok := <-own:
		t.Fatalf("y approved the own prompt (%v) behind the worker's", ok)
	default:
	}
	if s.Snapshot().Pending == "" {
		t.Fatal("the own prompt was resolved by the worker's answer")
	}
	settle(m)
	if out := screen(m); !strings.Contains(out, "own command") || strings.Contains(out, "[ABC-1]") {
		t.Errorf("the own prompt did not come up once the worker was answered:\n%s", out)
	}
}

func TestTheOwnPromptIsShownBeforeAWaitingWorkerPrompt(t *testing.T) {
	m, s := harness(t, 80, 40)
	parkWorker(m, workers.Prompt{ID: "99-1", Kind: "approval", Label: "$ make worker"})
	s.ParkForTest("$ own command")
	settle(m)
	send(m, workerWaiting("ABC-1", "99-1"))
	if out := screen(m); !strings.Contains(out, "own command") || strings.Contains(out, "[ABC-1]") {
		t.Errorf("the worker prompt was shown ahead of the own one:\n%s", out)
	}
}

func TestAWorkerPromptTheRegistryNoLongerNamesIsNotShown(t *testing.T) {
	m, _ := harness(t, 80, 40)
	parkWorker(m, workers.Prompt{ID: "99-1", Kind: "approval", Label: "$ make worker"})
	send(m, workerWaiting("ABC-1", "99-2"))
	if out := screen(m); strings.Contains(out, "[ABC-1]") {
		t.Errorf("a prompt the worker has moved past was shown:\n%s", out)
	}
}

func TestAWorkerPromptFromAnotherRepoIsNotShown(t *testing.T) {
	m, _ := harness(t, 80, 40)
	parkWorker(m, workers.Prompt{ID: "99-1", Kind: "approval", Label: "$ make worker"})
	m.Origin = "/repo"
	msg := workerWaiting("ABC-1", "99-1")
	msg.Sessions[0].Origin = "/other"
	send(m, msg)
	if out := screen(m); strings.Contains(out, "[ABC-1]") {
		t.Errorf("another repo's worker prompt was shown:\n%s", out)
	}
}

// childOf is pid 99 waiting on a prompt for the session parent, beside the panes in others.
func childOf(parent string, others ...registry.Info) SessionsMsg {
	msg := workerWaiting("ABC-1", "99-1")
	msg.Sessions[0].ParentSession = parent
	msg.Sessions = append(msg.Sessions, others...)
	return msg
}

var workerQuestion = workers.Prompt{ID: "99-1", Kind: "question", Question: &ask.Question{Question: "which one?", Options: []ask.Option{{Label: "a"}}}}

func ownSession(t *testing.T, m *Model, id string) {
	m.Registry = registry.New(t.TempDir(), "here", "/tmp/here")
	m.Registry.Publish(registry.Patch{Session: &id})
}

func TestAQuestionWithAnotherLiveParentIsQueuedOnlyOnceTheParentIsGone(t *testing.T) {
	m, _ := harness(t, 80, 40)
	ownSession(t, m, "me")
	parkWorker(m, workerQuestion)
	send(m, childOf("p1", registry.Info{PID: 5, Name: "parent", Session: "p1"}))
	if out := screen(m); strings.Contains(out, "[ABC-1]") {
		t.Fatalf("another live session's worker question was shown here:\n%s", out)
	}
	send(m, childOf("p1"))
	if out := screen(m); !strings.Contains(out, "[ABC-1]") {
		t.Errorf("an orphaned worker's question was not shown:\n%s", out)
	}
}

func TestTheParentPaneLeavesItsWorkersQuestionToItsAgent(t *testing.T) {
	m, _ := harness(t, 80, 40)
	ownSession(t, m, "p1")
	parkWorker(m, workerQuestion)
	send(m, childOf("p1"))
	if out := screen(m); strings.Contains(out, "[ABC-1]") {
		t.Errorf("the parent pane showed its worker's question beside its agent's relay:\n%s", out)
	}
}

func TestTheParentPaneQueuesItsWorkersApproval(t *testing.T) {
	m, _ := harness(t, 80, 40)
	ownSession(t, m, "p1")
	parkWorker(m, workers.Prompt{ID: "99-1", Kind: "approval", Label: "$ make worker"})
	send(m, childOf("p1"))
	if out := screen(m); !strings.Contains(out, "[ABC-1]") {
		t.Errorf("the parent pane did not show its worker's approval:\n%s", out)
	}
}

func TestAnApprovalIsQueuedInAnotherPaneOnlyWhileTheParentIsDetached(t *testing.T) {
	m, _ := harness(t, 80, 40)
	ownSession(t, m, "me")
	parkWorker(m, workers.Prompt{ID: "99-1", Kind: "approval", Label: "$ make worker"})
	send(m, childOf("p1", registry.Info{PID: 5, Session: "p1"}))
	if out := screen(m); strings.Contains(out, "[ABC-1]") {
		t.Fatalf("an approval was shown here while its parent pane is attached:\n%s", out)
	}
	send(m, childOf("p1", registry.Info{PID: 5, Session: "p1", Detached: true}))
	if out := screen(m); !strings.Contains(out, "[ABC-1]") {
		t.Fatalf("an approval was not shown here while its parent is detached:\n%s", out)
	}
	send(m, childOf("p1", registry.Info{PID: 5, Session: "p1"}))
	if out := screen(m); !strings.Contains(out, "[ABC-1]") {
		t.Errorf("the approval on screen was dropped when its parent reattached:\n%s", out)
	}
}

func TestAnAnswerAnotherPaneGaveFirstIsReportedAndTakenOffScreen(t *testing.T) {
	m, _ := harness(t, 80, 40)
	parkWorker(m, workers.Prompt{ID: "99-1", Kind: "approval", Label: "$ make worker"})
	m.AnswerPrompt = func(int, string, bool, *ask.Answer) (bool, error) { return false, nil }
	send(m, workerWaiting("ABC-1", "99-1"))
	press(m, "y")
	settle(m)
	out := screen(m)
	if !strings.Contains(out, "[ABC-1] was already answered elsewhere") {
		t.Errorf("losing the answer race was not reported:\n%s", out)
	}
	if strings.Contains(out, "make worker") {
		t.Errorf("the prompt another pane answered stayed on screen:\n%s", out)
	}
}

func TestAPlainChildsQuestionIsQueuedInNoPaneWhileItsParentLives(t *testing.T) {
	plain := func(others ...registry.Info) SessionsMsg {
		msg := childOf("p1", others...)
		msg.Sessions[0].Worker = ""
		return msg
	}
	m, _ := harness(t, 80, 40)
	ownSession(t, m, "p1")
	parkWorker(m, workerQuestion)
	send(m, plain())
	if out := screen(m); strings.Contains(out, "[99]") {
		t.Errorf("the parent pane showed its plain child's question:\n%s", out)
	}

	m, _ = harness(t, 80, 40)
	ownSession(t, m, "me")
	parkWorker(m, workerQuestion)
	send(m, plain(registry.Info{PID: 5, Name: "parent", Session: "p1"}))
	if out := screen(m); strings.Contains(out, "[99]") {
		t.Errorf("another pane showed a plain child's question:\n%s", out)
	}
}

func TestParentDetachedFindsAWorkerLabelledParent(t *testing.T) {
	others := []registry.Info{{Session: "w1", Worker: "ABC-1", Detached: true}}
	if !parentDetached("w1", others) {
		t.Error("a detached worker-labelled parent was not found")
	}
}
