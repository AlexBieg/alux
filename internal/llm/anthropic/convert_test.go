package anthropic

import (
	"encoding/json"
	"testing"

	"github.com/alexbieg/alux/internal/llm"
	sdk "github.com/anthropics/anthropic-sdk-go"
)

func marshal(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// A reply block replayed with different bytes breaks a thinking signature or a tool-search pair.
func TestAReplyBlockReplaysAsTheBytesToParamProduces(t *testing.T) {
	reply := `{"id":"msg_1","type":"message","role":"assistant","model":"m","stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1},"content":[
		{"type":"thinking","thinking":"hm","signature":"sig"},
		{"type":"redacted_thinking","data":"opaque"},
		{"type":"server_tool_use","id":"srvtoolu_1","name":"tool_search_tool_regex","input":{"pattern":"x"}},
		{"type":"tool_search_tool_result","tool_use_id":"srvtoolu_1","content":{"type":"tool_search_tool_search_result","tool_references":[{"type":"tool_reference","tool_name":"mcp__a__b"}]}},
		{"type":"text","text":"done"},
		{"type":"tool_use","id":"toolu_1","name":"bash","input":{"command":"ls"}}]}`
	var msg sdk.Message
	if err := json.Unmarshal([]byte(reply), &msg); err != nil {
		t.Fatal(err)
	}

	res, err := Response(msg)
	if err != nil {
		t.Fatal(err)
	}

	want := msg.ToParam().Content
	if len(res.Blocks) != len(want) {
		t.Fatalf("%d blocks, want %d", len(res.Blocks), len(want))
	}
	for i, b := range res.Blocks {
		if got, w := marshal(t, Block(b)), marshal(t, want[i]); got != w {
			t.Errorf("block %d replays as\n%s\nwant\n%s", i, got, w)
		}
	}
}

// settled pairs server calls with their results, and /context labels them, by these fields alone.
func TestReplyBlocksCarryTheirKindTypeAndIDs(t *testing.T) {
	reply := `{"id":"msg_1","type":"message","role":"assistant","model":"m","stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1},"content":[
		{"type":"redacted_thinking","data":"opaque"},
		{"type":"server_tool_use","id":"srvtoolu_1","name":"tool_search_tool_regex","input":{}},
		{"type":"tool_search_tool_result","tool_use_id":"srvtoolu_1","content":{"type":"tool_search_tool_search_result","tool_references":[]}},
		{"type":"tool_use","id":"toolu_1","name":"bash","input":{"command":"ls"}}]}`
	var msg sdk.Message
	if err := json.Unmarshal([]byte(reply), &msg); err != nil {
		t.Fatal(err)
	}

	res, err := Response(msg)
	if err != nil {
		t.Fatal(err)
	}

	want := []llm.Block{
		{Kind: llm.BlockThinking, Type: "redacted_thinking"},
		{Kind: llm.BlockOpaque, Type: "server_tool_use", ID: "srvtoolu_1", Name: "tool_search_tool_regex"},
		{Kind: llm.BlockOpaque, Type: "tool_search_tool_result", ToolUseID: "srvtoolu_1"},
		{Kind: llm.BlockToolUse, Type: "tool_use", ID: "toolu_1", Name: "bash", Input: json.RawMessage(`{"command":"ls"}`)},
	}
	for i, b := range res.Blocks {
		w := want[i]
		if b.Kind != w.Kind || b.Type != w.Type || b.ID != w.ID || b.Name != w.Name || b.ToolUseID != w.ToolUseID ||
			string(b.Input) != string(w.Input) {
			t.Errorf("block %d = %+v, want %+v", i, b, w)
		}
	}
}

// The approval prompt shows a call's input as sent; re-encoding it would show && as \u0026\u0026.
func TestAToolCallKeepsItsInputBytes(t *testing.T) {
	input := `{"command": "make && make test"}`
	reply := `{"id":"msg_1","type":"message","role":"assistant","model":"m","stop_reason":"tool_use","usage":{"input_tokens":1,"output_tokens":1},"content":[
		{"type":"tool_use","id":"toolu_1","name":"bash","input":` + input + `}]}`
	var msg sdk.Message
	if err := json.Unmarshal([]byte(reply), &msg); err != nil {
		t.Fatal(err)
	}

	res, err := Response(msg)
	if err != nil {
		t.Fatal(err)
	}

	if got := string(res.Blocks[0].Input); got != input {
		t.Errorf("input = %s, want %s", got, input)
	}
}

// Thirty-odd tools send additionalProperties:false; a schema split that dropped it would loosen them all.
func TestAWholeSchemaSendsTheSameToolAsTheSDKShape(t *testing.T) {
	spec := llm.ToolSpec{Name: "grep", Description: "Search.", Schema: map[string]any{
		"type":                 "object",
		"properties":           map[string]any{"pattern": map[string]any{"type": "string"}},
		"required":             []string{"pattern"},
		"additionalProperties": false,
	}}
	sdkShape := sdk.ToolUnionParam{OfTool: &sdk.ToolParam{
		Name:        "grep",
		Description: sdk.String("Search."),
		InputSchema: sdk.ToolInputSchemaParam{
			Properties:  map[string]any{"pattern": map[string]any{"type": "string"}},
			Required:    []string{"pattern"},
			ExtraFields: map[string]any{"additionalProperties": false},
		},
	}}

	if got, want := marshal(t, Tool(spec)), marshal(t, sdkShape); got != want {
		t.Errorf("tool =\n%s\nwant\n%s", got, want)
	}
}

func TestBuiltinToolsSendTheProviderDefinedTypes(t *testing.T) {
	editor := marshal(t, Tool(llm.ToolSpec{Name: "str_replace_based_edit_tool", Builtin: llm.BuiltinTextEditor}))
	if want := marshal(t, sdk.ToolUnionParam{OfTextEditor20250728: &sdk.ToolTextEditor20250728Param{Name: "str_replace_based_edit_tool"}}); editor != want {
		t.Errorf("editor = %s, want %s", editor, want)
	}
	search := marshal(t, Tool(llm.ToolSpec{Builtin: llm.BuiltinToolSearchRegex}))
	if want := `{"type":"tool_search_tool_regex_20251119","name":"tool_search_tool_regex"}`; search != want {
		t.Errorf("tool search = %s, want %s", search, want)
	}
}

// A nil Cache must omit cache_control: FinalizeWith and the one-shot calls send none today.
func TestNilCacheAndEditsAreOmitted(t *testing.T) {
	p, opts := Params(llm.Request{Model: "m", MaxTokens: 1, Messages: []llm.Message{llm.UserText("hi")}})

	if got := marshal(t, p); got != `{"max_tokens":1,"messages":[{"content":[{"text":"hi","type":"text"}],"role":"user"}],"model":"m"}` {
		t.Errorf("params = %s", got)
	}
	if len(opts) != 0 {
		t.Errorf("%d request options, want none without context edits", len(opts))
	}
}
