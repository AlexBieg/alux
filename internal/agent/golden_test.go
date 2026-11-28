package agent

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/alexbieg/alux/internal/llm"
	"github.com/alexbieg/alux/internal/mockapi"
)

var update = flag.Bool("update", false, "rewrite the golden files under testdata/golden")

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	mockapi.CheckGolden(t, filepath.Join("testdata", "golden", name), got, *update)
}

func goldenRequests(t *testing.T, name string, server *mockapi.Server) {
	t.Helper()
	golden(t, name, mockapi.Render(server.Captured()))
}

var (
	toolSearchTool = llm.ToolSpec{Name: "tool_search_tool_regex", Builtin: llm.BuiltinToolSearchRegex}
	deferredTool   = llm.ToolSpec{
		Name:         "mcp__notes__search",
		Description:  "Search the notes.",
		DeferLoading: true,
		Schema: map[string]any{
			"properties":           map[string]any{"query": map[string]any{"type": "string"}},
			"required":             []string{"query"},
			"additionalProperties": false,
		},
	}
)

func searchingTools() []llm.ToolSpec {
	return []llm.ToolSpec{BashTool(), toolSearchTool, deferredTool}
}

func echo(id string) mockapi.ToolUse {
	return mockapi.ToolUse{ID: id, Name: "bash", Input: map[string]any{"command": "echo golden"}}
}

func TestGoldenMainTurnWithToolsThinkingEffortAndCacheTTL(t *testing.T) {
	a, server := testAgent(t,
		mockapi.Turn{Thinking: "planning the run", Text: "Running it.", Tools: []mockapi.ToolUse{echo("toolu_1")}},
		mockapi.Turn{Text: "It printed golden."},
	)
	a.Effort = "high"
	a.CacheTTL = "1h"

	if res := a.RunTurn(context.Background(), user("run echo golden"), (&recorder{}).callbacks()); res.StopReason != "end_turn" {
		t.Fatalf("stop reason = %q", res.StopReason)
	}
	goldenRequests(t, "main_turn.txt", server)
}

func TestGoldenPlainTurnWithNothingOptionalSet(t *testing.T) {
	a, server := testAgent(t, mockapi.Turn{Text: "hello there"})
	a.Tools = nil

	if res := a.RunTurn(context.Background(), user("hi"), (&recorder{}).callbacks()); res.StopReason != "end_turn" {
		t.Fatalf("stop reason = %q", res.StopReason)
	}
	goldenRequests(t, "plain_turn.txt", server)
}

func subagentStyle(a *Agent) {
	a.Window = 200_000
	a.ClearToolResults = true
	a.ExcludeTools = []string{"vault_record_read"}
	a.Todos = &Todos{}
	a.MaxSteps = 5
	a.OutputSchema = map[string]any{
		"type":                 "object",
		"properties":           map[string]any{"summary": map[string]any{"type": "string"}},
		"required":             []string{"summary"},
		"additionalProperties": false,
	}
}

func TestGoldenSubagentTurnWithClearToolResultsExcludeToolsAndOutputSchema(t *testing.T) {
	a, server := testAgent(t,
		mockapi.Turn{Tools: []mockapi.ToolUse{echo("toolu_1")}},
		mockapi.Turn{Text: `{"summary":"printed golden"}`},
	)
	a.Tools = func() []llm.ToolSpec { return []llm.ToolSpec{BashTool()} }
	subagentStyle(a)

	if res := a.RunTurn(context.Background(), user("run echo golden"), (&recorder{}).callbacks()); res.StopReason != "end_turn" {
		t.Fatalf("stop reason = %q", res.StopReason)
	}
	goldenRequests(t, "subagent_turn.txt", server)
}

func TestGoldenFinalizeWith(t *testing.T) {
	history := append(user("fix the login redirect in acme/app"),
		llm.AssistantText("I changed the handler; tests remain."))
	for _, tc := range []struct {
		name  string
		clear bool
	}{
		{"finalize.txt", false},
		{"finalize_clear_tool_results.txt", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, server := testAgent(t, mockapi.Turn{Text: "Left: the redirect test."})
			a.Tools = func() []llm.ToolSpec { return []llm.ToolSpec{BashTool()} }
			if tc.clear {
				subagentStyle(a)
			}

			said, err := a.FinalizeWith(context.Background(), history, "Say what is left.", 1000, Callbacks{})
			if err != nil || said != "Left: the redirect test." {
				t.Fatalf("FinalizeWith = %q, %v", said, err)
			}
			goldenRequests(t, tc.name, server)
		})
	}
}

// searchHistory holds every block kind the breakdown labels, server tool search included.
func searchHistory() []llm.Message {
	return []llm.Message{
		llm.UserText("find my notes on acme/app"),
		{Role: llm.RoleAssistant, Blocks: []llm.Block{
			{Kind: llm.BlockThinking, Signature: "sig-1", Text: "the notes tool is deferred"},
			{Kind: llm.BlockThinking, Type: "redacted_thinking", Raw: []byte(`{"data":"redacted-1","type":"redacted_thinking"}`)},
			{Kind: llm.BlockOpaque, Type: "server_tool_use", ID: "srvtoolu_1", Name: "tool_search_tool_regex",
				Raw: []byte(`{"id":"srvtoolu_1","input":{"pattern":"notes"},"name":"tool_search_tool_regex","type":"server_tool_use"}`)},
			{Kind: llm.BlockOpaque, Type: "tool_search_tool_result", ToolUseID: "srvtoolu_1",
				Raw: []byte(`{"content":{"tool_references":[{"tool_name":"mcp__notes__search","type":"tool_reference"}],"type":"tool_search_tool_search_result"},"tool_use_id":"srvtoolu_1","type":"tool_search_tool_result"}`)},
			llm.TextBlock("Searching the notes."),
			{Kind: llm.BlockToolUse, ID: "toolu_1", Name: "mcp__notes__search", Input: []byte(`{"query":"acme/app"}`)},
		}},
		{Role: llm.RoleUser, Blocks: []llm.Block{llm.TextResult("toolu_1", "acme/app: deploy notes", false)}},
		llm.AssistantText("Found the deploy notes."),
	}
}

// count_tokens requests run concurrently, so they are sorted by body before rendering.
func TestGoldenBreakdownCountsAndReport(t *testing.T) {
	a, server := testAgent(t)
	a.Window = 200_000
	a.Tools = func() []llm.ToolSpec {
		return append([]llm.ToolSpec{BuiltinTools()[1]}, searchingTools()...)
	}

	report, err := a.Breakdown(context.Background(), searchHistory())
	if err != nil {
		t.Fatal(err)
	}

	reqs := server.Captured()
	slices.SortFunc(reqs, func(x, y mockapi.Captured) int { return bytes.Compare(x.Body, y.Body) })
	golden(t, "breakdown_requests.txt", mockapi.Render(reqs))

	var b bytes.Buffer
	for _, row := range report.Rows {
		fmt.Fprintf(&b, "%s\t%d\n", row.Label, row.Tokens)
	}
	fmt.Fprintf(&b, "total\t%d\nmanaged\t%d\nwindow\t%d\n", report.Total, report.Managed, report.Window)
	golden(t, "breakdown_report.txt", b.Bytes())
}

func TestGoldenServerBlocksReplayOnTheNextRequest(t *testing.T) {
	a, server := testAgent(t,
		mockapi.Turn{
			Thinking:         "the notes tool is deferred",
			RedactedThinking: "redacted-1",
			ServerTools: []mockapi.ServerToolUse{{ID: "srvtoolu_1", Name: "tool_search_tool_regex",
				Input: map[string]any{"pattern": "notes"}, References: []string{"mcp__notes__search"}}},
			Text: "The notes tool is available.",
		},
		mockapi.Turn{Text: "ok"},
	)
	a.Tools = searchingTools

	res := a.RunTurn(context.Background(), user("find my notes"), (&recorder{}).callbacks())
	if res.StopReason != "end_turn" {
		t.Fatalf("stop reason = %q", res.StopReason)
	}
	next := append(res.History, llm.UserText("and now?"))
	if res := a.RunTurn(context.Background(), next, (&recorder{}).callbacks()); res.StopReason != "end_turn" {
		t.Fatalf("second stop reason = %q", res.StopReason)
	}
	goldenRequests(t, "server_blocks_replay.txt", server)
}

// Request 2 resends the paused call as-is, the cancel ends the turn, and request 3 shows what settled kept.
func TestGoldenAnUnansweredServerCallAcrossAPauseAndACancel(t *testing.T) {
	a, server := testAgent(t,
		mockapi.Turn{
			ServerTools: []mockapi.ServerToolUse{{ID: "srvtoolu_1", Name: "tool_search_tool_regex",
				Input: map[string]any{"pattern": "notes"}, Unanswered: true}},
			Text: "Searching.",
			Stop: "pause_turn",
		},
		mockapi.Turn{Thinking: "still searching", PauseMidThinking: 300 * time.Millisecond, Text: "never sent"},
		mockapi.Turn{Text: "ok"},
	)
	a.Tools = searchingTools

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cb := (&recorder{}).callbacks()
	cb.OnThinking = func(string) { cancel() }
	res := a.RunTurn(ctx, user("find my notes"), cb)
	if res.StopReason != Cancelled {
		t.Fatalf("stop reason = %q, want cancelled", res.StopReason)
	}

	next := append(res.History, llm.UserText("and now?"))
	if res := a.RunTurn(context.Background(), next, (&recorder{}).callbacks()); res.StopReason != "end_turn" {
		t.Fatalf("stop reason after the cancel = %q", res.StopReason)
	}
	goldenRequests(t, "unanswered_server_call.txt", server)
}
