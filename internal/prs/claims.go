package prs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/alexbieg/alux/internal/agent"
	"github.com/anthropics/anthropic-sdk-go"
)

// claim is the session that owns a PR, keyed in claims.json by "owner/name#number".
type claim struct {
	Session   string    `json:"session"`
	ClaimedAt time.Time `json:"claimed_at"`
	// From is the worker that handed this claim over, until the new holder has been told.
	From string `json:"from,omitempty"`
}

func (c *Cache) claimsPath() string { return filepath.Join(c.dir, "claims.json") }

func (c *Cache) readClaims() (map[string]claim, error) {
	data, err := os.ReadFile(c.claimsPath())
	if errors.Is(err, os.ErrNotExist) {
		return map[string]claim{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]claim{}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("prs: %s: %w", c.claimsPath(), err)
	}
	return out, nil
}

// editClaims runs edit on the claims under a lock, writing them back when edit reports a change.
func (c *Cache) editClaims(edit func(map[string]claim) bool) error {
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(c.claimsPath()+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	claims, err := c.readClaims()
	if err != nil {
		return err
	}
	if !edit(claims) {
		return nil
	}
	data, err := json.MarshalIndent(claims, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(c.dir, ".claims-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), c.claimsPath())
}

// claim gives key to session and returns the session that held it before, "" when none did.
func (c *Cache) claim(key, session string, now time.Time) (prev string, err error) {
	err = c.editClaims(func(m map[string]claim) bool {
		prev = m[key].Session
		m[key] = claim{Session: session, ClaimedAt: now}
		return true
	})
	return prev, err
}

// release drops key if session holds it, returning who holds it otherwise.
func (c *Cache) release(key, session string) (holder string, err error) {
	err = c.editClaims(func(m map[string]claim) bool {
		holder = m[key].Session
		if holder != session {
			return false
		}
		delete(m, key)
		return true
	})
	return holder, err
}

func claimKey(slug string, number int) string { return slug + "#" + strconv.Itoa(number) }

var pullURL = regexp.MustCompile(`^https://github\.com/([^/]+/[^/]+)/pull/(\d+)`)

// ref reads "owner/name#N", "#N", "N" or a PR URL into a claims key with the configured repo's casing.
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
	claims, err := p.cache.readClaims()
	return claims[key].Session, err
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
	prev, err := p.cache.claim(key, p.Session, p.now())
	p.noteClaims()
	switch {
	case err != nil:
		return "", err
	case prev == p.Session:
		return "this session already owns " + key, nil
	case prev != "":
		return fmt.Sprintf("claimed %s, moved from session %s; %s", key, prev, claimWakes), nil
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
	holder, err := p.cache.release(key, p.Session)
	p.noteClaims()
	switch {
	case err != nil:
		return "", err
	case holder == "":
		return "no session owns " + key, nil
	case holder != p.Session:
		return "", fmt.Errorf("%s is owned by session %s; /claim it first", key, holder)
	}
	return "released " + key, nil
}

// ReleaseAll gives up every PR this session owns, returning their keys sorted.
func (p *Poller) ReleaseAll() ([]string, error) {
	if p.cache == nil {
		return nil, nil
	}
	var released []string
	err := p.cache.editClaims(func(claims map[string]claim) bool {
		for key, c := range claims {
			if c.Session == p.Session {
				released = append(released, key)
				delete(claims, key)
			}
		}
		return len(released) > 0
	})
	p.noteClaims()
	slices.Sort(released)
	return released, err
}

// HandOff moves every PR this session owns to session to, marked as from worker, returning their keys sorted.
func (p *Poller) HandOff(to, worker string) ([]string, error) {
	if p.cache == nil {
		return nil, nil
	}
	var moved []string
	err := p.cache.editClaims(func(claims map[string]claim) bool {
		for key, c := range claims {
			if c.Session == p.Session {
				moved = append(moved, key)
				claims[key] = claim{Session: to, ClaimedAt: p.now(), From: worker}
			}
		}
		return len(moved) > 0
	})
	p.noteClaims()
	slices.Sort(moved)
	return moved, err
}

// TakeHanded clears the From mark on the claims workers handed this session, returning a line per worker.
func (p *Poller) TakeHanded() ([]string, error) {
	if p.cache == nil {
		return nil, nil
	}
	claims, err := p.cache.readClaims()
	if err != nil || !slices.ContainsFunc(slices.Collect(maps.Values(claims)), func(c claim) bool { return c.Session == p.Session && c.From != "" }) {
		return nil, err
	}
	byWorker := map[string][]string{}
	err = p.cache.editClaims(func(claims map[string]claim) bool {
		for key, c := range claims {
			if c.Session == p.Session && c.From != "" {
				byWorker[c.From] = append(byWorker[c.From], key)
				c.From = ""
				claims[key] = c
			}
		}
		return len(byWorker) > 0
	})
	var lines []string
	for _, w := range slices.Sorted(maps.Keys(byWorker)) {
		keys := byWorker[w]
		slices.Sort(keys)
		lines = append(lines, fmt.Sprintf("worker %s stopped and handed this session its PR claims: %s; /release any not worth watching",
			w, strings.Join(keys, ", ")))
	}
	return lines, err
}

// DropClaims removes the claims of sessions that are neither this one nor in live. Session ids are
// never reused, so an exited session's claim can never wake anyone again.
func (p *Poller) DropClaims(live map[string]bool) error {
	if p.cache == nil {
		return nil
	}
	dead := func(c claim) bool { return c.Session != p.Session && !live[c.Session] }
	claims, err := p.cache.readClaims()
	if err != nil || !slices.ContainsFunc(slices.Collect(maps.Values(claims)), dead) {
		return err
	}
	return p.cache.editClaims(func(claims map[string]claim) bool {
		n := len(claims)
		maps.DeleteFunc(claims, func(_ string, c claim) bool { return dead(c) })
		return len(claims) != n
	})
}

// claimsMoved rereads the claims into held, reporting whether they changed.
func (p *Poller) claimsMoved() bool {
	if p.cache == nil {
		return false
	}
	claims, err := p.cache.readClaims()
	if err != nil {
		return false
	}
	held := make(map[string]string, len(claims))
	for key, c := range claims {
		held[key] = c.Session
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
	claims, err := p.cache.readClaims()
	if err != nil {
		return nil, err
	}
	out := map[string]time.Time{}
	for key, c := range claims {
		if c.Session == p.Session {
			out[key] = c.ClaimedAt
		}
	}
	return out, nil
}
