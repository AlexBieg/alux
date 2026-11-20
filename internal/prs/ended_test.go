package prs

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestEndedReleasesMergedAndClosedClaimsAndKeepsTheRest(t *testing.T) {
	cache := &Cache{dir: t.TempDir()}
	p := claimsPoller(cache, "me")
	for _, pr := range []string{"O/R#1", "O/R#2", "O/R#3"} {
		if _, err := p.ClaimCommand(pr); err != nil {
			t.Fatal(err)
		}
	}
	gone := map[string]PR{"o/r#1": {Title: "One"}, "o/r#2": {Title: "Two"}, "o/r#3": {Title: "Three"}}
	p.gql = func(context.Context, string) ([]byte, error) {
		return []byte(`{"data":{"p0":{"pullRequest":{"state":"MERGED"}},"p1":{"pullRequest":{"state":"OPEN"}},"p2":{"pullRequest":{"state":"CLOSED"}}}}`), nil
	}
	notice, keep := p.Ended(gone)
	if !strings.Contains(notice, `o/r#1 "One" merged`) || !strings.Contains(notice, `o/r#3 "Three" closed`) || strings.Contains(notice, "o/r#2") {
		t.Errorf("notice = %q; want #1 merged and #3 closed only", notice)
	}
	if _, ok := keep["o/r#2"]; !ok || len(keep) != 1 {
		t.Errorf("keep = %v; want only the open PR", keep)
	}
	if claims, _ := cache.readClaims(); len(claims) != 1 || claims["o/r#2"].Session != "me" {
		t.Errorf("claims = %v; want only the open PR still claimed", claims)
	}

	p.gql = func(context.Context, string) ([]byte, error) { return nil, errors.New("offline") }
	if notice, keep := p.Ended(map[string]PR{"o/r#2": {}}); notice != "" || len(keep) != 1 {
		t.Errorf("a failed lookup gave %q and kept %v; want silence and the PR kept", notice, keep)
	}
}
