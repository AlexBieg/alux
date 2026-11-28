package anthropic

import (
	"encoding/json"
	"fmt"

	"github.com/alexbieg/alux/internal/llm"
	sdk "github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
	"github.com/anthropics/anthropic-sdk-go/packages/param"
)

const contextManagementBeta = "context-management-2025-06-27"

// Params is req as SDK message params plus the request options it needs.
func Params(req llm.Request) (sdk.MessageNewParams, []option.RequestOption) {
	p := sdk.MessageNewParams{
		Model:     sdk.Model(req.Model),
		MaxTokens: req.MaxTokens,
		Tools:     Tools(req.Tools),
		Messages:  Messages(req.Messages),
	}
	if req.System != "" {
		p.System = []sdk.TextBlockParam{{Text: req.System}}
	}
	if req.ToolChoiceNone {
		p.ToolChoice = sdk.ToolChoiceUnionParam{OfNone: &sdk.ToolChoiceNoneParam{}}
	}
	// The SDK documents summarized as the default, but without it the model returns a signature
	// and no thinking text.
	if req.Thinking {
		p.Thinking = sdk.ThinkingConfigParamUnion{OfAdaptive: &sdk.ThinkingConfigAdaptiveParam{
			Display: sdk.ThinkingConfigAdaptiveDisplaySummarized,
		}}
	}
	if req.OutputSchema != nil {
		p.OutputConfig.Format = sdk.JSONOutputFormatParam{Schema: req.OutputSchema}
	}
	p.OutputConfig.Effort = sdk.OutputConfigEffort(req.Effort)
	if req.Cache != nil {
		cache := sdk.NewCacheControlEphemeralParam()
		cache.TTL = sdk.CacheControlEphemeralTTL(req.Cache.TTL)
		p.CacheControl = cache
	}
	return p, editOptions(req.ContextEdits)
}

// CountParams is req as count_tokens params. Tools go in through WithJSONSet because count_tokens
// has its own tool type.
func CountParams(req llm.Request) (sdk.MessageCountTokensParams, []option.RequestOption) {
	p := sdk.MessageCountTokensParams{Model: sdk.Model(req.Model), Messages: Messages(req.Messages)}
	if req.System != "" {
		p.System = sdk.MessageCountTokensParamsSystemUnion{OfTextBlockArray: []sdk.TextBlockParam{{Text: req.System}}}
	}
	var opts []option.RequestOption
	if len(req.Tools) > 0 {
		opts = append(opts, option.WithJSONSet("tools", Tools(req.Tools)))
	}
	return p, append(opts, editOptions(req.ContextEdits)...)
}

// Context management is on the SDK's Beta params only, hence the header and WithJSONSet.
func editOptions(e *llm.ContextEdits) []option.RequestOption {
	if e == nil {
		return nil
	}
	return []option.RequestOption{
		option.WithHeaderAdd("anthropic-beta", contextManagementBeta),
		option.WithJSONSet("context_management", ContextEdits(*e)),
	}
}

// ContextEdits is e in the API's shape, which requires clear_thinking first.
func ContextEdits(e llm.ContextEdits) sdk.BetaContextManagementConfigParam {
	edits := []sdk.BetaContextManagementConfigEditUnionParam{{
		OfClearThinking20251015: &sdk.BetaClearThinking20251015EditParam{
			Keep: sdk.BetaClearThinking20251015EditKeepUnionParam{
				OfThinkingTurns: &sdk.BetaThinkingTurnsParam{Value: e.KeepThinkingTurns},
			},
		},
	}}
	if c := e.ClearToolUses; c != nil {
		edits = append(edits, sdk.BetaContextManagementConfigEditUnionParam{
			OfClearToolUses20250919: &sdk.BetaClearToolUses20250919EditParam{
				Trigger: sdk.BetaClearToolUses20250919EditTriggerUnionParam{
					OfInputTokens: &sdk.BetaInputTokensTriggerParam{Value: c.TriggerInputTokens},
				},
				Keep:         sdk.BetaToolUsesKeepParam{Value: c.Keep},
				ClearAtLeast: sdk.BetaInputTokensClearAtLeastParam{Value: c.ClearAtLeast},
				ExcludeTools: c.ExcludeTools,
			},
		})
	}
	return sdk.BetaContextManagementConfigParam{Edits: edits}
}

func Tools(specs []llm.ToolSpec) []sdk.ToolUnionParam {
	if specs == nil {
		return nil
	}
	out := make([]sdk.ToolUnionParam, len(specs))
	for i, s := range specs {
		out[i] = Tool(s)
	}
	return out
}

func Tool(s llm.ToolSpec) sdk.ToolUnionParam {
	switch s.Builtin {
	case llm.BuiltinTextEditor:
		return sdk.ToolUnionParam{OfTextEditor20250728: &sdk.ToolTextEditor20250728Param{}}
	case llm.BuiltinToolSearchRegex:
		return sdk.ToolUnionParam{OfToolSearchToolRegex20251119: &sdk.ToolSearchToolRegex20251119Param{
			Type: sdk.ToolSearchToolRegex20251119TypeToolSearchToolRegex20251119,
		}}
	}
	p := sdk.ToolParam{Name: s.Name, InputSchema: inputSchema(s.Schema)}
	if s.Description != "" {
		p.Description = sdk.String(s.Description)
	}
	if s.DeferLoading {
		p.DeferLoading = sdk.Bool(true)
	}
	return sdk.ToolUnionParam{OfTool: &p}
}

// inputSchema splits a whole JSON Schema into the SDK's fields; type is the SDK's constant.
func inputSchema(schema map[string]any) sdk.ToolInputSchemaParam {
	var out sdk.ToolInputSchemaParam
	for k, v := range schema {
		switch k {
		case "type":
		case "properties":
			out.Properties = v
		case "required":
			out.Required = stringList(v)
		default:
			if out.ExtraFields == nil {
				out.ExtraFields = map[string]any{}
			}
			out.ExtraFields[k] = v
		}
	}
	return out
}

func stringList(v any) []string {
	switch v := v.(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, s := range v {
			if s, ok := s.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func Messages(ms []llm.Message) []sdk.MessageParam {
	if ms == nil {
		return nil
	}
	out := make([]sdk.MessageParam, len(ms))
	for i, m := range ms {
		out[i] = sdk.MessageParam{Role: sdk.MessageParamRole(m.Role), Content: Blocks(m.Blocks)}
	}
	return out
}

func Blocks(bs []llm.Block) []sdk.ContentBlockParamUnion {
	out := make([]sdk.ContentBlockParamUnion, len(bs))
	for i, b := range bs {
		out[i] = Block(b)
	}
	return out
}

func Block(b llm.Block) sdk.ContentBlockParamUnion {
	if len(b.Raw) > 0 {
		return param.Override[sdk.ContentBlockParamUnion](b.Raw)
	}
	switch b.Kind {
	case llm.BlockImage:
		return sdk.NewImageBlockBase64(b.MediaType, b.Data)
	case llm.BlockThinking:
		return sdk.NewThinkingBlock(b.Signature, b.Text)
	case llm.BlockToolUse:
		return sdk.NewToolUseBlock(b.ID, b.Input, b.Name)
	case llm.BlockToolResult:
		return sdk.ContentBlockParamUnion{OfToolResult: toolResult(b)}
	}
	return sdk.NewTextBlock(b.Text)
}

func toolResult(b llm.Block) *sdk.ToolResultBlockParam {
	content := make([]sdk.ToolResultBlockParamContentUnion, 0, len(b.Content))
	for _, c := range b.Content {
		switch c.Kind {
		case llm.BlockImage:
			content = append(content, sdk.ToolResultBlockParamContentUnion{OfImage: sdk.NewImageBlockBase64(c.MediaType, c.Data).OfImage})
		default:
			content = append(content, sdk.ToolResultBlockParamContentUnion{OfText: &sdk.TextBlockParam{Text: c.Text}})
		}
	}
	return &sdk.ToolResultBlockParam{ToolUseID: b.ToolUseID, Content: content, IsError: sdk.Bool(b.IsError)}
}

// Response is msg as a neutral response. Every block keeps its replay bytes, so history sent
// back is exactly what ToParam would have produced.
func Response(msg sdk.Message) (llm.Response, error) {
	r := llm.Response{
		Model:      string(msg.Model),
		StopReason: llm.StopReason(msg.StopReason),
		Usage: llm.Usage{
			Input:      msg.Usage.InputTokens,
			Output:     msg.Usage.OutputTokens,
			CacheRead:  msg.Usage.CacheReadInputTokens,
			CacheWrite: msg.Usage.CacheCreationInputTokens,
		},
	}
	for _, c := range msg.Content {
		b, err := FromParam(c.ToParam())
		if err != nil {
			return r, err
		}
		// The reply's own bytes, since re-encoding HTML-escapes them and a call's input is shown verbatim.
		if c.Type == "tool_use" {
			b.Input = c.Input
		}
		r.Blocks = append(r.Blocks, b)
	}
	return r, nil
}

// FromParam is p as a neutral block carrying its own replay bytes.
func FromParam(p sdk.ContentBlockParamUnion) (llm.Block, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return llm.Block{}, fmt.Errorf("encoding a reply block: %w", err)
	}
	b := llm.Block{Raw: raw, Kind: llm.BlockOpaque}
	// Read from the bytes: an elided type constant is empty on the struct and "type" on the wire.
	var head struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal(raw, &head)
	b.Type = head.Type
	if id := p.GetID(); id != nil {
		b.ID = *id
	}
	if name := p.GetName(); name != nil {
		b.Name = *name
	}
	if id := p.GetToolUseID(); id != nil {
		b.ToolUseID = *id
	}
	switch {
	case p.OfText != nil:
		b.Kind, b.Text = llm.BlockText, p.OfText.Text
	case p.OfThinking != nil:
		b.Kind, b.Text, b.Signature = llm.BlockThinking, p.OfThinking.Thinking, p.OfThinking.Signature
	case p.OfRedactedThinking != nil:
		b.Kind = llm.BlockThinking
	case p.OfToolUse != nil:
		b.Kind = llm.BlockToolUse
		input, err := json.Marshal(p.OfToolUse.Input)
		if err != nil {
			return llm.Block{}, fmt.Errorf("encoding a tool call's input: %w", err)
		}
		b.Input = input
	}
	return b, nil
}
