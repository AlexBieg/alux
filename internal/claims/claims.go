// Package claims records which session holds each watched thing and wakes the holder when its Source reports news.
package claims

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

type Key struct{ Kind, ID string }

type Claim struct {
	Key    Key
	Holder string // session id
	Since  time.Time
	Cursor json.RawMessage // opaque to the ledger; only its Source reads it
	From   string          // set by Transfer until the new holder is told
}

var ErrNotHolder = errors.New("claims: not held by this session")

type Ledger interface {
	Get(k Key) (Claim, bool, error)
	Held(holder string) ([]Claim, error)
	All() ([]Claim, error)
	// Claim gives k to holder unconditionally; a holder that already has k keeps its cursor and Since.
	Claim(k Key, holder string, cursor json.RawMessage) (prev *Claim, err error)
	// Release returns ErrNotHolder unless holder holds k.
	Release(k Key, holder string) error
	// Advance stores cursor (nil keeps the old one) and clears From; a no-op if holder lost k meanwhile.
	Advance(k Key, holder string, cursor json.RawMessage) error
	// Transfer moves every claim of from to to, keeping cursors and marking them From by.
	Transfer(from, to, by string) ([]Claim, error)
	// Sweep drops the claims of every holder live rejects.
	Sweep(live func(holder string) bool) ([]Claim, error)
}

type Source interface {
	Kind() string
	Resolve(ctx context.Context, ref string) (Key, error)
	Baseline(ctx context.Context, k Key) (json.RawMessage, error)
	Poll(ctx context.Context, claims []Claim) ([]Event, error) // all of one holder's claims of this kind, batched
}

// Event is one Poll result; a notice that covers several keys rides whole on a single event.
type Event struct {
	Key    Key
	Notice string          // "" = nothing to tell
	Cursor json.RawMessage // nil keeps the old cursor
	Done   bool            // thing ended: Watcher releases the claim
}
