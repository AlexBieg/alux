package prs

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/alexbieg/alux/internal/claims"
)

// Source is the claims Source for PRs, reading the snapshot this Poller last synced; it never syncs itself.
func (p *Poller) Source() claims.Source { return prSource{p} }

type prSource struct{ p *Poller }

// prCursor is everything one session remembers about an owned PR between polls; empty means not yet seen.
type prCursor struct {
	Seen  *seenPR   `json:"seen,omitempty"`
	Round *ciCursor `json:"round,omitempty"`
}

type seenPR struct {
	Number     int      `json:"number"`
	Title      string   `json:"title,omitempty"`
	Head       string   `json:"head,omitempty"`
	HeadSHA    string   `json:"head_sha,omitempty"`
	Base       string   `json:"base,omitempty"`
	Unresolved int      `json:"unresolved,omitempty"`
	Reviews    []Review `json:"reviews,omitempty"`
}

// ciCursor mirrors CIRound, whose unexported fields JSON would drop.
type ciCursor struct {
	Shape  string    `json:"shape,omitempty"`
	Since  time.Time `json:"since,omitzero"`
	Woke   string    `json:"woke,omitempty"`
	Failed []string  `json:"failed,omitempty"`
	At     string    `json:"at,omitempty"`
}

func (s prSource) Kind() string { return prKind }

func (s prSource) Resolve(_ context.Context, ref string) (claims.Key, error) {
	id, err := s.p.ref(ref)
	return prKey(id), err
}

// Baseline is empty: a PR not yet seen is diffed against its reviews from before Since.
func (s prSource) Baseline(context.Context, claims.Key) (json.RawMessage, error) { return nil, nil }

func (s prSource) Poll(_ context.Context, held []claims.Claim) ([]claims.Event, error) {
	if len(held) == 0 {
		return nil, nil
	}
	owned := map[string]time.Time{}
	seen := map[string]PR{}
	rounds := map[string]CIRound{}
	for _, c := range held {
		owned[c.Key.ID] = c.Since
		var cur prCursor
		if len(c.Cursor) == 0 || json.Unmarshal(c.Cursor, &cur) != nil {
			continue
		}
		if cur.Seen != nil {
			seen[c.Key.ID] = cur.Seen.pr()
		}
		if cur.Round != nil {
			rounds[c.Key.ID] = cur.Round.round()
		}
	}
	activity, snap := Activity(seen, s.p.Snapshot(), owned)
	red, next := s.p.CI(rounds, snap)
	ended, done, _ := s.p.Ended(Gone(seen, snap, owned))
	var events []claims.Event
	for _, c := range held {
		pr, ok := snap[c.Key.ID]
		if !ok {
			continue
		}
		cur := prCursor{Seen: &seenPR{Number: pr.Number, Title: pr.Title, Head: pr.Head, HeadSHA: pr.HeadSHA, Base: pr.Base,
			Unresolved: pr.Unresolved, Reviews: pr.Reviews}}
		if r, ok := next[c.Key.ID]; ok {
			cur.Round = &ciCursor{Shape: r.shape, Since: r.since, Woke: r.woke, Failed: r.failed, At: r.at}
		}
		data, err := json.Marshal(cur)
		if err != nil {
			return nil, err
		}
		events = append(events, claims.Event{Key: c.Key, Cursor: data})
	}
	for _, notice := range []string{activity, red} {
		if notice != "" {
			events = append(events, claims.Event{Key: held[0].Key, Notice: notice})
		}
	}
	slices.Sort(done)
	for i, id := range done {
		e := claims.Event{Key: prKey(id), Done: true}
		if i == 0 {
			e.Notice = ended
		}
		events = append(events, e)
	}
	return events, nil
}

func (s *seenPR) pr() PR {
	return PR{Number: s.Number, Title: s.Title, Head: s.Head, HeadSHA: s.HeadSHA, Base: s.Base, Unresolved: s.Unresolved, Reviews: s.Reviews}
}

func (c *ciCursor) round() CIRound {
	return CIRound{shape: c.Shape, since: c.Since, woke: c.Woke, failed: c.Failed, at: c.At}
}
