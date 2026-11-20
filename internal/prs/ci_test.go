package prs

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func done(name, conclusion string, id int64, required bool) checkContext {
	return checkContext{Type: "CheckRun", Name: name, Status: "COMPLETED", Conclusion: conclusion, DatabaseID: id,
		StartedAt: "2026-01-01T00:00:00Z", IsRequired: required}
}

func running(name string, required bool) checkContext {
	return checkContext{Type: "CheckRun", Name: name, Status: "IN_PROGRESS", IsRequired: required}
}

func TestFailuresWhileChecksRunWakeOnceWhenTheySettle(t *testing.T) {
	now := time.Unix(0, 0)
	r, line := advance(CIRound{}, "abc1234", []checkContext{done("lint", "FAILURE", 1, false), running("unit", false)}, now)
	if line != "" {
		t.Fatalf("woke with checks still running: %q", line)
	}
	r, line = advance(r, "abc1234", []checkContext{done("lint", "FAILURE", 1, false), done("unit", "FAILURE", 2, false)}, now.Add(time.Minute))
	if !strings.Contains(line, "2 failing: lint, unit") {
		t.Fatalf("settled line = %q; want both failures in one", line)
	}
	if _, line = advance(r, "abc1234", []checkContext{done("lint", "FAILURE", 1, false), done("unit", "FAILURE", 2, false)}, now.Add(2*time.Minute)); line != "" {
		t.Errorf("the same round woke twice: %q", line)
	}
}

func TestACheckThatNeverFinishesCannotHoldTheWakeBack(t *testing.T) {
	now := time.Unix(0, 0)
	optional := []checkContext{done("unit", "FAILURE", 1, true), running("merge-queue", false)}
	if _, line := advance(CIRound{}, "abc1234", optional, now); !strings.Contains(line, "still pending: merge-queue") {
		t.Errorf("required checks done, optional pending: line = %q; want a wake naming the pending check", line)
	}

	unrequired := []checkContext{done("unit", "FAILURE", 1, false), running("merge-queue", false)}
	r, line := advance(CIRound{}, "abc1234", unrequired, now)
	if line != "" {
		t.Fatalf("no required checks: woke before the quiet period: %q", line)
	}
	if _, line = advance(r, "abc1234", unrequired, now.Add(ciQuiet)); line == "" {
		t.Error("no required checks: still silent after the quiet period")
	}
}

func TestAReRunThatFailsAgainWakesAgainAndSaysSo(t *testing.T) {
	now := time.Unix(0, 0)
	r, _ := advance(CIRound{}, "abc1234", []checkContext{done("unit", "FAILURE", 1, false)}, now)
	_, line := advance(r, "abc1234", []checkContext{done("unit", "FAILURE", 2, false)}, now.Add(time.Minute))
	if !strings.Contains(line, "unit (failed last round too)") {
		t.Errorf("re-run line = %q; want a new wake marking the repeat", line)
	}
}

func TestARoundThatSettlesGreenWakesOnce(t *testing.T) {
	now := time.Unix(0, 0)
	r, _ := advance(CIRound{}, "abc1234", []checkContext{running("unit", true)}, now)
	r, line := advance(r, "abc1234", []checkContext{done("unit", "SUCCESS", 1, true)}, now.Add(time.Minute))
	if line != "checks settled green at abc1234" {
		t.Fatalf("settled line = %q; want a green wake", line)
	}
	if _, line = advance(r, "abc1234", []checkContext{done("unit", "SUCCESS", 1, true)}, now.Add(2*time.Minute)); line != "" {
		t.Errorf("the same green round woke twice: %q", line)
	}
}

func TestAGreenRollupWakesOnlyAfterAWatchedRoundOrANewHead(t *testing.T) {
	p := &Poller{now: func() time.Time { return time.Unix(0, 0) }}
	green := func(sha string) map[string]PR {
		return map[string]PR{"o/r#1": {Title: "T", Checks: "SUCCESS", HeadSHA: sha}}
	}
	notice, rounds := p.CI(nil, green("abc1234"))
	if notice != "" {
		t.Fatalf("a PR first seen green woke: %q", notice)
	}
	if notice, rounds = p.CI(rounds, green("abc1234")); notice != "" {
		t.Fatalf("an unchanged green PR woke: %q", notice)
	}
	if notice, _ = p.CI(rounds, green("def5678")); !strings.Contains(notice, `o/r#1 "T": checks settled green at def5678`) {
		t.Errorf("a new head that went green gave %q; want a green wake", notice)
	}
	watched := map[string]CIRound{"o/r#1": {woke: "abc1234|7"}}
	if notice, _ = p.CI(watched, green("abc1234")); !strings.Contains(notice, "settled green") || strings.Contains(notice, "Read every failure") {
		t.Errorf("a re-run that went green gave %q; want a green wake without the failure advice", notice)
	}
}

func TestChecksWaitOnTheHeadJustPushedNotTheStaleSnapshot(t *testing.T) {
	p := &Poller{now: func() time.Time { return time.Unix(0, 0) }, cache: &Cache{dir: t.TempDir()}, Session: "s1"}
	if _, err := p.cache.claim("o/r#1", "s1", time.Unix(0, 0)); err != nil {
		t.Fatal(err)
	}
	if got := p.ChecksWaiting(""); len(got) != 1 || !strings.Contains(got[0], "not been read") {
		t.Fatalf("a claimed PR CI never read: %v; want it waiting", got)
	}
	green := func(sha string) map[string]PR {
		return map[string]PR{"o/r#1": {Title: "T", Checks: "SUCCESS", HeadSHA: sha, Head: "feat"}}
	}
	rounds := map[string]CIRound{}
	_, rounds = p.CI(rounds, green("aaa1111"))
	if got := p.ChecksWaiting(""); len(got) != 0 {
		t.Fatalf("settled green at its head: %v; want nothing waiting", got)
	}
	p.notePushed("o/r#1", "bbb2222")
	_, rounds = p.CI(rounds, green("aaa1111"))
	if got := p.ChecksWaiting("feat"); len(got) != 1 || !strings.Contains(got[0], "not settled at bbb2222") {
		t.Fatalf("just pushed, snapshot still on the old green head: %v; want it waiting on the pushed head", got)
	}
	p.CI(rounds, green("bbb2222"))
	if got := p.ChecksWaiting("feat"); len(got) != 0 {
		t.Errorf("settled at the pushed head: %v; want nothing waiting", got)
	}
	if got := p.ChecksWaiting("other"); len(got) != 1 || !strings.Contains(got[0], "no PR on branch other") {
		t.Errorf("a branch with no owned PR: %v; want it unmet", got)
	}
}

func TestCIAsksOnlyAboutRedPRsAndKeepsRoundsOnAFailedLookup(t *testing.T) {
	p := &Poller{now: func() time.Time { return time.Unix(0, 0) }}
	var asked []string
	p.gql = func(_ context.Context, q string) ([]byte, error) {
		asked = append(asked, q)
		return []byte(`{"data":{"repository":{"pullRequest":{"commits":{"nodes":[{"commit":{"oid":"abc1234","statusCheckRollup":{"state":"FAILURE",` +
			`"contexts":{"nodes":[{"__typename":"CheckRun","name":"unit","status":"COMPLETED","conclusion":"FAILURE","databaseId":7}]}}}}]}}}}}`), nil
	}
	owned := map[string]PR{"o/r#1": {Title: "Red", Checks: "FAILURE"}, "o/r#2": {Title: "Green", Checks: "SUCCESS"}}
	notice, rounds := p.CI(nil, owned)
	if len(asked) != 1 || !strings.Contains(asked[0], "pullRequest(number: 1)") {
		t.Errorf("queries = %v; want one, for the red PR", asked)
	}
	if !strings.Contains(notice, `o/r#1 "Red": checks settled red at abc1234 with 1 failing: unit`) {
		t.Errorf("notice = %q", notice)
	}

	p.gql = func(context.Context, string) ([]byte, error) { return nil, errors.New("offline") }
	if notice, kept := p.CI(rounds, owned); notice != "" || kept["o/r#1"].woke != rounds["o/r#1"].woke {
		t.Errorf("a failed lookup gave %q and rounds %v; want silence and the round kept", notice, kept)
	}
}
