package claims

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// File is a Ledger in one JSON file shared by every process on the machine.
// Claims of the legacy kind are keyed by bare ID with no kind field, so a binary that knows only that kind still reads them.
type File struct {
	path   string
	legacy string
	now    func() time.Time
}

func NewFile(path, legacy string, now func() time.Time) *File {
	return &File{path: path, legacy: legacy, now: now}
}

type entry struct {
	Session   string          `json:"session"`
	ClaimedAt time.Time       `json:"claimed_at"`
	From      string          `json:"from,omitempty"`
	Kind      string          `json:"kind,omitempty"`
	Cursor    json.RawMessage `json:"cursor,omitempty"`
}

func (f *File) name(k Key) string {
	if k.Kind == f.legacy {
		return k.ID
	}
	return k.Kind + ":" + k.ID
}

func (f *File) decode(name string, e entry) Claim {
	k := Key{Kind: cmp.Or(e.Kind, f.legacy), ID: name}
	if e.Kind != "" && e.Kind != f.legacy {
		k.ID = strings.TrimPrefix(name, e.Kind+":")
	}
	return Claim{Key: k, Holder: e.Session, Since: e.ClaimedAt, Cursor: e.Cursor, From: e.From}
}

func (f *File) encode(c Claim) entry {
	e := entry{Session: c.Holder, ClaimedAt: c.Since, From: c.From, Cursor: c.Cursor}
	if c.Key.Kind != f.legacy {
		e.Kind = c.Key.Kind
	}
	return e
}

func (f *File) read() (map[string]entry, error) {
	data, err := os.ReadFile(f.path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]entry{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]entry{}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("claims: %s: %w", f.path, err)
	}
	return out, nil
}

// edit runs fn on the entries under a lock, writing them back when fn reports a change.
func (f *File) edit(fn func(map[string]entry) bool) error {
	dir := filepath.Dir(f.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(f.path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	entries, err := f.read()
	if err != nil {
		return err
	}
	if !fn(entries) {
		return nil
	}
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".claims-*")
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
	return os.Rename(tmp.Name(), f.path)
}

func (f *File) list(keep func(Claim) bool) ([]Claim, error) {
	entries, err := f.read()
	if err != nil {
		return nil, err
	}
	var out []Claim
	for name, e := range entries {
		if c := f.decode(name, e); keep(c) {
			out = append(out, c)
		}
	}
	sortClaims(out)
	return out, nil
}

func sortClaims(cs []Claim) {
	slices.SortFunc(cs, func(a, b Claim) int {
		return cmp.Or(cmp.Compare(a.Key.Kind, b.Key.Kind), cmp.Compare(a.Key.ID, b.Key.ID))
	})
}

func (f *File) Get(k Key) (Claim, bool, error) {
	entries, err := f.read()
	if err != nil {
		return Claim{}, false, err
	}
	e, ok := entries[f.name(k)]
	if !ok {
		return Claim{}, false, nil
	}
	return f.decode(f.name(k), e), true, nil
}

func (f *File) Held(holder string) ([]Claim, error) {
	return f.list(func(c Claim) bool { return c.Holder == holder })
}

func (f *File) All() ([]Claim, error) {
	return f.list(func(Claim) bool { return true })
}

func (f *File) Claim(k Key, holder string, cursor json.RawMessage) (prev *Claim, err error) {
	err = f.edit(func(m map[string]entry) bool {
		name := f.name(k)
		if e, ok := m[name]; ok {
			c := f.decode(name, e)
			prev = &c
			if c.Holder == holder {
				return false
			}
		}
		m[name] = f.encode(Claim{Key: k, Holder: holder, Since: f.now(), Cursor: cursor})
		return true
	})
	return prev, err
}

func (f *File) Release(k Key, holder string) error {
	var held bool
	err := f.edit(func(m map[string]entry) bool {
		name := f.name(k)
		e, ok := m[name]
		if held = ok && e.Session == holder; !held {
			return false
		}
		delete(m, name)
		return true
	})
	if err == nil && !held {
		return fmt.Errorf("%w: %s %s", ErrNotHolder, k.Kind, k.ID)
	}
	return err
}

func (f *File) Advance(k Key, holder string, cursor json.RawMessage) error {
	return f.edit(func(m map[string]entry) bool {
		name := f.name(k)
		e, ok := m[name]
		if !ok || e.Session != holder || (e.From == "" && (cursor == nil || sameJSON(cursor, e.Cursor))) {
			return false
		}
		if cursor != nil {
			e.Cursor = cursor
		}
		e.From = ""
		m[name] = e
		return true
	})
}

// sameJSON compares compacted, since the file is written indented and every cursor comes back reindented.
func sameJSON(a, b json.RawMessage) bool {
	var ca, cb bytes.Buffer
	return json.Compact(&ca, a) == nil && json.Compact(&cb, b) == nil && bytes.Equal(ca.Bytes(), cb.Bytes())
}

func (f *File) Transfer(from, to, by string) ([]Claim, error) {
	var moved []Claim
	err := f.edit(func(m map[string]entry) bool {
		for name, e := range m {
			if e.Session != from {
				continue
			}
			e.Session, e.From = to, by
			m[name] = e
			moved = append(moved, f.decode(name, e))
		}
		return len(moved) > 0
	})
	sortClaims(moved)
	return moved, err
}

func (f *File) Sweep(live func(holder string) bool) ([]Claim, error) {
	if all, err := f.All(); err != nil || !slices.ContainsFunc(all, func(c Claim) bool { return !live(c.Holder) }) {
		return nil, err
	}
	var dropped []Claim
	err := f.edit(func(m map[string]entry) bool {
		for name, e := range m {
			if !live(e.Session) {
				dropped = append(dropped, f.decode(name, e))
				delete(m, name)
			}
		}
		return len(dropped) > 0
	})
	sortClaims(dropped)
	return dropped, err
}
