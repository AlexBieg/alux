package session

import (
	"context"
	"flag"
	"path/filepath"
	"testing"

	"github.com/alexbieg/alux/internal/agent"
	llmanthropic "github.com/alexbieg/alux/internal/llm/anthropic"
	"github.com/alexbieg/alux/internal/mockapi"
	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
)

var update = flag.Bool("update", false, "rewrite the golden files under testdata/golden")

func oneShot(t *testing.T, text string) (anthropic.Client, *mockapi.Server) {
	t.Helper()
	server := mockapi.New(mockapi.Turn{Text: text})
	t.Cleanup(server.Close)
	return anthropic.NewClient(option.WithBaseURL(server.URL), option.WithAPIKey("test")), server
}

func goldenRequests(t *testing.T, name string, server *mockapi.Server) {
	t.Helper()
	mockapi.CheckGolden(t, filepath.Join("testdata", "golden", name), mockapi.Render(server.Captured()), *update)
}

func TestGoldenTopicRequest(t *testing.T) {
	t.Setenv("ALUX_ALIAS_MODEL", "")
	client, server := oneShot(t, "acme login redirect")

	name, err := NameSession(llmanthropic.New(client), nil)(context.Background(), "[user]\nfix the login redirect in acme/app\n\n")
	if err != nil || name != "acme login redirect" {
		t.Fatalf("NameSession = %q, %v", name, err)
	}
	goldenRequests(t, "topic.txt", server)
}

func TestGoldenRecapRequest(t *testing.T) {
	client, server := oneShot(t, "Fixing the login redirect; stopped before the tests.")
	s := New(&agent.Agent{Client: &client, Model: "mock", Standing: agent.NewRuleInjector("")}, nil)
	s.push(KindUser, "fix the login redirect in acme/app", "", "")
	s.push(KindAssistant, "I changed the handler at example.com/login; tests remain.", "", "")

	if err := s.Recap(context.Background()); err != nil {
		t.Fatal(err)
	}
	goldenRequests(t, "recap.txt", server)
}

func TestGoldenExplainRequest(t *testing.T) {
	client, server := oneShot(t, "Deletes the build directory.")

	line, err := ExplainCommand(llmanthropic.New(client), nil)(context.Background(), "rm -rf build")
	if err != nil || line != "Deletes the build directory." {
		t.Fatalf("ExplainCommand = %q, %v", line, err)
	}
	goldenRequests(t, "explain.txt", server)
}
