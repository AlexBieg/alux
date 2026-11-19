package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	harness "github.com/alexbieg/alux/internal/session"
)

func init() {
	registry["handoff"] = func(s *session) (string, error) {
		b, err := os.ReadFile(s.handoffPath())
		return string(b), err
	}
	viewNames = append(viewNames, "handoff")
}

func (s *session) handoffPath() string { return filepath.Join(s.root, "handoffs", s.tag+".txt") }

// handoffMessages is the history before the cut followed by the harness's /handoff prompt.
func handoffMessages(steps []step) ([]message, []block) {
	msgs, tools := conversation(steps)
	ask := block{"type": "text", "text": harness.HandoffPrompt}
	if n := len(msgs); n > 0 && msgs[n-1].Role == "user" {
		msgs[n-1].Content = append(msgs[n-1].Content, ask)
	} else {
		msgs = append(msgs, message{"user", []block{ask}})
	}
	return msgs, tools
}

// writeHandoff asks the main model for the /handoff note at the cut; the transcript pointer the harness appends is left off.
func writeHandoff(key string, steps []step) (string, int, int, error) {
	msgs, tools := handoffMessages(steps)
	params := map[string]any{
		"model": model, "max_tokens": 16000, "system": qaSystemNote, "messages": msgs,
	}
	if len(tools) > 0 {
		params["tools"] = tools
		params["tool_choice"] = map[string]any{"type": "none"}
	}
	raw, err := post(key, "/v1/messages", params)
	if err != nil {
		return "", 0, 0, err
	}
	var r struct {
		StopReason string `json:"stop_reason"`
		Content    []struct{ Type, Text string }
		Usage      struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		}
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return "", 0, 0, err
	}
	var text strings.Builder
	for _, c := range r.Content {
		if c.Type == "text" {
			text.WriteString(c.Text)
		}
	}
	note := strings.TrimSpace(text.String())
	if r.StopReason != "end_turn" || note == "" {
		return "", r.Usage.InputTokens, r.Usage.OutputTokens, fmt.Errorf("no handoff note, stop_reason %q", r.StopReason)
	}
	return note, r.Usage.InputTokens, r.Usage.OutputTokens, nil
}
