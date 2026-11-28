package llm

import (
	"context"
	"encoding/json"
)

type Role string

const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
)

type Message struct {
	Role   Role
	Blocks []Block
}

type BlockKind string

const (
	BlockText       BlockKind = "text"
	BlockImage      BlockKind = "image"
	BlockThinking   BlockKind = "thinking"
	BlockToolUse    BlockKind = "tool_use"
	BlockToolResult BlockKind = "tool_result"
	// BlockOpaque is a provider-side block the harness never builds, such as a server tool call or its result.
	BlockOpaque BlockKind = "opaque"
)

// Block is one piece of a message. Raw, when set, is what the provider replays in place of the
// other fields, so a block taken from a reply must have Raw cleared before it is edited.
type Block struct {
	Kind BlockKind
	// Type is the provider's own name for the block, such as server_tool_use or redacted_thinking.
	Type string

	Text      string
	Signature string

	ID        string
	Name      string
	Input     json.RawMessage
	ToolUseID string
	IsError   bool
	Content   []Block

	MediaType string
	Data      string

	Raw json.RawMessage
}

func TextBlock(text string) Block { return Block{Kind: BlockText, Text: text} }

func UserText(text string) Message {
	return Message{Role: RoleUser, Blocks: []Block{TextBlock(text)}}
}

func AssistantText(text string) Message {
	return Message{Role: RoleAssistant, Blocks: []Block{TextBlock(text)}}
}

func ImageBlock(mediaType, base64Data string) Block {
	return Block{Kind: BlockImage, MediaType: mediaType, Data: base64Data}
}

// ToolResult answers the tool_use with id. content is usually one text block.
func ToolResult(id string, isError bool, content ...Block) Block {
	return Block{Kind: BlockToolResult, ToolUseID: id, IsError: isError, Content: content}
}

func TextResult(id, text string, isError bool) Block {
	return ToolResult(id, isError, TextBlock(text))
}

// Builtin names a tool whose schema the provider supplies; both are Anthropic-only.
const (
	BuiltinTextEditor      = "text_editor_20250728"
	BuiltinToolSearchRegex = "tool_search_tool_regex_20251119"
)

// ToolSpec is one tool offered to the model. Schema is the whole JSON Schema object.
type ToolSpec struct {
	Name         string
	Description  string
	Schema       map[string]any
	DeferLoading bool
	Builtin      string
}

type CacheSpec struct {
	// TTL is empty for the provider's default lifetime.
	TTL string
}

type ContextEdits struct {
	KeepThinkingTurns int64
	ClearToolUses     *ClearToolUses
}

type ClearToolUses struct {
	TriggerInputTokens int64
	Keep               int64
	ClearAtLeast       int64
	ExcludeTools       []string
}

// Request is one model call. Nil Cache or ContextEdits omits them from the request.
type Request struct {
	Model          string
	System         string
	Messages       []Message
	Tools          []ToolSpec
	MaxTokens      int64
	ToolChoiceNone bool
	Thinking       bool
	OutputSchema   map[string]any
	Effort         string
	Cache          *CacheSpec
	ContextEdits   *ContextEdits
}

type StopReason string

const (
	StopEndTurn   StopReason = "end_turn"
	StopToolUse   StopReason = "tool_use"
	StopMaxTokens StopReason = "max_tokens"
	StopPauseTurn StopReason = "pause_turn"
)

type Usage struct {
	Input      int64
	Output     int64
	CacheRead  int64
	CacheWrite int64
}

// Prompt is the whole prompt: cached tokens are cheaper, not absent.
func (u Usage) Prompt() int64 { return u.Input + u.CacheRead + u.CacheWrite }

type Response struct {
	Model      string
	Blocks     []Block
	StopReason StopReason
	Usage      Usage
}

// Text is the response's text blocks joined, which is all of it a cancelled stream keeps.
func (r Response) Text() string {
	var out string
	for _, b := range r.Blocks {
		if b.Kind == BlockText {
			out += b.Text
		}
	}
	return out
}

func (r Response) Message() Message { return Message{Role: RoleAssistant, Blocks: r.Blocks} }

// StreamHandler receives a stream's deltas; each field may be nil.
type StreamHandler struct {
	OnText     func(delta string)
	OnThinking func(delta string)
	OnBlockEnd func(kind BlockKind)
}

// Provider is a model API. On error, Stream returns what had accumulated before it.
type Provider interface {
	Stream(ctx context.Context, req Request, h StreamHandler) (Response, error)
	Complete(ctx context.Context, req Request) (Response, error)
	CountTokens(ctx context.Context, req Request) (int64, error)
}
