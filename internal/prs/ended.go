package prs

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Gone is the PRs in prev, the last snapshot of owned PRs, that next lacks and this session still owns.
func Gone(prev, next map[string]PR, owned map[string]time.Time) map[string]PR {
	out := map[string]PR{}
	for key, pr := range prev {
		if _, ok := next[key]; ok {
			continue
		}
		if _, ok := owned[key]; ok {
			out[key] = pr
		}
	}
	return out
}

// Ended looks up the PRs in gone and releases this session's claim on each that merged or closed,
// returning a notice of them ("" for none) and the rest to look up again next time.
// A PR missing from the snapshot may only be a partial fetch, so a failed lookup or an OPEN one keeps it.
func (p *Poller) Ended(gone map[string]PR) (notice string, keep map[string]PR) {
	keep = map[string]PR{}
	if len(gone) == 0 {
		return "", keep
	}
	keys := slices.Sorted(maps.Keys(gone))
	ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
	defer cancel()
	states, err := prStates(ctx, p.gql, keys)
	var lines []string
	for _, key := range keys {
		state := states[key]
		if err != nil || (state != "MERGED" && state != "CLOSED") {
			keep[key] = gone[key]
			continue
		}
		if p.cache != nil {
			if holder, err := p.cache.release(key, p.Session); err != nil || holder != p.Session {
				continue
			}
		}
		lines = append(lines, fmt.Sprintf("%s %q %s", key, gone[key].Title, strings.ToLower(state)))
	}
	if len(lines) == 0 {
		return "", keep
	}
	p.noteClaims()
	return "PRs this session owned have ended, and their claims are released:\n- " + strings.Join(lines, "\n- ") +
		"\nTell the user, and carry on with anything left that depended on them.", keep
}

// prStates is the state (OPEN, MERGED or CLOSED) of each PR named by a claims key; a PR GitHub does not return is left out.
func prStates(ctx context.Context, gql GraphQL, keys []string) (map[string]string, error) {
	var b strings.Builder
	b.WriteString("query {\n")
	for i, key := range keys {
		repo, num, _ := strings.Cut(key, "#")
		owner, name, ok := strings.Cut(repo, "/")
		n, err := strconv.Atoi(num)
		if !ok || err != nil {
			return nil, fmt.Errorf("prs: %q is not owner/name#number", key)
		}
		fmt.Fprintf(&b, "  p%d: repository(owner: %q, name: %q) { pullRequest(number: %d) { state } }\n", i, owner, name, n)
	}
	b.WriteString("}\n")
	body, err := gql(ctx, b.String())
	if err != nil {
		return nil, err
	}
	data, err := dataOf(body)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for i, key := range keys {
		var repo *struct {
			PullRequest *struct {
				State string `json:"state"`
			} `json:"pullRequest"`
		}
		if json.Unmarshal(data["p"+strconv.Itoa(i)], &repo) == nil && repo != nil && repo.PullRequest != nil {
			out[key] = repo.PullRequest.State
		}
	}
	return out, nil
}
