package claims

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var at = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

func ledger(t *testing.T) (*File, string) {
	path := filepath.Join(t.TempDir(), "claims.json")
	return NewFile(path, "pr", func() time.Time { return at }), path
}

func TestOnlyTheHolderReleasesAndALostClaimIgnoresAdvance(t *testing.T) {
	l, _ := ledger(t)
	k := Key{Kind: "pr", ID: "o/r#9"}
	if _, err := l.Claim(k, "s1", json.RawMessage(`{"n":1}`)); err != nil {
		t.Fatal(err)
	}
	if err := l.Release(k, "s2"); !errors.Is(err, ErrNotHolder) {
		t.Fatalf("Release by a non-holder = %v; want ErrNotHolder", err)
	}
	if c, ok, _ := l.Get(k); !ok || c.Holder != "s1" {
		t.Fatalf("after a refused Release the claim is %+v, %v; want it still s1's", c, ok)
	}
	if _, err := l.Claim(k, "s2", json.RawMessage(`{"n":2}`)); err != nil {
		t.Fatal(err)
	}
	if err := l.Advance(k, "s1", json.RawMessage(`{"n":3}`)); err != nil {
		t.Fatalf("Advance by the old holder = %v; want a silent no-op", err)
	}
	if c, _, _ := l.Get(k); c.Holder != "s2" || !sameJSON(c.Cursor, json.RawMessage(`{"n":2}`)) {
		t.Errorf("after the old holder's Advance the claim is %+v; want s2's with its cursor unchanged", c)
	}
}

func TestAnOldFormatEntryIsReadAsAFreshPRClaim(t *testing.T) {
	l, path := ledger(t)
	old := `{"o/r#9":{"session":"s1","claimed_at":"2026-11-20T09:00:00Z","from":"W-1"}}`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	c, ok, err := l.Get(Key{Kind: "pr", ID: "o/r#9"})
	if err != nil || !ok || c.Holder != "s1" || !c.Since.Equal(at) || c.From != "W-1" || len(c.Cursor) != 0 {
		t.Errorf("old entry read as %+v, %v, %v; want s1's pr claim since %v from W-1 with no cursor", c, ok, err, at)
	}
}
