package main

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/alexbieg/alux/internal/paths"
)

func TestStartupCleanupRemovesOnlyTheNamedVaultFiles(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	gone := []string{
		filepath.Join(home, paths.Cache, "vault-index.db"),
		filepath.Join(home, paths.Cache, "vault-index.db-wal"),
		filepath.Join(home, paths.Cache, "vault-index.db-shm"),
		filepath.Join(home, paths.Cache, "vault-write.lock"),
		filepath.Join(home, paths.Share, "vault-aliases.db"),
		filepath.Join(home, paths.Share, "vault-aliases.db-wal"),
		filepath.Join(home, paths.Share, "vault-aliases.db-shm"),
		filepath.Join(home, paths.Share, "removed-trailers.jsonl"),
	}
	kept := map[string][]byte{
		filepath.Join(home, paths.Share, "records.db"):      []byte("SQLite format 3\x00records"),
		filepath.Join(home, paths.Share, "vault-export.md"): []byte("kept\n"),
		filepath.Join(home, "notes", "Example.md"):          []byte("# Example\n\nA note.\n"),
	}
	write := func(path string, body []byte) {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range gone {
		write(path, []byte("x"))
	}
	for path, body := range kept {
		write(path, body)
	}

	removeRetiredFiles()

	for _, path := range gone {
		if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s survived the cleanup (stat: %v)", path, err)
		}
	}
	for path, want := range kept {
		got, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("%s: %v", path, err)
		} else if !bytes.Equal(got, want) {
			t.Errorf("%s changed: %q, want %q", path, got, want)
		}
	}
}
