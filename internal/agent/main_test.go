package agent

import (
	"os"
	"testing"
)

// HOME is redirected before any test runs, so no test assembles its tools from this machine's
// ~/.config/alux/settings.json.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "alux-agent-test")
	if err != nil {
		panic(err)
	}
	os.Setenv("HOME", home)
	// Record search would otherwise call whatever Ollama this machine runs.
	os.Setenv("ALUX_RECORDS_EMBED", "off")
	// Every agent loads rules; tests that want some point ALUX_RECORDS at a store of their own.
	os.Setenv("ALUX_RECORDS", "off")
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}
