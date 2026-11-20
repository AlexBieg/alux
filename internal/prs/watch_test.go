package prs

import (
	"strings"
	"testing"
	"time"
)

func TestActivityWakesOnOthersNewReviewsRisingThreadsAndAMovedBase(t *testing.T) {
	at := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	bot := Review{Author: "cursor[bot]", Bot: true, State: "COMMENTED", SubmittedAt: at}
	human := Review{Author: "jdoe", State: "CHANGES_REQUESTED", SubmittedAt: at.Add(time.Minute)}
	mine := Review{Author: "me", State: "COMMENTED", SubmittedAt: at.Add(2 * time.Minute)}
	pr := func(unresolved int, reviews ...Review) PR {
		return PR{Repo: "acme/app", Number: 123, Title: "Add step", Unresolved: unresolved, Reviews: reviews}
	}
	onBase := func(p PR, base string) PR { p.Base = base; return p }
	owned := map[string]time.Time{"acme/app#123": at.Add(30 * time.Second)}
	cases := []struct {
		name   string
		before *PR
		after  PR
		want   string
	}{
		{"a new review from someone else wakes", new(pr(0)), pr(0, bot), "1 new review: cursor[bot] COMMENTED"},
		{"the user's own review does not", new(pr(0)), pr(0, mine), ""},
		{"unresolved threads going up wakes", new(pr(1)), pr(3), "unresolved threads 1 -> 3"},
		{"unresolved threads going down does not", new(pr(3)), pr(1), ""},
		{"on first sighting a review from before the claim does not wake", nil, pr(4, bot), ""},
		{"on first sighting a review from after the claim wakes", nil, pr(4, bot, human), "1 new review: jdoe CHANGES_REQUESTED"},
		{"a moved base wakes", new(onBase(pr(0), "api")), onBase(pr(0), "main"), "base api -> main, so it may need a rebase"},
		{"on first sighting the base does not wake", nil, onBase(pr(0), "api"), ""},
		{"two new reviews make one line", new(pr(1)), pr(3, bot, human),
			"2 new reviews: cursor[bot] COMMENTED, jdoe CHANGES_REQUESTED; unresolved threads 1 -> 3"},
	}
	for _, c := range cases {
		seen := map[string]PR{}
		if c.before != nil {
			seen["acme/app#123"] = *c.before
		}
		states := []RepoState{{Repo: "acme/app", Viewer: "me", Queue: Queue{Mine: []Item{{PR: c.after}}}, Stack: []PR{c.after}}}
		notice, next := Activity(seen, states, owned)
		if _, ok := next["acme/app#123"]; !ok {
			t.Errorf("%s: the next snapshot lost the PR", c.name)
		}
		switch {
		case c.want == "" && notice != "":
			t.Errorf("%s: woke with %q", c.name, notice)
		case c.want != "" && (!strings.Contains(notice, `acme/app#123 "Add step": `+c.want+"\n") || strings.Count(notice, "acme/app#123") != 1):
			t.Errorf("%s: want one line %q, got %q", c.name, c.want, notice)
		}
	}
}
