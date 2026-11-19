package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	writerModel  = "claude-sonnet-5-5"
	answerModel  = "claude-opus-5-5"
	judgeModel   = "claude-sonnet-5-5"
	outputCap    = 3000 // chars of each tool output shown to the question writer
	tokenFudge   = 1.6  // billed tokens per chars/4 on transcript text, from the compaction run
	charsPerTok  = 4
	horizon      = 150 // steps after the cut searched for identifiers the agent reuses
	qaSystemNote = "You are a coding agent running in the user's terminal."
	judgeSystem  = "You grade answers strictly. Reply with JSON only."
	writerSystem = "You write evaluation questions. Reply with JSON only."
)

var apiBase = "https://api.anthropic.com"

var categories = []string{"goal", "decision", "instruction", "tried_and_dropped", "current_state", "next_step", "identifier", "identifier"}

type question struct {
	Category string `json:"category"`
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

func render(steps []step, from, to int) string {
	var b strings.Builder
	for i := from; i < to; i++ {
		e := steps[i].ev
		switch e.Kind {
		case "user":
			fmt.Fprintf(&b, "[%d] USER: %s\n", i, e.Text)
		case "text":
			fmt.Fprintf(&b, "[%d] ASSISTANT: %s\n", i, e.Text)
		case "tool":
			out := e.Output
			if len(out) > outputCap {
				out = out[:outputCap] + "…[cut]"
			}
			fmt.Fprintf(&b, "[%d] TOOL %s %s\n%s\n", i, e.Name, e.Input, out)
		}
	}
	return b.String()
}

func post(key, path string, params map[string]any) ([]byte, error) {
	body, _ := json.Marshal(params)
	req, _ := http.NewRequest("POST", apiBase+path, bytes.NewReader(body))
	req.Header.Set("x-api-key", key)
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("content-type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("%d: %.400s", resp.StatusCode, raw)
	}
	return raw, nil
}

// call sends one user message and returns the reply text and billed input/output tokens; extra adds request fields.
func call(key, model, system, user string, maxTokens int, extra map[string]any) (string, int, int, error) {
	params := map[string]any{
		"model": model, "max_tokens": maxTokens, "system": system,
		"messages": []map[string]any{{"role": "user", "content": user}},
	}
	for k, v := range extra {
		params[k] = v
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
	if strings.TrimSpace(text.String()) == "" {
		return "", r.Usage.InputTokens, r.Usage.OutputTokens, fmt.Errorf("empty reply, stop_reason %q", r.StopReason)
	}
	return text.String(), r.Usage.InputTokens, r.Usage.OutputTokens, nil
}

func countTokens(key, text string) (int, error) {
	raw, err := post(key, "/v1/messages/count_tokens", map[string]any{
		"model":    answerModel,
		"messages": []map[string]any{{"role": "user", "content": text}},
	})
	if err != nil {
		return 0, err
	}
	var r struct {
		InputTokens int `json:"input_tokens"`
	}
	return r.InputTokens, json.Unmarshal(raw, &r)
}

func nonEmpty(s string) error {
	if strings.TrimSpace(s) == "" {
		return fmt.Errorf("empty")
	}
	return nil
}

// jsonField accepts a reply whose JSON object has field as a non-empty list.
func jsonField(field string) func(string) error {
	return func(s string) error {
		var m map[string]json.RawMessage
		if err := jsonPart(s, &m); err != nil {
			return err
		}
		var list []json.RawMessage
		if json.Unmarshal(m[field], &list) != nil || len(list) == 0 {
			return fmt.Errorf("reply has no %q list", field)
		}
		return nil
	}
}

// jsonPart decodes the outermost {...} in a model reply into v.
func jsonPart(s string, v any) error {
	i, j := strings.Index(s, "{"), strings.LastIndex(s, "}")
	if i < 0 || j < i {
		return fmt.Errorf("no JSON object in reply: %.200q", s)
	}
	return json.Unmarshal([]byte(s[i:j+1]), v)
}

// cached returns the file's contents when valid accepts them, else runs make and saves its result only if valid accepts it.
func cached(path string, valid func(string) error, make func() (string, error)) (string, error) {
	if b, err := os.ReadFile(path); err == nil && valid(string(b)) == nil {
		return string(b), nil
	}
	s, err := make()
	if err != nil {
		return "", err
	}
	if err := valid(s); err != nil {
		return "", fmt.Errorf("reply not saved: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	return s, os.WriteFile(path, []byte(s), 0o644)
}

// The writer sees only the compacted half, so no reference answer can describe work done after the cut.
// The steps after the cut contribute only a list of identifiers the agent went on to reuse.
func writerPrompt2(before string, reused []string) string {
	return fmt.Sprintf(`Below is the first part of a coding-agent session, up to the moment its history is compacted. The agent will continue from here with only a compacted version of this history.

Write exactly %d probe questions, one per category in this order: %s.
Every question must be about the state AS OF THE LAST STEP shown, answerable from this history alone. Ask what a teammate taking over at this exact moment would need: what the user asked for, what was decided and why, what the user instructed, what was tried and abandoned, what is done and what is unfinished right now, and what the next step is.
Reference answers must be specific and short: exact file paths, record ids, change ids, commands, decisions with their reasons, the user's own words for instructions.
For the two "identifier" questions, ask for an exact path or rec_ id; prefer ones from this list, which the agent reuses later: %s
Never mention step numbers, "the history" or "the transcript".

Reply with JSON only: {"questions":[{"category":"...","question":"...","answer":"..."}]}

=== SESSION SO FAR ===
%s`, len(categories), strings.Join(categories, ", "), strings.Join(reused, ", "), before)
}

func reusedIDs(steps []step, cut int) []string {
	out := reusedAll(steps, cut)
	return out[:min(15, len(out))]
}

// reusedAll lists the identifiers seen before the cut that the next horizon steps use, skipping ones too common to matter.
func reusedAll(steps []step, cut int) []string {
	freq := map[string]int{}
	for _, s := range steps {
		for t := range s.allIDs {
			freq[t]++
		}
	}
	set := map[string]bool{}
	for i := cut; i < min(len(steps), cut+horizon); i++ {
		for t := range steps[i].allIDs {
			if freq[t] > len(steps)/5 || set[t] {
				continue
			}
			for j := 0; j < cut; j++ {
				if steps[j].allIDs[t] {
					set[t] = true
					break
				}
			}
		}
	}
	var out []string
	for t := range set {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

func answerPrompt(context string, qs []question) string {
	var b strings.Builder
	b.WriteString("You are resuming a coding session. Earlier history was compacted; all you have of it is the context below.\n")
	b.WriteString("Answer each question from that context alone. If the context does not tell you, answer exactly \"unknown\" rather than guess.\n")
	b.WriteString("Reply with JSON only: {\"answers\":[\"...\", ...]} in question order.\n\n=== CONTEXT ===\n")
	b.WriteString(context)
	b.WriteString("\n=== QUESTIONS ===\n")
	for i, q := range qs {
		fmt.Fprintf(&b, "%d. %s\n", i+1, q.Question)
	}
	return b.String()
}

func judgePrompt(qs []question, answers []string) string {
	var b strings.Builder
	b.WriteString(`Grade each answer against its reference answer. Verdicts:
- correct: matches the reference on every point that matters (exact paths and ids must match exactly)
- partial: right in part, or right but missing a specific the reference has
- unknown: the answer says it does not know
- wrong: asserts something that contradicts or is absent from the reference
Reply with JSON only: {"verdicts":["correct"|"partial"|"unknown"|"wrong", ...]} in question order.

`)
	for i, q := range qs {
		a := ""
		if i < len(answers) {
			a = answers[i]
		}
		fmt.Fprintf(&b, "%d. Q: %s\n   Reference: %s\n   Answer: %s\n", i+1, q.Question, q.Answer, a)
	}
	return b.String()
}
