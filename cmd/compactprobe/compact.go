package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
)

const model = "claude-opus-5-5"

type block map[string]any

type message struct {
	Role    string  `json:"role"`
	Content []block `json:"content"`
}

// conversation rebuilds steps [0, cut) as Messages API turns; every tool call carries its result.
func conversation(steps []step) ([]message, []block) {
	var msgs []message
	push := func(role string, b block) {
		if n := len(msgs); n > 0 && msgs[n-1].Role == role {
			msgs[n-1].Content = append(msgs[n-1].Content, b)
			return
		}
		msgs = append(msgs, message{role, []block{b}})
	}
	tools := map[string]bool{}
	for i, s := range steps {
		e := s.ev
		switch e.Kind {
		case "user":
			push("user", block{"type": "text", "text": e.Text})
		case "text":
			push("assistant", block{"type": "text", "text": e.Text})
		case "tool":
			var in map[string]any
			if json.Unmarshal(e.Input, &in) != nil || in == nil {
				in = map[string]any{"raw": string(e.Input)}
			}
			id := fmt.Sprintf("toolu_%06d", i)
			tools[e.Name] = true
			push("assistant", block{"type": "tool_use", "id": id, "name": e.Name, "input": in})
			out := e.Output
			if out == "" {
				out = "(no output)"
			}
			push("user", block{"type": "tool_result", "tool_use_id": id, "content": out})
		}
	}
	if len(msgs) > 0 && msgs[0].Role != "user" {
		msgs = append([]message{{"user", []block{{"type": "text", "text": "(session start)"}}}}, msgs...)
	}
	var defs []block
	for name := range tools {
		defs = append(defs, block{"name": name, "description": "harness tool", "input_schema": block{"type": "object"}})
	}
	sort.Slice(defs, func(a, b int) bool { return defs[a]["name"].(string) < defs[b]["name"].(string) })
	return msgs, defs
}

func summarize(key string, msgs []message, tools []block) (string, int, int, error) {
	params := map[string]any{
		"model":      model,
		"max_tokens": 32000,
		"system":     "You are a coding agent running in the user's terminal.",
		"messages":   msgs,
		"compaction": map[string]any{"type": "summarize"},
	}
	if len(tools) > 0 {
		params["tools"] = tools
	}
	body, _ := json.Marshal(params)
	req, _ := http.NewRequest("POST", apiBase+"/v1/messages", bytes.NewReader(body))
	req.Header.Set("x-api-key", key)
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("anthropic-beta", "compact-2026-09-04")
	req.Header.Set("content-type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", 0, 0, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return "", 0, 0, fmt.Errorf("%d: %.400s", resp.StatusCode, raw)
	}
	var r struct {
		StopReason string `json:"stop_reason"`
		Content    []struct {
			Type    string `json:"type"`
			Content string `json:"content"`
		}
		Usage struct {
			Iterations []struct {
				InputTokens  int `json:"input_tokens"`
				OutputTokens int `json:"output_tokens"`
			}
		}
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return "", 0, 0, err
	}
	in, out := 0, 0
	for _, it := range r.Usage.Iterations {
		in += it.InputTokens
		out += it.OutputTokens
	}
	for _, c := range r.Content {
		if c.Type == "compaction" {
			return c.Content, in, out, nil
		}
	}
	return "", in, out, fmt.Errorf("no summary, stop_reason %s", r.StopReason)
}
