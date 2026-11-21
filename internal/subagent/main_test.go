package subagent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexbieg/alux/internal/paths"
)

// HOME is a temp dir whose settings name an existing vault, set before any test runs because
// vault.Root() caches its first answer; a vault tool offered anywhere would then show up.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "alux-subagent-test")
	if err != nil {
		panic(err)
	}
	os.Setenv("HOME", home)
	configureVault(home)
	os.Setenv("ALUX_RECORDS_EMBED", "off")
	os.Setenv("ALUX_RECORDS", "off")
	os.Setenv("PATH", withoutMiseShims(os.Getenv("PATH")))
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

func configureVault(home string) {
	notes := filepath.Join(home, "notes")
	config := filepath.Join(home, paths.Config)
	for _, dir := range []string{notes, config} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			panic(err)
		}
	}
	body, err := json.Marshal(map[string]string{"vault": notes})
	if err != nil {
		panic(err)
	}
	if err := os.WriteFile(filepath.Join(config, "settings.json"), body, 0o600); err != nil {
		panic(err)
	}
}

// A mise shim refuses to run once HOME no longer holds the trust list for the user's config.
func withoutMiseShims(path string) string {
	var kept []string
	for _, dir := range filepath.SplitList(path) {
		if filepath.Base(dir) == "shims" && filepath.Base(filepath.Dir(dir)) == "mise" {
			continue
		}
		kept = append(kept, dir)
	}
	return strings.Join(kept, string(os.PathListSeparator))
}
