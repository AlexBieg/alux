package session

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/alexbieg/alux/internal/mockapi"
	"github.com/alexbieg/alux/internal/workers"
)

func TestAClaimedWorkerSurvivesNewSessionAndRidesOnTheNextPrompt(t *testing.T) {
	s, server := newTestSession(t, mockapi.Turn{Text: "heard"})
	claimed := false
	s.ClaimWorkers = func() []workers.Finished {
		if claimed {
			return nil
		}
		claimed = true
		return []workers.Finished{{Key: "ABC-1", Final: workers.Final{V: workers.Version, State: workers.Done, How: "finished", Message: "PR is up."}}}
	}
	s.collectWorkers()
	if out := transcript(s.Snapshot()); !strings.Contains(out, "worker ABC-1 finished: done") {
		t.Errorf("no info line for the claim:\n%s", out)
	}

	s.NewSession()
	s.Submit("hi")
	settled(t, s, "heard")
	raw, err := json.Marshal(server.LastRequest()["messages"])
	if err != nil {
		t.Fatal(err)
	}
	sent := string(raw)
	block, hi := strings.Index(sent, "Worker ABC-1 finished: done (finished)"), strings.LastIndex(sent, "hi")
	if block < 0 || !strings.Contains(sent, "PR is up.") || hi < block {
		t.Errorf("the worker block did not precede the prompt:\n%s", sent)
	}
}

func claimOnce(key string) func() []workers.Finished {
	claimed := false
	return func() []workers.Finished {
		if claimed {
			return nil
		}
		claimed = true
		return []workers.Finished{{Key: key, Final: workers.Final{V: workers.Version, State: workers.Done, How: "finished", Message: "PR is up."}}}
	}
}

func TestAWakeWithOnlyAWorkerFinalStartsATurnCarryingIt(t *testing.T) {
	s, server := newTestSession(t, mockapi.Turn{Text: "read it"})
	s.ClaimWorkers = claimOnce("ABC-1")
	s.Wake()
	snap := settled(t, s, "read it")
	if !sentToModel(server, "Worker ABC-1 finished: done (finished)") {
		t.Error("the woken turn did not carry the worker block")
	}
	if !strings.Contains(transcript(snap), "a worker finished") {
		t.Errorf("no info line for the woken turn:\n%s", transcript(snap))
	}
}

func TestAWorkerFinalFromBeforeAClearIsMarked(t *testing.T) {
	s, server := newTestSession(t, mockapi.Turn{Text: "heard"})
	s.NoteWorker("ABC-1")
	s.NewSession()
	s.ClaimWorkers = claimOnce("ABC-1")
	s.Submit("hi")
	settled(t, s, "heard")
	raw, err := json.Marshal(server.LastRequest()["messages"])
	if err != nil {
		t.Fatal(err)
	}
	sent := string(raw)
	mark, block := strings.Index(sent, "Worker ABC-1 was started before /clear"), strings.Index(sent, "Worker ABC-1 finished")
	if mark < 0 || block < mark {
		t.Errorf("the final from before /clear was not marked ahead of its block:\n%s", sent)
	}
}
