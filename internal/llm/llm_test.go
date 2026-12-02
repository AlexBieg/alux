package llm

import (
	"os"
	"path/filepath"
	"testing"
)

// writeAuthFile puts an auth file in a throwaway home and points HOME at it. os.UserHomeDir
// reads HOME on unix, so this reaches the same path production does.
func writeAuthFile(t *testing.T, body string) {
	t.Helper()
	home := t.TempDir()
	path := filepath.Join(home, AuthFile)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
}

// The file is the whole point of this path: a key kept on disk has to reach the client without
// ANTHROPIC_API_KEY being exported anywhere.
func TestTheAuthFileSuppliesTheKeyWhenTheEnvironmentIsEmpty(t *testing.T) {
	writeAuthFile(t, `{"anthropic":{"type":"api_key","key":"sk-ant-from-file"}}`)
	t.Setenv("ANTHROPIC_API_KEY", "")

	if got := apiKey(); got != "sk-ant-from-file" {
		t.Errorf("apiKey() = %q, want the key from the file", got)
	}
}

// `ANTHROPIC_API_KEY=... alux` in front of one command is how a one-off or rotated key gets
// used. A file that won would make that impossible, so the precedence is load-bearing.
func TestTheEnvironmentKeyBeatsTheAuthFile(t *testing.T) {
	writeAuthFile(t, `{"anthropic":{"type":"api_key","key":"sk-ant-from-file"}}`)
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-from-env")

	if got := apiKey(); got != "sk-ant-from-env" {
		t.Errorf("apiKey() = %q, want the environment to win", got)
	}
}

// Pi writes type "oauth" for a subscription login. That token needs a bearer header and a Claude
// Code masquerade alux does not do, so sending it as an API key would only buy an opaque
// 401 — refusing it keeps the failure legible.
func TestAnOAuthCredentialInTheAuthFileIsRefused(t *testing.T) {
	writeAuthFile(t, `{"anthropic":{"type":"oauth","key":"sk-ant-oat01-nope"}}`)
	t.Setenv("ANTHROPIC_API_KEY", "")

	if got := apiKey(); got != "" {
		t.Errorf("apiKey() = %q, want nothing for a credential type alux cannot use", got)
	}
}

// A gateway user has no Anthropic key at all, so startup must not refuse them.
func TestAnAuthTokenAloneSatisfiesTheKeyCheck(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "sk-or-token")

	if err := KeyError(); err != nil {
		t.Errorf("KeyError() = %v, want nil with only a token", err)
	}
}

// The override exists for a model the endpoint reports wrongly, so it must beat discovery too.
func TestTheEnvOverrideBeatsTheDiscoveredWindow(t *testing.T) {
	discovered.Store(1_000_000)
	t.Cleanup(func() { discovered.Store(0) })

	if got := ContextWindow(); got != 1_000_000 {
		t.Fatalf("ContextWindow() = %d, want the discovered 1000000", got)
	}

	t.Setenv("ALUX_CONTEXT_WINDOW", "500000")

	if got := ContextWindow(); got != 500_000 {
		t.Errorf("ContextWindow() = %d, want the overridden 500000", got)
	}
}
