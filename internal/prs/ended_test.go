package prs

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/alexbieg/alux/internal/claims"
)

func TestEndedReleasesMergedAndClosedClaimsAndKeepsTheRest(t *testing.T) {
	cache := &Cache{dir: t.TempDir()}
	p := claimsPoller(cache, "me")
	for pr, title := range map[string]string{"o/r#1": "One", "o/r#2": "Two", "o/r#3": "Three"} {
		if _, err := p.ClaimCommand(pr); err != nil {
			t.Fatal(err)
		}
		seen, _ := json.Marshal(prCursor{Seen: &seenPR{Title: title}})
		if err := p.ledger().Advance(prKey(pr), "me", seen); err != nil {
			t.Fatal(err)
		}
	}
	p.gql = func(context.Context, string) ([]byte, error) {
		return []byte(`{"data":{"p0":{"pullRequest":{"state":"MERGED"}},"p1":{"pullRequest":{"state":"OPEN"}},"p2":{"pullRequest":{"state":"CLOSED"}}}}`), nil
	}
	var notices []string
	w := &claims.Watcher{Ledger: p.Ledger(), Sources: []claims.Source{p.Source()}, Holder: "me",
		Note: func(s string) { notices = append(notices, s) }, Wake: func() {}}
	w.Tick(context.Background())
	notice := strings.Join(notices, "\n")
	if !strings.Contains(notice, `o/r#1 "One" merged`) || !strings.Contains(notice, `o/r#3 "Three" closed`) || strings.Contains(notice, "o/r#2") {
		t.Errorf("notice = %q; want #1 merged and #3 closed only", notice)
	}
	if claims := holders(t, cache); len(claims) != 1 || claims["o/r#2"] != "me" {
		t.Errorf("claims = %v; want only the open PR still claimed", claims)
	}

	p.gql = func(context.Context, string) ([]byte, error) { return nil, errors.New("offline") }
	notices = nil
	if w.Tick(context.Background()); len(notices) != 0 {
		t.Errorf("a failed lookup gave %q; want silence", notices)
	}
	if c, ok, _ := p.ledger().Get(prKey("o/r#2")); !ok || !strings.Contains(string(c.Cursor), "Two") {
		t.Errorf("after a failed lookup the claim is %+v; want the PR kept to look up again", c)
	}
}
