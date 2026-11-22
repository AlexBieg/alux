package prs

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/alexbieg/alux/internal/claims"
)

type heard struct {
	notes []string
	wakes int
}

func watcher(p *Poller, h *heard) *claims.Watcher {
	return &claims.Watcher{Ledger: p.Ledger(), Sources: []claims.Source{p.Source()}, Holder: p.Session, Handed: Handed,
		Note: func(s string) { h.notes = append(h.notes, s) }, Wake: func() { h.wakes++ }}
}

func TestAHandedClaimDoesNotRepeatWakesTheWorkerWasGiven(t *testing.T) {
	cache := &Cache{dir: t.TempDir()}
	pr := PR{Number: 9, Title: "T", Checks: "FAILURE", HeadSHA: "abc1234",
		Reviews: []Review{{Author: "jdoe", State: "CHANGES_REQUESTED", SubmittedAt: now.Add(time.Minute)}}}
	red := func(context.Context, string) ([]byte, error) {
		return []byte(`{"data":{"repository":{"pullRequest":{"commits":{"nodes":[{"commit":{"oid":"abc1234","statusCheckRollup":{"state":"FAILURE",` +
			`"contexts":{"nodes":[{"__typename":"CheckRun","name":"unit","status":"COMPLETED","conclusion":"FAILURE","databaseId":7}]}}}}]}}}}}`), nil
	}
	session := func(id string) *Poller {
		p := claimsPoller(cache, id)
		p.gql = red
		p.states = map[string]entry{"o/r": {Viewer: "me", Queue: Queue{Mine: []Item{{PR: pr}}}}}
		return p
	}
	worker := session("worker")
	if _, err := worker.ClaimCommand("o/r#9"); err != nil {
		t.Fatal(err)
	}
	var w heard
	watcher(worker, &w).Tick(context.Background())
	if all := strings.Join(w.notes, "\n"); w.wakes != 1 || !strings.Contains(all, "jdoe CHANGES_REQUESTED") || !strings.Contains(all, "settled red") {
		t.Fatalf("the worker heard %q with %d wakes; want the review and the red round in one wake", w.notes, w.wakes)
	}
	if _, err := worker.HandOff("parent", "W-1"); err != nil {
		t.Fatal(err)
	}
	var h heard
	watcher(session("parent"), &h).Tick(context.Background())
	if h.wakes != 0 || len(h.notes) != 1 || !strings.Contains(h.notes[0], "worker W-1 stopped") {
		t.Errorf("the parent heard %q with %d wakes; want only the hand-off line and no wake", h.notes, h.wakes)
	}
}
