package anthropic

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/alexbieg/alux/internal/llm"
	sdk "github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
)

// modelsStub serves one model's metadata and records the path it was asked for.
func modelsStub(t *testing.T, status int, body string) (sdk.Client, *string) {
	t.Helper()
	var asked string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	// Retries are the SDK's business, not this test's, and waiting them out costs a second.
	return sdk.NewClient(
		option.WithBaseURL(server.URL), option.WithAPIKey("test"), option.WithMaxRetries(0),
	), &asked
}

// OpenRouter authenticates by bearer only, and a stray x-api-key would be a competing credential.
func TestAnAuthTokenIsSentAsABearerInPlaceOfTheAPIKey(t *testing.T) {
	var auth, apiKey string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth, apiKey = r.Header.Get("Authorization"), r.Header.Get("X-Api-Key")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"m","type":"model","display_name":"m","max_input_tokens":1}`))
	}))
	t.Cleanup(server.Close)
	t.Setenv("ANTHROPIC_BASE_URL", server.URL)
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-should-not-appear")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "sk-or-token")

	if _, err := ModelWindow(context.Background(), NewClient(option.WithMaxRetries(0)), "m"); err != nil {
		t.Fatal(err)
	}

	if auth != "Bearer sk-or-token" {
		t.Errorf("Authorization = %q, want the bearer token", auth)
	}
	if apiKey != "" {
		t.Errorf("X-Api-Key = %q, want none beside the token", apiKey)
	}
}

// The window is the gauge's denominator, and it differs fivefold across the lineup.
func TestContextWindowIsReadFromTheModelsEndpoint(t *testing.T) {
	client, asked := modelsStub(t, http.StatusOK,
		`{"id":"claude-opus-5","type":"model","display_name":"Claude Opus 5","max_input_tokens":1000000,"max_tokens":128000}`)

	got, _ := ModelWindow(context.Background(), client, "claude-opus-5")

	if got != 1_000_000 {
		t.Errorf("window = %d, want 1000000", got)
	}
	// Asking about the wrong model would mis-calibrate the gauge silently.
	if *asked != "/v1/models/claude-opus-5" {
		t.Errorf("asked for %q, want /v1/models/claude-opus-5", *asked)
	}
}

// Offline, or an unknown model, must leave the gauge conservative rather than zero the denominator.
func TestAFailedLookupLeavesTheFallbackWindow(t *testing.T) {
	client, _ := modelsStub(t, http.StatusInternalServerError, `{"error":{"message":"nope"}}`)

	if err := UseModel(context.Background(), &client, "claude-opus-5"); err == nil {
		t.Error("UseModel succeeded against a failing endpoint")
	}
	if got := llm.ContextWindow(); got != llm.DefaultContextWindow {
		t.Errorf("ContextWindow() = %d, want the %d fallback", got, llm.DefaultContextWindow)
	}
}

func TestUseModelStoresTheWindowAndRefusesAnUnknownModel(t *testing.T) {
	t.Setenv("ALUX_CONTEXT_WINDOW", "")
	t.Cleanup(func() { llm.SetDiscoveredWindow(0) })
	known, _ := modelsStub(t, http.StatusOK, `{"id":"claude-opus-5","type":"model","max_input_tokens":1000000}`)
	if err := UseModel(context.Background(), &known, "claude-opus-5"); err != nil {
		t.Fatal(err)
	}
	if got := llm.ContextWindow(); got != 1_000_000 {
		t.Fatalf("ContextWindow() = %d after UseModel, want 1000000", got)
	}

	unknown, _ := modelsStub(t, http.StatusNotFound, `{"type":"error","error":{"type":"not_found_error","message":"model: nope"}}`)
	if err := UseModel(context.Background(), &unknown, "nope"); err == nil {
		t.Error("UseModel accepted a model the API does not know")
	}
	if got := llm.ContextWindow(); got != 1_000_000 {
		t.Errorf("ContextWindow() = %d after a refused model, want the earlier 1000000 kept", got)
	}
}

// A stub says nothing about the field being populated in production, which would leave the gauge
// on its fallback forever. Metadata is not billed. Skipped unless ALUX_REAL_API is set.
func TestRealAPIReportsAWindowForTheDefaultModel(t *testing.T) {
	if os.Getenv("ALUX_REAL_API") == "" {
		t.Skip("set ALUX_REAL_API=1 to ask the real API")
	}

	got, _ := ModelWindow(context.Background(), Client(), llm.DefaultModel)

	if got < llm.DefaultContextWindow {
		t.Errorf("%s reports a %d-token window, want at least the %d fallback",
			llm.DefaultModel, got, llm.DefaultContextWindow)
	}
	t.Logf("%s reports a %d-token window", llm.DefaultModel, got)
}
