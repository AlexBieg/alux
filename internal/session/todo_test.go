package session

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/alexbieg/alux/internal/mockapi"
)

func TestTheTodoListRidesTheNextPromptUntilANewSessionClearsIt(t *testing.T) {
	s, server := newTestSession(t,
		mockapi.Turn{Tools: []mockapi.ToolUse{{ID: "t1", Name: "todo", Input: map[string]any{"ops": []any{
			map[string]any{"op": "add", "text": "wire the handler"},
		}}}}},
		mockapi.Turn{Text: "planned"},
		mockapi.Turn{Text: "carrying on"},
		mockapi.Turn{Text: "fresh"},
	)
	s.Submit("plan it")
	snap := settled(t, s, "planned")
	if len(snap.Todos) != 1 || snap.Todos[0].Text != "wire the handler" {
		t.Fatalf("snapshot todos = %+v, want the one item", snap.Todos)
	}

	s.Submit("go on")
	settled(t, s, "carrying on")
	if prompt := lastUserText(t, server); !strings.Contains(prompt, "☐ 1 wire the handler") {
		t.Errorf("the next prompt does not carry the list:\n%s", prompt)
	}

	s.NewSession()
	s.Submit("something else")
	snap = settled(t, s, "fresh")
	if len(snap.Todos) != 0 {
		t.Errorf("snapshot todos after a new session = %+v, want none", snap.Todos)
	}
	if prompt := lastUserText(t, server); strings.Contains(prompt, "wire the handler") {
		t.Errorf("a new session's prompt carries the old list:\n%s", prompt)
	}
}

// lastUserText is every text block of the last request's final message, joined.
func lastUserText(t *testing.T, server *mockapi.Server) string {
	t.Helper()
	var body struct {
		Messages []struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"messages"`
	}
	raw, _ := json.Marshal(server.LastRequest())
	if err := json.Unmarshal(raw, &body); err != nil || len(body.Messages) == 0 {
		t.Fatalf("no messages in the last request: %v", err)
	}
	var parts []string
	for _, c := range body.Messages[len(body.Messages)-1].Content {
		parts = append(parts, c.Text)
	}
	return strings.Join(parts, "\n")
}
