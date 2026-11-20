package prs

import (
	"fmt"
	"strings"
	"time"
)

// Activity compares the owned PRs in states with seen, the last snapshot of them, and returns a
// notice of new review activity ("" for none) and the snapshot to pass next time.
// A PR missing from seen is diffed against its reviews from before the claim, so a review bot that
// finishes before the first poll sees a new PR still wakes, and pre-claim reviews never do.
func Activity(seen map[string]PR, states []RepoState, owned map[string]time.Time) (notice string, next map[string]PR) {
	next = map[string]PR{}
	var lines []string
	for _, s := range states {
		visit := func(pr PR) {
			key := claimKey(s.Repo, pr.Number)
			claimed, ok := owned[key]
			if !ok {
				return
			}
			if _, dup := next[key]; dup {
				return
			}
			next[key] = pr
			prev, ok := seen[key]
			if !ok {
				prev = PR{Unresolved: pr.Unresolved, Base: pr.Base}
				for _, r := range pr.Reviews {
					if !r.SubmittedAt.After(claimed) {
						prev.Reviews = append(prev.Reviews, r)
					}
				}
			}
			if line := changed(prev, pr, s.Viewer); line != "" {
				lines = append(lines, fmt.Sprintf("%s %q: %s", key, pr.Title, line))
			}
		}
		for _, it := range s.Queue.Mine {
			visit(it.PR)
		}
		for _, it := range s.Queue.Review {
			visit(it.PR)
		}
		for _, pr := range s.Stack {
			visit(pr)
		}
	}
	if len(lines) == 0 {
		return "", next
	}
	return "Activity on PRs this session owns:\n- " + strings.Join(lines, "\n- ") +
		"\nRead new reviews and threads with pr_detail threads:true; for a moved base, rebase the change onto it and push with pr_push. " +
		"Act within your normal approvals.", next
}

// changed describes the reviews on pr that prev lacks and are not the viewer's, any rise in unresolved threads, and a moved base.
func changed(prev, pr PR, viewer string) string {
	id := func(r Review) string {
		return r.Author + " " + r.State + " " + r.SubmittedAt.UTC().Format(time.RFC3339Nano)
	}
	had := map[string]bool{}
	for _, r := range prev.Reviews {
		had[id(r)] = true
	}
	var fresh []string
	for _, r := range pr.Reviews {
		if had[id(r)] || r.State == "PENDING" || r.State == "DISMISSED" || strings.EqualFold(r.Author, viewer) {
			continue
		}
		fresh = append(fresh, r.Author+" "+r.State)
	}
	var parts []string
	switch len(fresh) {
	case 0:
	case 1:
		parts = append(parts, "1 new review: "+fresh[0])
	default:
		parts = append(parts, fmt.Sprintf("%d new reviews: %s", len(fresh), strings.Join(fresh, ", ")))
	}
	if pr.Unresolved > prev.Unresolved {
		parts = append(parts, fmt.Sprintf("unresolved threads %d -> %d", prev.Unresolved, pr.Unresolved))
	}
	if prev.Base != pr.Base {
		parts = append(parts, fmt.Sprintf("base %s -> %s, so it may need a rebase", prev.Base, pr.Base))
	}
	return strings.Join(parts, "; ")
}
