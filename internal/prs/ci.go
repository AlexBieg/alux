package prs

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ciQuiet is how long checks may sit unchanged with some still pending before they count as settled.
const ciQuiet = 10 * time.Minute

// CIRound is what CI remembers about one owned PR's checks between polls.
type CIRound struct {
	shape  string // head, failing and pending names, as last seen
	since  time.Time
	woke   string // the round last reported
	failed []string
}

// CI reads the checks of each PR in owned whose checks are not green, and returns a notice of those
// whose checks settled red in a round not yet reported ("" for none) and the rounds to pass next time.
// A round is the head commit and the runs failing on it, so a push or a re-run starts a new one.
func (p *Poller) CI(rounds map[string]CIRound, owned map[string]PR) (notice string, next map[string]CIRound) {
	next = map[string]CIRound{}
	ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
	defer cancel()
	var lines []string
	for _, key := range slices.Sorted(maps.Keys(owned)) {
		pr := owned[key]
		if pr.Checks == "" || pr.Checks == "SUCCESS" {
			continue
		}
		prev, had := rounds[key]
		head, checks, err := p.keyChecks(ctx, key)
		if err != nil {
			if had {
				next[key] = prev
			}
			continue
		}
		r, line := advance(prev, head, checks, p.now())
		next[key] = r
		if line != "" {
			lines = append(lines, fmt.Sprintf("%s %q: %s", key, pr.Title, line))
		}
	}
	if len(lines) == 0 {
		return "", next
	}
	return "Checks have settled red on PRs this session owns:\n- " + strings.Join(lines, "\n- ") +
		"\nRead every failure before changing anything (gh pr checks <number> --repo <owner/name>, then gh run view <run-id> --log-failed). " +
		"Fix the real failures together and push once; re-run the ones that look flaky with gh run rerun <run-id> --failed instead. " +
		"Do not push while checks are still running. If a check failed last round too, stop and tell the user rather than pushing again.", next
}

func (p *Poller) keyChecks(ctx context.Context, key string) (string, []checkContext, error) {
	repo, num, _ := strings.Cut(key, "#")
	owner, name, ok := strings.Cut(repo, "/")
	n, err := strconv.Atoi(num)
	if !ok || err != nil {
		return "", nil, fmt.Errorf("prs: %q is not owner/name#number", key)
	}
	return prChecks(ctx, p.gql, owner, name, n, ciCheckFields(n))
}

// advance folds one reading of a PR's checks into prev, returning the notice line when this reading
// settles a red round not yet reported. Checks are settled when none is pending, when none of the
// required ones is, or when nothing has changed for ciQuiet, so a check that never finishes cannot hold a wake back.
func advance(prev CIRound, head string, checks []checkContext, now time.Time) (CIRound, string) {
	var failing, pending, runs []string
	required, requiredPending := false, false
	for _, c := range checks {
		required = required || c.IsRequired
		switch c.outcome() {
		case "FAILURE":
			failing = append(failing, c.label())
			runs = append(runs, c.run())
		case "PENDING":
			pending = append(pending, c.label())
			requiredPending = requiredPending || c.IsRequired
		}
	}
	slices.Sort(failing)
	slices.Sort(pending)
	slices.Sort(runs)
	next := prev
	if shape := head + "|" + strings.Join(failing, ",") + "|" + strings.Join(pending, ","); shape != prev.shape {
		next.shape, next.since = shape, now
	}
	round := head + "|" + strings.Join(runs, ",")
	settled := len(pending) == 0 || (required && !requiredPending) || now.Sub(next.since) >= ciQuiet
	if len(failing) == 0 || !settled || round == prev.woke {
		return next, ""
	}
	next.woke, next.failed = round, failing
	named := make([]string, len(failing))
	for i, f := range failing {
		named[i] = f
		if slices.Contains(prev.failed, f) {
			named[i] += " (failed last round too)"
		}
	}
	line := fmt.Sprintf("checks settled at %s with %d failing: %s", short(head), len(failing), strings.Join(named, ", "))
	if len(pending) > 0 {
		line += "; still pending: " + strings.Join(pending, ", ")
	}
	return next, line
}
