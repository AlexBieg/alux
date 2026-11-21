package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/alexbieg/alux/internal/paths"
)

// removeRetiredFiles deletes the markdown vault's leftover files by exact name, never by glob, so notes and records.db beside them are safe.
func removeRetiredFiles() {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	for _, rel := range []string{
		filepath.Join(paths.Cache, "vault-index.db"),
		filepath.Join(paths.Cache, "vault-index.db-wal"),
		filepath.Join(paths.Cache, "vault-index.db-shm"),
		filepath.Join(paths.Cache, "vault-write.lock"),
		filepath.Join(paths.Share, "vault-aliases.db"),
		filepath.Join(paths.Share, "vault-aliases.db-wal"),
		filepath.Join(paths.Share, "vault-aliases.db-shm"),
		filepath.Join(paths.Share, "removed-trailers.jsonl"),
	} {
		if err := os.Remove(filepath.Join(home, rel)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintln(os.Stderr, "alux:", err)
		}
	}
}
