package prs

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alexbieg/alux/internal/agent"
	"github.com/alexbieg/alux/internal/claims"
)

func claimsPoller(cache *Cache, session string) *Poller {
	p := authorPoller(&fakeGitHub{}, &fakeGh{out: "https://github.com/o/r/pull/9\n"}, "h264")
	p.cache, p.Session, p.now = cache, session, func() time.Time { return now }
	return p
}

// holders maps each claimed PR to its holder.
func holders(t *testing.T, cache *Cache) map[string]string {
	t.Helper()
	all, err := claimsPoller(cache, "").ledger().All()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, c := range all {
		out[c.Key.ID] = c.Holder
	}
	return out
}

func TestCreateClaimsTheNewPR(t *testing.T) {
	cache := &Cache{dir: t.TempDir()}
	var shown string
	res := claimsPoller(cache, "s1").runCreate(context.Background(), call(`{"head":"h","title":"t","body":"b"}`), approving(true, &shown))
	if isError(res) {
		t.Fatal("pr_create failed")
	}
	c, ok, err := claimsPoller(cache, "").ledger().Get(prKey("o/r#9"))
	if !ok || err != nil || c.Holder != "s1" || !c.Since.Equal(now) {
		t.Fatalf("claim = %+v, %v, %v; want o/r#9 owned by s1", c, ok, err)
	}
}

func TestClaimToolClaimsThePRInTheConfiguredRepo(t *testing.T) {
	cache := &Cache{dir: t.TempDir()}
	if res := claimsPoller(cache, "s1").runClaim(context.Background(), call(`{"number":9}`), agent.Callbacks{}); isError(res) {
		t.Fatal("pr_claim failed")
	}
	if claims := holders(t, cache); claims["o/r#9"] != "s1" {
		t.Errorf("claims = %v; want o/r#9 owned by s1", claims)
	}
}

func TestClaimToolAsksBeforeTakingAnotherSessionsPR(t *testing.T) {
	cache := &Cache{dir: t.TempDir()}
	if _, err := claimsPoller(cache, "s1").ClaimCommand("O/R#9"); err != nil {
		t.Fatal(err)
	}
	asked := 0
	answer := func(yes bool) agent.Callbacks {
		return agent.Callbacks{Require: func(context.Context, string, string, string) bool { asked++; return yes }}
	}
	b := claimsPoller(cache, "s2")
	if res := b.runClaim(context.Background(), call(`{"number":9}`), answer(false)); !isError(res) {
		t.Fatal("a declined claim reported success")
	}
	if claims := holders(t, cache); claims["o/r#9"] != "s1" {
		t.Fatalf("a declined claim moved the PR: %v", claims)
	}
	if res := b.runClaim(context.Background(), call(`{"number":9}`), answer(true)); isError(res) || asked != 2 {
		t.Fatalf("approved claim failed or asked %d times, want 2", asked)
	}
	if claims := holders(t, cache); claims["o/r#9"] != "s2" {
		t.Errorf("an approved claim left the PR with %v", claims)
	}
}

func TestReleaseToolGivesUpOnlyThisSessionsPR(t *testing.T) {
	cache := &Cache{dir: t.TempDir()}
	if _, err := claimsPoller(cache, "s1").ClaimCommand("O/R#9"); err != nil {
		t.Fatal(err)
	}
	if res := claimsPoller(cache, "s2").runRelease(context.Background(), call(`{"number":9}`), agent.Callbacks{}); !isError(res) {
		t.Fatal("pr_release gave up a PR another session owns")
	}
	if res := claimsPoller(cache, "s1").runRelease(context.Background(), call(`{"number":9}`), agent.Callbacks{}); isError(res) {
		t.Fatal("pr_release failed for the owning session")
	}
	if claims := holders(t, cache); len(claims) != 0 {
		t.Errorf("claims after pr_release = %v", claims)
	}
}

func TestDropClaimsRemovesOnlyExitedSessions(t *testing.T) {
	cache := &Cache{dir: t.TempDir()}
	for session, pr := range map[string]string{"me": "O/R#1", "live": "O/R#2", "gone": "O/R#3"} {
		if _, err := claimsPoller(cache, session).ClaimCommand(pr); err != nil {
			t.Fatal(err)
		}
	}
	if err := claimsPoller(cache, "me").DropClaims(map[string]bool{"live": true}); err != nil {
		t.Fatal(err)
	}
	claims := holders(t, cache)
	if _, ok := claims["o/r#3"]; ok || len(claims) != 2 {
		t.Errorf("claims after the sweep = %v; want only the exited session's dropped", claims)
	}
}

func TestSyncNeverShowsAnExitedSessionsClaim(t *testing.T) {
	cache := &Cache{dir: t.TempDir()}
	if _, err := claimsPoller(cache, "").ledger().Claim(prKey(claimKey(testRepo.Slug(), 3)), "gone", nil); err != nil {
		t.Fatal(err)
	}
	p := session(&github{}, cache, &clock{t: now}, testRepo)
	p.Session, p.Live = "me", func() map[string]bool { return map[string]bool{} }
	p.Sync(context.Background(), false)
	states := p.Snapshot()
	if len(states) != 1 || len(states[0].Claims) != 0 {
		t.Errorf("states after the first sync = %+v; want one repo with the exited session's claim gone", states)
	}
}

func TestReleaseAllDropsOnlyThisSessionsClaims(t *testing.T) {
	cache := &Cache{dir: t.TempDir()}
	for pr, session := range map[string]string{"O/R#1": "me", "O/R#2": "me", "O/R#3": "other"} {
		if _, err := claimsPoller(cache, session).ClaimCommand(pr); err != nil {
			t.Fatal(err)
		}
	}
	released, err := claimsPoller(cache, "me").ReleaseAll()
	if err != nil || !slices.Equal(released, []string{"o/r#1", "o/r#2"}) {
		t.Fatalf("released %v, %v; want o/r#1 and o/r#2", released, err)
	}
	if claims := holders(t, cache); len(claims) != 1 || claims["o/r#3"] != "other" {
		t.Errorf("claims after ReleaseAll = %v; want only the other session's", claims)
	}
}

func TestHandOffGivesTheParentTheWorkersClaimsAndTellsItOnce(t *testing.T) {
	cache := &Cache{dir: t.TempDir()}
	for pr, session := range map[string]string{"O/R#1": "worker", "O/R#2": "worker", "O/R#3": "other"} {
		if _, err := claimsPoller(cache, session).ClaimCommand(pr); err != nil {
			t.Fatal(err)
		}
	}
	if moved, err := claimsPoller(cache, "worker").HandOff("parent", "W-1"); err != nil || !slices.Equal(moved, []string{"o/r#1", "o/r#2"}) {
		t.Fatalf("handed %v, %v; want o/r#1 and o/r#2", moved, err)
	}
	parent := claimsPoller(cache, "parent")
	if owned, _ := parent.Owned(); len(owned) != 2 {
		t.Fatalf("parent owns %v; want both handed PRs", owned)
	}
	var lines []string
	wakes := 0
	w := &claims.Watcher{Ledger: parent.Ledger(), Holder: "parent", Handed: Handed,
		Note: func(s string) { lines = append(lines, s) }, Wake: func() { wakes++ }}
	w.Tick(context.Background())
	if len(lines) != 1 || !strings.Contains(lines[0], "W-1") || !strings.Contains(lines[0], "o/r#1, o/r#2") || wakes != 0 {
		t.Fatalf("handed lines = %q, %d wakes; want one line naming W-1 and both PRs, and no wake", lines, wakes)
	}
	lines = nil
	if w.Tick(context.Background()); len(lines) != 0 {
		t.Errorf("a second tick said %q; want nothing", lines)
	}
	if claims := holders(t, cache); claims["o/r#3"] != "other" {
		t.Errorf("another session's claim moved: %v", claims)
	}
}

func TestOwnClaimUpdatesAtOnceAndOthersShowAsNotMine(t *testing.T) {
	cache := &Cache{dir: t.TempDir()}
	a, b := claimsPoller(cache, "s1"), claimsPoller(cache, "s2")
	updates := 0
	a.OnUpdate = func() { updates++ }
	if _, err := a.ClaimCommand("O/R#9"); err != nil || updates != 1 {
		t.Fatalf("/claim sent %d updates, %v; want one", updates, err)
	}
	if _, err := b.ClaimCommand("O/R#8"); err != nil {
		t.Fatal(err)
	}
	if !a.claimsMoved() {
		t.Fatal("another session's claim went unnoticed")
	}
	a.mu.Lock()
	got, holders := a.claimsIn("o/r")
	a.mu.Unlock()
	if len(got) != 2 || !got[9] || got[8] {
		t.Errorf("claims = %v; want 9 as this session's and 8 as another's", got)
	}
	if holders[9] != "s1" || holders[8] != "s2" {
		t.Errorf("holders = %v; want 9 held by s1 and 8 by s2", holders)
	}
}

func TestClaimMovesAndReleaseRemoves(t *testing.T) {
	cache := &Cache{dir: t.TempDir()}
	a, b := claimsPoller(cache, "s1"), claimsPoller(cache, "s2")
	if _, err := a.ClaimCommand("O/R#9"); err != nil {
		t.Fatal(err)
	}
	out, err := b.ClaimCommand("https://github.com/o/r/pull/9")
	if err != nil || !strings.Contains(out, "moved from session s1") {
		t.Fatalf("/claim from a second session = %q, %v", out, err)
	}
	if owned, _ := a.Owned(); len(owned) != 0 {
		t.Error("the first session still owns the PR")
	}
	if _, err := a.ReleaseCommand("#9"); err == nil {
		t.Error("a session released a PR another session owns")
	}
	if _, err := b.ReleaseCommand("9"); err != nil {
		t.Fatal(err)
	}
	if claims := holders(t, cache); len(claims) != 0 {
		t.Errorf("claims after release = %v", claims)
	}
}
