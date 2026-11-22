package prs

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/alexbieg/alux/internal/agent"
	"github.com/alexbieg/alux/internal/claims"
	"github.com/anthropics/anthropic-sdk-go"
)

// prKind is the claims kind of a PR, whose ID is "owner/name#number".
const prKind = "pr"

func (c *Cache) claimsPath() string { return filepath.Join(c.dir, "claims.json") }

// Ledger is the claims shared by every session on the machine, nil without the shared cache.
func (p *Poller) Ledger() claims.Ledger {
	if p.cache == nil {
		return nil
	}
	return p.ledger()
}

func (p *Poller) ledger() *claims.File {
	return claims.NewFile(p.cache.claimsPath(), prKind, p.now)
}

func prKey(id string) claims.Key { return claims.Key{Kind: prKind, ID: id} }

func claimKey(slug string, number int) string { return slug + "#" + strconv.Itoa(number) }

var pullURL = regexp.MustCompile(`^https://github\.com/([^/]+/[^/]+)/pull/(\d+)`)

// ref reads "owner/name#N", "#N", "N" or a PR URL into a claims ID with the configured repo's casing.
func (p *Poller) ref(arg string) (string, error) {
	arg = strings.TrimSpace(arg)
	repo, num := "", strings.TrimPrefix(arg, "#")
	if m := pullURL.FindStringSubmatch(arg); m != nil {
		repo, num = m[1], m[2]
	} else if r, n, ok := strings.Cut(arg, "#"); ok {
		repo, num = r, n
	}
	n, err := strconv.Atoi(num)
	if err != nil {
		return "", fmt.Errorf("%q is not a PR; give owner/name#123, #123 or a PR URL", arg)
	}
	owner, name, err := p.resolve(repo, n)
	if err != nil {
		return "", err
	}
	return claimKey(owner+"/"+name, n), nil
}

const claimWakes = "new reviews, a moved base and its checks settling red or green wake this session, so do not poll its checks"

var errNoClaims = errors.New("PR claims need the shared PR cache, which this session does not have")

const claimTool = "pr_claim"

const releaseTool = "pr_release"

func claimParam() anthropic.ToolUnionParam {
	return claimToolParam(claimTool, "Claim a pull request for this session when the user asks, as /claim does: new reviews, "+
		"more unresolved threads, a moved base or its checks settling red or green then wake this session, so never poll its checks. "+
		"Local only: nothing is posted to GitHub. "+
		"An unclaimed PR is claimed unasked; one another session owns stops for the user's approval, since it takes the PR from that session.")
}

func releaseParam() anthropic.ToolUnionParam {
	return claimToolParam(releaseTool, "Release a pull request this session owns, as /release does, when the user asks or the "+
		"session is done with it: reviews, base moves and settled checks on it stop waking this session. Local only: nothing is posted to GitHub. "+
		"A PR another session owns is refused.")
}

func claimToolParam(name, description string) anthropic.ToolUnionParam {
	return anthropic.ToolUnionParam{OfTool: &anthropic.ToolParam{
		Name:        name,
		Description: anthropic.String(description),
		InputSchema: anthropic.ToolInputSchemaParam{
			Properties: map[string]any{
				"number": map[string]any{"type": "integer", "description": "The PR number."},
				"repo":   map[string]any{"type": "string", "description": "owner/name. Optional when only one repo is configured."},
			},
			Required:    []string{"number"},
			ExtraFields: map[string]any{"additionalProperties": false},
		},
	}}
}

func (p *Poller) runClaim(ctx context.Context, call agent.Call, cb agent.Callbacks) anthropic.ContentBlockParamUnion {
	var in prTarget
	if err := decodeStrict(call.Input, &in); err != nil {
		return anthropic.NewToolResultBlock(call.ID, err.Error(), true)
	}
	label := fmt.Sprintf("PR #%d claim", in.Number)
	arg := in.Repo + "#" + strconv.Itoa(in.Number)
	if holder, err := p.holder(arg); err == nil && holder != "" && holder != p.Session {
		reason := "it takes the PR from session " + holder + ", whose wakes on it stop"
		if res, ok := ask(ctx, cb, call, asks, label, "claim "+arg+" from session "+holder, reason); !ok {
			return res
		}
	}
	started(call, cb, label)
	out, err := p.ClaimCommand(arg)
	return finished(call, cb, label, out, err)
}

func (p *Poller) runRelease(_ context.Context, call agent.Call, cb agent.Callbacks) anthropic.ContentBlockParamUnion {
	var in prTarget
	if err := decodeStrict(call.Input, &in); err != nil {
		return anthropic.NewToolResultBlock(call.ID, err.Error(), true)
	}
	label := fmt.Sprintf("PR #%d release", in.Number)
	started(call, cb, label)
	out, err := p.ReleaseCommand(in.Repo + "#" + strconv.Itoa(in.Number))
	return finished(call, cb, label, out, err)
}

// holder is the session that holds the PR arg names, "" when none does.
func (p *Poller) holder(arg string) (string, error) {
	if p.cache == nil {
		return "", errNoClaims
	}
	key, err := p.ref(arg)
	if err != nil {
		return "", err
	}
	c, _, err := p.ledger().Get(prKey(key))
	return c.Holder, err
}

// ClaimCommand is /claim: this session takes the PR, from whichever session held it.
func (p *Poller) ClaimCommand(arg string) (string, error) {
	if p.cache == nil {
		return "", errNoClaims
	}
	key, err := p.ref(arg)
	if err != nil {
		return "", err
	}
	prev, err := p.ledger().Claim(prKey(key), p.Session, nil)
	p.noteClaims()
	switch {
	case err != nil:
		return "", err
	case prev == nil:
	case prev.Holder == p.Session:
		return "this session already owns " + key, nil
	default:
		return fmt.Sprintf("claimed %s, moved from session %s; %s", key, prev.Holder, claimWakes), nil
	}
	return "claimed " + key + "; " + claimWakes, nil
}

// ReleaseCommand is /release: this session gives up a PR it owns.
func (p *Poller) ReleaseCommand(arg string) (string, error) {
	if p.cache == nil {
		return "", errNoClaims
	}
	key, err := p.ref(arg)
	if err != nil {
		return "", err
	}
	l := p.ledger()
	c, held, err := l.Get(prKey(key))
	switch {
	case err != nil:
		return "", err
	case !held:
		return "no session owns " + key, nil
	case c.Holder != p.Session:
		return "", fmt.Errorf("%s is owned by session %s; /claim it first", key, c.Holder)
	}
	err = l.Release(prKey(key), p.Session)
	p.noteClaims()
	if err != nil {
		return "", err
	}
	return "released " + key, nil
}

// ReleaseAll gives up every PR this session owns, returning their keys sorted.
func (p *Poller) ReleaseAll() ([]string, error) {
	if p.cache == nil {
		return nil, nil
	}
	l := p.ledger()
	held, err := l.Held(p.Session)
	if err != nil {
		return nil, err
	}
	var released []string
	for _, c := range held {
		if err := l.Release(c.Key, p.Session); err != nil && !errors.Is(err, claims.ErrNotHolder) {
			p.noteClaims()
			return released, err
		}
		released = append(released, c.Key.ID)
	}
	p.noteClaims()
	slices.Sort(released)
	return released, nil
}

// HandOff moves every PR this session owns to session to, marked as from worker, returning their keys sorted.
func (p *Poller) HandOff(to, worker string) ([]string, error) {
	if p.cache == nil {
		return nil, nil
	}
	moved, err := p.ledger().Transfer(p.Session, to, worker)
	p.noteClaims()
	ids := make([]string, 0, len(moved))
	for _, c := range moved {
		ids = append(ids, c.Key.ID)
	}
	slices.Sort(ids)
	return ids, err
}

// Handed is the line telling a session that worker handed it the claims keys.
func Handed(worker string, keys []claims.Key) string {
	ids := make([]string, len(keys))
	for i, k := range keys {
		ids[i] = k.ID
	}
	slices.Sort(ids)
	return fmt.Sprintf("worker %s stopped and handed this session its PR claims: %s; /release any not worth watching",
		worker, strings.Join(ids, ", "))
}

// DropClaims removes the claims of sessions that are neither this one nor in live. Session ids are
// never reused, so an exited session's claim can never wake anyone again.
func (p *Poller) DropClaims(live map[string]bool) error {
	if p.cache == nil {
		return nil
	}
	_, err := p.ledger().Sweep(func(holder string) bool { return holder == p.Session || live[holder] })
	return err
}

// claimsMoved rereads the claims into held, reporting whether they changed.
func (p *Poller) claimsMoved() bool {
	if p.cache == nil {
		return false
	}
	all, err := p.ledger().All()
	if err != nil {
		return false
	}
	held := make(map[string]string, len(all))
	for _, c := range all {
		if c.Key.Kind == prKind {
			held[c.Key.ID] = c.Holder
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if maps.Equal(held, p.held) {
		return false
	}
	p.held = held
	return true
}

// claimsIn is RepoState.Claims and RepoState.Holders for slug, from held; p.mu must be held.
func (p *Poller) claimsIn(slug string) (map[int]bool, map[int]string) {
	var mine map[int]bool
	var holders map[int]string
	for key, session := range p.held {
		repo, num, _ := strings.Cut(key, "#")
		n, err := strconv.Atoi(num)
		if err != nil || !strings.EqualFold(repo, slug) {
			continue
		}
		if mine == nil {
			mine, holders = map[int]bool{}, map[int]string{}
		}
		mine[n], holders[n] = session == p.Session, session
	}
	return mine, holders
}

// NoteClaims sends a claim change this session made to OnUpdate at once.
func (p *Poller) NoteClaims() { p.noteClaims() }

// noteClaims sends this session's own claim change to OnUpdate at once. A Sync already running
// holds busy and rereads the claims itself, so it is left to that.
func (p *Poller) noteClaims() {
	if !p.busy.TryLock() {
		return
	}
	defer p.busy.Unlock()
	if p.claimsMoved() && p.OnUpdate != nil {
		p.OnUpdate()
	}
}

// Owned maps the claims key of every PR this session owns to when it was claimed.
func (p *Poller) Owned() (map[string]time.Time, error) {
	if p.cache == nil {
		return nil, nil
	}
	held, err := p.ledger().Held(p.Session)
	if err != nil {
		return nil, err
	}
	out := map[string]time.Time{}
	for _, c := range held {
		if c.Key.Kind == prKind {
			out[c.Key.ID] = c.Since
		}
	}
	return out, nil
}
