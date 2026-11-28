package events

import (
	"context"
	"testing"
	"time"

	"github.com/alexbieg/alux/internal/agent"
	"github.com/alexbieg/alux/internal/mockapi"
	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
)

func watched(t *testing.T, turns ...mockapi.Turn) (*agent.Agent, *Log, agent.Callbacks) {
	t.Helper()
	t.Setenv("ALUX_RECORDS", "off")
	server := mockapi.New(turns...)
	t.Cleanup(server.Close)
	client := anthropic.NewClient(option.WithBaseURL(server.URL), option.WithAPIKey("test"), option.WithMaxRetries(0))
	a := &agent.Agent{Client: &client, Model: "asked-model", Window: 200_000, Standing: agent.NewRuleInjector("")}
	log := New(t.TempDir(), "sess1")
	var cb agent.Callbacks
	log.Watch(&cb, Who{Agent: Main, Turn: 1})
	return a, log, cb
}

func named(model string) *string { return &model }

// requestFields is the part of a request event that is not a time or a latency.
func requestFields(e map[string]any) map[string]any {
	out := map[string]any{}
	for _, k := range []string{"kind", "model", "stop_reason", "input_tokens", "cache_read_tokens", "cache_write_tokens", "output_tokens"} {
		out[k] = e[k]
	}
	_, out["has_error"] = e["error"]
	return out
}

func TestRequestEventsReportTheModelStopAndTokenSplit(t *testing.T) {
	for _, tc := range []struct {
		name string
		turn mockapi.Turn
		want map[string]any
	}{
		{"a normal reply names the replying model", mockapi.Turn{Text: "hi", Model: named("claude-reply")},
			map[string]any{"kind": KindRequest, "model": "claude-reply", "stop_reason": "end_turn", "input_tokens": 1.0,
				"cache_read_tokens": 0.0, "cache_write_tokens": 0.0, "output_tokens": 5.0, "has_error": false}},
		{"a reply with no model names the one asked for", mockapi.Turn{Text: "hi", Model: named("")},
			map[string]any{"kind": KindRequest, "model": "asked-model", "stop_reason": "end_turn", "input_tokens": 1.0,
				"cache_read_tokens": 0.0, "cache_write_tokens": 0.0, "output_tokens": 5.0, "has_error": false}},
		{"cache reads and writes are split out of the prompt",
			mockapi.Turn{Text: "hi", Usage: mockapi.Usage{InputTokens: 100, CacheRead: 2_000, CacheWrite: 300, OutputTokens: 50}},
			map[string]any{"kind": KindRequest, "model": "mock", "stop_reason": "end_turn", "input_tokens": 100.0,
				"cache_read_tokens": 2000.0, "cache_write_tokens": 300.0, "output_tokens": 50.0, "has_error": false}},
		{"an HTTP error keeps the asked-for model and zero tokens", mockapi.Turn{Status: 400},
			map[string]any{"kind": KindRequest, "model": "asked-model", "stop_reason": "error", "input_tokens": 0.0,
				"cache_read_tokens": 0.0, "cache_write_tokens": 0.0, "output_tokens": 0.0, "has_error": true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, log, cb := watched(t, tc.turn)
			a.RunTurn(t.Context(), []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock("go"))}, cb)

			got := lines(t, log)
			if len(got) != 1 {
				t.Fatalf("events %v, want one request", got)
			}
			if fields := requestFields(got[0]); !equal(fields, tc.want) {
				t.Errorf("request event %v, want %v", fields, tc.want)
			}
		})
	}
}

// The partial message_start is all a cancelled stream has, so its model and prompt usage are what get logged.
func TestACancelledStreamLogsThePartialReply(t *testing.T) {
	a, log, cb := watched(t, mockapi.Turn{Thinking: "weighing it", PauseMidThinking: 300 * time.Millisecond, Text: "never sent",
		Usage: mockapi.Usage{InputTokens: 40, CacheRead: 60}})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cb.OnThinking = func(string) { cancel() }

	res := a.RunTurn(ctx, []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock("go"))}, cb)
	if res.StopReason != agent.Cancelled {
		t.Fatalf("stop reason = %q", res.StopReason)
	}

	got := lines(t, log)
	want := map[string]any{"kind": KindRequest, "model": "mock", "stop_reason": agent.Cancelled, "input_tokens": 40.0,
		"cache_read_tokens": 60.0, "cache_write_tokens": 0.0, "output_tokens": 5.0, "has_error": true}
	if len(got) != 1 || !equal(requestFields(got[0]), want) {
		t.Fatalf("events %v, want one request matching %v", got, want)
	}
}

func TestToolEventsMarkErrorResultsAndRefusedCallsFailed(t *testing.T) {
	a, log, cb := watched(t,
		mockapi.Turn{Tools: []mockapi.ToolUse{
			{ID: "t1", Name: "probe", Input: map[string]any{}},
			{ID: "t2", Name: "broken", Input: map[string]any{}},
			{ID: "t3", Name: "bash", Input: map[string]any{"command": "gh pr comment 1 --body hi"}},
		}},
		mockapi.Turn{Text: "done"},
	)
	a.Handlers = map[string]agent.Handler{
		"probe": func(_ context.Context, call agent.Call, _ agent.Callbacks) anthropic.ContentBlockParamUnion {
			return anthropic.NewToolResultBlock(call.ID, "fine", false)
		},
		"broken": func(_ context.Context, call agent.Call, _ agent.Callbacks) anthropic.ContentBlockParamUnion {
			return anthropic.NewToolResultBlock(call.ID, "it broke", true)
		},
	}
	ran := false
	a.Fallback = func(_ context.Context, call agent.Call, _ agent.Callbacks) anthropic.ContentBlockParamUnion {
		ran = true
		return anthropic.NewToolResultBlock(call.ID, "ran", false)
	}

	a.RunTurn(t.Context(), []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock("go"))}, cb)
	if ran {
		t.Fatal("the PR-posting command was not refused")
	}

	failed := map[string]bool{}
	for _, e := range lines(t, log) {
		if e["kind"] == KindTool {
			failed[e["tool"].(string)], _ = e["failed"].(bool)
		}
	}
	want := map[string]bool{"probe": false, "broken": true, "bash": true}
	if len(failed) != len(want) {
		t.Fatalf("tool events %v, want %v", failed, want)
	}
	for tool, f := range want {
		if failed[tool] != f {
			t.Errorf("%s failed = %v, want %v", tool, failed[tool], f)
		}
	}
}

func equal(a, b map[string]any) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
