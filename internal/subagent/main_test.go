package subagent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// HOME is redirected before any test runs, so no test reads the user's real settings or records.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "alux-subagent-test")
	if err != nil {
		panic(err)
	}
	os.Setenv("HOME", home)
	os.Setenv("ALUX_RECORDS_EMBED", "off")
	os.Setenv("ALUX_RECORDS", "off")
	os.Setenv("PATH", withoutMiseShims(os.Getenv("PATH")))
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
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
