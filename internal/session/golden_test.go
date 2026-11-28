package session

import (
	"context"
	"flag"
	"path/filepath"
	"testing"

	"github.com/alexbieg/alux/internal/agent"
	llmanthropic "github.com/alexbieg/alux/internal/llm/anthropic"
	"github.com/alexbieg/alux/internal/mockapi"
)

var update = flag.Bool("update", false, "rewrite the golden files under testdata/golden")

func oneShot(t *testing.T, text string) (*llmanthropic.Provider, *mockapi.Server) {
	t.Helper()
	server := mockapi.New(mockapi.Turn{Text: text})
	t.Cleanup(server.Close)
	return llmanthropic.NewAt(server.URL, "test", false), server
}

func goldenRequests(t *testing.T, name string, server *mockapi.Server) {
	t.Helper()
	mockapi.CheckGolden(t, filepath.Join("testdata", "golden", name), mockapi.Render(server.Captured()), *update)
}

func TestGoldenTopicRequest(t *testing.T) {
	t.Setenv("ALUX_ALIAS_MODEL", "")
	provider, server := oneShot(t, "acme login redirect")

	name, err := NameSession(provider, nil)(context.Background(), "[user]\nfix the login redirect in acme/app\n\n")
	if err != nil || name != "acme login redirect" {
		t.Fatalf("NameSession = %q, %v", name, err)
	}
	goldenRequests(t, "topic.txt", server)
}

func TestGoldenRecapRequest(t *testing.T) {
	provider, server := oneShot(t, "Fixing the login redirect; stopped before the tests.")
	s := New(&agent.Agent{Provider: provider, Model: "mock", Standing: agent.NewRuleInjector("")}, nil)
	s.push(KindUser, "fix the login redirect in acme/app", "", "")
	s.push(KindAssistant, "I changed the handler at example.com/login; tests remain.", "", "")

	if err := s.Recap(context.Background()); err != nil {
		t.Fatal(err)
	}
	goldenRequests(t, "recap.txt", server)
}

func TestGoldenExplainRequest(t *testing.T) {
	provider, server := oneShot(t, "Deletes the build directory.")

	line, err := ExplainCommand(provider, nil)(context.Background(), "rm -rf build")
	if err != nil || line != "Deletes the build directory." {
		t.Fatalf("ExplainCommand = %q, %v", line, err)
	}
	goldenRequests(t, "explain.txt", server)
}
