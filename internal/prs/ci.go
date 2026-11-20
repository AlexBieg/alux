package prs

import (
	"cmp"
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
	at     string // head this reading settled at, "" while it has not
}

// ciState is what ChecksWaiting reads, by claims key; guarded by Poller.mu.
type ciState struct {
	owned   map[string]PR     // as CI last read them
	settled map[string]string // head the checks last settled at
	pushed  map[string]string // head pr_push last pushed
}

func (p *Poller) notePushed(key, head string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ci.pushed == nil {
		p.ci.pushed = map[string]string{}
	}
	p.ci.pushed[key] = head
}

func (p *Poller) noteCI(owned map[string]PR, settled map[string]string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ci.owned = maps.Clone(owned)
	if p.ci.settled == nil {
		p.ci.settled = map[string]string{}
	}
	maps.Copy(p.ci.settled, settled)
}

// ChecksWaiting names each PR this session owns, on branch when it is not "", whose checks have not
// settled at its latest head, pr_push's when it pushed one; with no such PR at all it says so.
func (p *Poller) ChecksWaiting(branch string) []string {
	keys, err := p.Owned()
	if err != nil {
		return []string{"PR claims could not be read: " + err.Error()}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var waiting []string
	matched := 0
	for _, key := range slices.Sorted(maps.Keys(keys)) {
		pr, read := p.ci.owned[key]
		if branch != "" && (!read || pr.Head != branch) {
			continue
		}
		matched++
		head := cmp.Or(p.ci.pushed[key], pr.HeadSHA)
		switch settled := p.ci.settled[key]; {
		case !read:
			waiting = append(waiting, key+": its checks have not been read since it was claimed")
		case head == "" || settled != head:
			waiting = append(waiting, fmt.Sprintf("%s: checks not settled at %s", key, short(head)))
		}
	}
	if matched == 0 {
		if branch != "" {
			return []string{"this session owns no PR on branch " + branch}
		}
		return []string{"this session owns no PR"}
	}
	return waiting
}

// CI reads the checks of each PR in owned whose checks are not green, and returns a notice of those
// whose checks settled, red or green, in a round not yet reported ("" for none) and the rounds to pass next time.
// A round is the head commit and the runs failing on it, so a push or a re-run starts a new one.
// A PR first seen green is not reported: green wakes only follow a round this session watched or a new head.
func (p *Poller) CI(rounds map[string]CIRound, owned map[string]PR) (notice string, next map[string]CIRound) {
	next = map[string]CIRound{}
	ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
	defer cancel()
	var lines []string
	red := false
	settled := map[string]string{}
	defer func() { p.noteCI(owned, settled) }()
	for _, key := range slices.Sorted(maps.Keys(owned)) {
		pr := owned[key]
		if pr.Checks == "" {
			continue
		}
		prev, had := rounds[key]
		if pr.Checks == "SUCCESS" {
			green := greenRound(pr.HeadSHA)
			if had && prev.woke != green {
				lines = append(lines, fmt.Sprintf("%s %q: checks settled green at %s", key, pr.Title, short(pr.HeadSHA)))
			}
			next[key] = CIRound{woke: green}
			settled[key] = pr.HeadSHA
			continue
		}
		head, checks, err := p.keyChecks(ctx, key)
		if err != nil {
			if had {
				next[key] = prev
			}
			continue
		}
		r, line := advance(prev, head, checks, p.now())
		next[key] = r
		if r.at != "" {
			settled[key] = r.at
		}
		if line != "" {
			lines = append(lines, fmt.Sprintf("%s %q: %s", key, pr.Title, line))
			red = red || len(r.failed) > 0
		}
	}
	if len(lines) == 0 {
		return "", next
	}
	notice = "Checks have settled on PRs this session owns:\n- " + strings.Join(lines, "\n- ")
	if red {
		notice += "\nRead every failure before changing anything (gh pr checks <number> --repo <owner/name>, then gh run view <run-id> --log-failed). " +
			"Fix the real failures together and push once; re-run the ones that look flaky with gh run rerun <run-id> --failed instead. " +
			"Do not push while checks are still running. If a check failed last round too, stop and tell the user rather than pushing again."
	}
	return notice, next
}

func greenRound(head string) string { return head + "|" }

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
// settles a round not yet reported. Checks are settled when none is pending, when none of the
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
	next.at = ""
	if settled {
		next.at = head
	}
	if !settled || round == prev.woke {
		return next, ""
	}
	next.woke, next.failed = round, failing
	line := "checks settled green at " + short(head)
	if len(failing) > 0 {
		named := make([]string, len(failing))
		for i, f := range failing {
			named[i] = f
			if slices.Contains(prev.failed, f) {
				named[i] += " (failed last round too)"
			}
		}
		line = fmt.Sprintf("checks settled red at %s with %d failing: %s", short(head), len(failing), strings.Join(named, ", "))
	}
	if len(pending) > 0 {
		line += "; still pending: " + strings.Join(pending, ", ")
	}
	return next, line
}
