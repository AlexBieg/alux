package claims

import (
	"context"
	"maps"
	"slices"
)

// Watcher polls one session's claims and tells it what their Sources report.
type Watcher struct {
	Ledger  Ledger
	Sources []Source
	Holder  string
	// Note hears each notice; Wake follows once when any came from a Source.
	Note func(string)
	Wake func()
	// Changed hears that Tick released a claim; nil ignores it.
	Changed func()
	// Handed is the line telling the holder that by handed it keys; nil says nothing.
	Handed func(by string, keys []Key) string
}

// Tick tells the holder of claims handed to it, polls each Source once and applies its events; calls must not overlap.
func (w *Watcher) Tick(ctx context.Context) {
	held, err := w.Ledger.Held(w.Holder)
	if err != nil {
		return
	}
	handed := map[string][]Key{}
	byKind := map[string][]Claim{}
	for _, c := range held {
		if c.From != "" {
			handed[c.From] = append(handed[c.From], c.Key)
		}
		byKind[c.Key.Kind] = append(byKind[c.Key.Kind], c)
	}
	for _, by := range slices.Sorted(maps.Keys(handed)) {
		for _, k := range handed[by] {
			_ = w.Ledger.Advance(k, w.Holder, nil)
		}
		if w.Handed != nil {
			if line := w.Handed(by, handed[by]); line != "" {
				w.Note(line)
			}
		}
	}
	var notices []string
	released := false
	for _, src := range w.Sources {
		claims := byKind[src.Kind()]
		if len(claims) == 0 {
			continue
		}
		events, err := src.Poll(ctx, claims)
		if err != nil {
			continue
		}
		for _, e := range events {
			if e.Cursor != nil {
				_ = w.Ledger.Advance(e.Key, w.Holder, e.Cursor)
			}
			if e.Done && w.Ledger.Release(e.Key, w.Holder) == nil {
				released = true
			}
			if e.Notice != "" {
				notices = append(notices, e.Notice)
			}
		}
	}
	for _, n := range notices {
		w.Note(n)
	}
	if len(notices) > 0 {
		w.Wake()
	}
	if released && w.Changed != nil {
		w.Changed()
	}
}
