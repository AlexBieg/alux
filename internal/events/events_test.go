package events

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/alexbieg/alux/internal/agent"
	"github.com/alexbieg/alux/internal/mockapi"
	"github.com/alexbieg/alux/internal/records"
	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
)

var tokenFields = []string{"input_tokens", "cache_read_tokens", "cache_write_tokens", "output_tokens"}

// lines is the log's events as raw JSON objects, so a test sees which fields were written.
func lines(t *testing.T, log *Log) []map[string]any {
	t.Helper()
	f, err := os.Open(log.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []map[string]any
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var e map[string]any
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
	}
	return out
}

func TestARequestEventWritesEveryTokenFieldEvenAtZeroAndAToolEventWritesNone(t *testing.T) {
	log := New(t.TempDir(), "sess1")
	var cb agent.Callbacks
	log.Watch(&cb, Who{Agent: "coder"})
	cb.OnRequest(agent.Request{Model: "m", Usage: agent.Usage{Prompt: 5, Output: 2}, StopReason: "end_turn"})
	cb.OnCall(agent.Call{ID: "t1", Name: "probe"}, anthropic.NewToolResultBlock("t1", "done", false))

	got := lines(t, log)
	if len(got) != 2 {
		t.Fatalf("events %v, want a request and a tool call", got)
	}
	for _, field := range tokenFields {
		if _, ok := got[0][field]; !ok {
			t.Errorf("request event %v has no %s", got[0], field)
		}
		if _, ok := got[1][field]; ok {
			t.Errorf("tool event %v carries %s", got[1], field)
		}
	}
}

func TestAFailedRequestWritesARequestEventWithItsError(t *testing.T) {
	t.Setenv("ALUX_RECORDS", "off")
	server := mockapi.New(mockapi.Turn{Status: 400})
	t.Cleanup(server.Close)
	client := anthropic.NewClient(option.WithBaseURL(server.URL), option.WithAPIKey("test"), option.WithMaxRetries(0))
	a := &agent.Agent{Client: &client, Model: "mock", Standing: agent.NewRuleInjector("")}
	log := New(t.TempDir(), "sess1")
	var cb agent.Callbacks
	log.Watch(&cb, Who{Agent: Main, Turn: 1})
	a.RunTurn(t.Context(), []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock("go"))}, cb)

	got := lines(t, log)
	if len(got) != 1 || got[0]["kind"] != KindRequest || got[0]["stop_reason"] != "error" || got[0]["error"] == nil ||
		got[0]["model"] != "mock" {
		t.Fatalf("events %v, want one mock request that stopped on an error and names it", got)
	}
}

func TestAHeldCallWritesAHoldEventWithTheRuleID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "records.db")
	t.Setenv("ALUX_RECORDS", path)
	t.Setenv("ALUX_RECORDS_EMBED", "off")
	store, err := records.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	actor := records.Actor{Kind: "agent", Agent: "test"}
	if _, err := store.AddEntity(records.EntityInput{Type: "repo", Name: "acme/app", Sensitivity: "normal"}, actor); err != nil {
		t.Fatal(err)
	}
	rule, err := store.Add(records.RecordInput{Kind: "rule", Subject: "acme/app", Title: "the probe rule", Sensitivity: "normal",
		Attrs:  map[string]any{"how_to_apply": "Probe carefully.", "mode": "hold", "trigger": []any{map[string]any{"tool": "probe"}}},
		Source: records.Source{Type: "conversation", Ref: "test"}}, actor)
	if err != nil {
		t.Fatal(err)
	}
	store.Close()

	ran := false
	a := &agent.Agent{Standing: agent.NewRuleInjector(""), Handlers: map[string]agent.Handler{
		"probe": func(_ context.Context, call agent.Call, _ agent.Callbacks) anthropic.ContentBlockParamUnion {
			ran = true
			return anthropic.NewToolResultBlock(call.ID, "done", false)
		},
	}}
	log := New(t.TempDir(), "sess1")
	var cb agent.Callbacks
	log.Watch(&cb, Who{Agent: "coder", Run: "d1"})
	a.Run(t.Context(), agent.Call{ID: "t1", Name: "probe"}, cb)
	if ran {
		t.Fatal("the hold rule let the call run")
	}

	f, err := os.Open(log.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var holds []Event
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var e Event
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		if e.Kind == KindHold {
			holds = append(holds, e)
		}
	}
	want := agent.FiredRule{ID: rule.ID, Mode: "hold"}
	if len(holds) != 1 || holds[0].Tool != "probe" || holds[0].Agent != "coder" || holds[0].Run != "d1" ||
		len(holds[0].Rules) != 1 || holds[0].Rules[0] != want {
		t.Fatalf("hold events %+v, want one for probe from coder's run d1 carrying %+v", holds, want)
	}
}
