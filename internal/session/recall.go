package session

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/alexbieg/alux/internal/agent"
	"github.com/alexbieg/alux/internal/compact"
	"github.com/alexbieg/alux/internal/llm"
)

// wireRecall offers the recall tool while the conversation is a compacted one, reading the events its view numbered.
func (s *Session) wireRecall() {
	if s.agent == nil {
		return
	}
	base := s.agent.Tools
	s.agent.Tools = func() []llm.ToolSpec {
		var out []llm.ToolSpec
		if base != nil {
			out = base()
		}
		s.mu.Lock()
		on := s.recalled != nil
		s.mu.Unlock()
		if on {
			out = append(out, recallParam())
		}
		return out
	}
	if s.agent.Handlers == nil {
		s.agent.Handlers = map[string]agent.Handler{}
	}
	s.agent.Handlers[compact.RecallTool] = s.recall
}

func recallParam() llm.ToolSpec {
	return llm.ToolSpec{
		Name: compact.RecallTool,
		Description: "Return steps of the compacted history in full, numbered as the compacted view numbers them: " +
			"user messages, replies, and each tool call with its input and output. Take the range from a view line such as [120-135] or @42. " +
			"One call returns at most 40,000 characters and says where it stopped. " +
			"With query instead of steps, list the lines of any step containing that text (case-insensitive), each under its step number, " +
			"to find a path, id, command or output the view left out.",
		Schema: map[string]any{
			"properties": map[string]any{
				"steps": map[string]any{"type": "string", "description": "A step number or range, e.g. 42 or 120-135."},
				"query": map[string]any{"type": "string", "description": "Text to find in the full history, e.g. a file name or an error string."},
			},
		},
	}
}

func (s *Session) recall(_ context.Context, call agent.Call, cb agent.Callbacks) llm.Block {
	var in struct {
		Steps string `json:"steps"`
		Query string `json:"query"`
	}
	_ = json.Unmarshal(call.Input, &in)
	s.mu.Lock()
	ev := s.recalled
	s.mu.Unlock()
	if ev == nil {
		return llm.TextResult(call.ID, "This conversation was not compacted, so there is no history to recall.", true)
	}
	if (in.Steps == "") == (in.Query == "") {
		return llm.TextResult(call.ID, "give exactly one of steps or query", true)
	}
	label := "recall " + in.Steps
	if in.Query != "" {
		label = fmt.Sprintf("recall %q", in.Query)
	}
	if cb.OnToolStart != nil {
		cb.OnToolStart(call.ID, label, agent.KindSearch)
	}
	var out string
	if in.Query != "" {
		out = compact.Search(ev, in.Query)
	} else {
		var err error
		if out, err = compact.Recall(ev, in.Steps); err != nil {
			return llm.TextResult(call.ID, err.Error(), true)
		}
	}
	if cb.OnToolResult != nil {
		cb.OnToolResult(call.ID, label, out, agent.KindSearch)
	}
	return llm.TextResult(call.ID, out, false)
}
