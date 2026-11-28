// Package mockapi serves a local stand-in for the Anthropic Messages API, so turns can be driven
// end to end without an API key. Point the client at it with ANTHROPIC_BASE_URL.
//
// It validates no request shapes. That is a real limitation worth remembering: a new tool type or
// a new request parameter has to be confirmed against the real API once, because this will
// happily accept a request the server would reject.
package mockapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// Turn is one scripted reply. Blocks are emitted in the order thinking, redacted thinking, server
// tools, text, tools.
type Turn struct {
	Thinking string
	// RedactedThinking is a redacted_thinking block's data; empty emits none.
	RedactedThinking string
	ServerTools      []ServerToolUse
	Text             string
	Tools            []ToolUse
	// PauseMidThinking holds the stream open partway through the thinking block. Pausing after
	// the block closes is too late to observe anything streaming, because the UI has already
	// collapsed it.
	PauseMidThinking time.Duration
	// Status, when non-zero, fails the request instead of streaming.
	Status int
	// Usage is what this reply claims to have consumed; zero fields take the defaults below.
	Usage Usage
	// Stop overrides the stop reason, which otherwise follows from whether Tools is empty.
	Stop string
	// Model, when set, is the model the reply names in place of "mock"; pointing at "" names none.
	Model *string
}

func (t Turn) model() string {
	if t.Model != nil {
		return *t.Model
	}
	return "mock"
}

// ServerToolUse is a server_tool_use block, followed by its tool_search_tool_result unless Unanswered.
type ServerToolUse struct {
	ID    string
	Name  string
	Input any
	// References are the tool names the search result returns.
	References []string
	Unanswered bool
}

func (u ServerToolUse) result() map[string]any {
	refs := []any{}
	for _, name := range u.References {
		refs = append(refs, map[string]any{"type": "tool_reference", "tool_name": name})
	}
	return map[string]any{
		"type": "tool_search_tool_result", "tool_use_id": u.ID,
		"content": map[string]any{"type": "tool_search_tool_search_result", "tool_references": refs},
	}
}

func inputOf(v any) any {
	if v == nil {
		return map[string]any{}
	}
	return v
}

func (t Turn) stop() string {
	switch {
	case t.Stop != "":
		return t.Stop
	case len(t.Tools) > 0:
		return "tool_use"
	}
	return "end_turn"
}

// Usage scripts a reply's token counts. CacheRead is separate because the API reports cached
// prompt tokens in their own field.
type Usage struct {
	InputTokens  int64
	CacheRead    int64
	CacheWrite   int64
	OutputTokens int64
}

const (
	defaultInputTokens  = 1
	defaultOutputTokens = 5
)

// usage fills in the defaults for whatever the turn left at zero.
func (u Usage) usage() map[string]any {
	input, output := u.InputTokens, u.OutputTokens
	if input == 0 && u.CacheRead == 0 && u.CacheWrite == 0 {
		input = defaultInputTokens
	}
	if output == 0 {
		output = defaultOutputTokens
	}
	return map[string]any{
		"input_tokens":                input,
		"cache_read_input_tokens":     u.CacheRead,
		"cache_creation_input_tokens": u.CacheWrite,
		"output_tokens":               output,
	}
}

type ToolUse struct {
	ID    string
	Name  string
	Input any
}

// Server is a scripted Messages API. Turns are consumed in order; the last one repeats.
type Server struct {
	*httptest.Server

	mu       sync.Mutex
	turns    []Turn
	at       int
	Requests []json.RawMessage
	headers  []http.Header
	captured []Captured

	// Models maps each model id the Models API knows to its input window; any other id is a 404. Set before use.
	Models map[string]int64
}

func New(turns ...Turn) *Server {
	s := &Server{turns: turns}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/messages", s.handle)
	mux.HandleFunc("/v1/messages/count_tokens", s.countTokens)
	mux.HandleFunc("/v1/models/{id}", s.model)
	s.Server = httptest.NewServer(mux)
	return s
}

func (s *Server) model(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	window, ok := s.Models[id]
	if !ok {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "error", "error": map[string]any{"type": "not_found_error", "message": "model: " + id}})
		return
	}
	writeJSON(w, map[string]any{"type": "model", "id": id, "display_name": id, "created_at": "2025-01-01T00:00:00Z", "max_input_tokens": window})
}

// countTokens bills one token per four bytes of request body. The absolute number is meaningless;
// what a caller can rely on is that adding content to a request raises it, which is what makes a
// breakdown built from differences testable without the network.
func (s *Server) countTokens(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	s.record(r, body)
	s.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"input_tokens": len(body) / 4})
}

// Next returns the turn for this request and records the body and headers, so a test can assert
// what history was sent back — where the extended-thinking replay rules bite — and which betas
// the request opted into.
func (s *Server) next(r *http.Request, body json.RawMessage) Turn {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.record(r, body)
	if len(s.turns) == 0 {
		return Turn{Text: "ok"}
	}
	t := s.turns[min(s.at, len(s.turns)-1)]
	s.at++
	return t
}

// Captured is one request as it arrived: its path and query, its anthropic-beta values, and its body byte for byte.
type Captured struct {
	Path string
	Beta []string
	Body []byte
}

// record is called with mu held.
func (s *Server) record(r *http.Request, body []byte) {
	header := r.Header.Clone()
	s.Requests = append(s.Requests, body)
	s.headers = append(s.headers, header)
	s.captured = append(s.captured, Captured{Path: r.URL.RequestURI(), Beta: header.Values("anthropic-beta"), Body: body})
}

// Captured returns every request so far, in arrival order.
func (s *Server) Captured() []Captured {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Captured(nil), s.captured...)
}

// Render lays requests out as a golden file: per request its path, each anthropic-beta value, then the raw body.
func Render(reqs []Captured) []byte {
	var b bytes.Buffer
	for i, r := range reqs {
		fmt.Fprintf(&b, "### request %d\npath: %s\n", i+1, r.Path)
		for _, beta := range r.Beta {
			fmt.Fprintf(&b, "anthropic-beta: %s\n", beta)
		}
		b.WriteString("body:\n")
		b.Write(r.Body)
		b.WriteString("\n\n")
	}
	return b.Bytes()
}

// CheckGolden fails t unless got equals the file at path; with update it rewrites the file instead.
func CheckGolden(t testing.TB, path string, got []byte, update bool) {
	t.Helper()
	if update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v; regenerate with -update", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs from what was captured; got:\n%s", path, got)
	}
}

// RequestCount is how many times the model was called.
func (s *Server) RequestCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.Requests)
}

// LastRequest returns the most recent request body decoded into a generic map.
func (s *Server) LastRequest() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.Requests) == 0 {
		return nil
	}
	var out map[string]any
	_ = json.Unmarshal(s.Requests[len(s.Requests)-1], &out)
	return out
}

// LastHeaderValues returns every value the most recent request sent for a header, which for
// anthropic-beta is one entry per opted-in feature.
func (s *Server) LastHeaderValues(name string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.headers) == 0 {
		return nil
	}
	return s.headers[len(s.headers)-1].Values(name)
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	turn := s.next(r, body)

	if turn.Status != 0 {
		w.WriteHeader(turn.Status)
		_, _ = fmt.Fprintf(w, `{"type":"error","error":{"type":"api_error","message":"mock failure"}}`)
		return
	}

	// The coding loop streams; some one-shot callers do not. Which one a caller wants is in the
	// request, so both are served rather than making the caller adapt to the mock.
	var envelope struct {
		Stream bool `json:"stream"`
	}
	_ = json.Unmarshal(body, &envelope)
	if !envelope.Stream {
		writeJSON(w, message(turn))
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)

	send := func(event string, payload any) {
		data, _ := json.Marshal(payload)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
		if flusher != nil {
			flusher.Flush()
		}
	}

	send("message_start", map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id": "msg_mock", "type": "message", "role": "assistant", "model": turn.model(),
			"content": []any{}, "stop_reason": nil, "stop_sequence": nil,
			// Prompt tokens arrive here; message_delta below corrects the output count, as the
			// real API does.
			"usage": turn.Usage.usage(),
		},
	})

	index := 0
	block := func(start any, deltas []any) {
		send("content_block_start", merge(start, map[string]any{"type": "content_block_start", "index": index}))
		for _, d := range deltas {
			send("content_block_delta", merge(d, map[string]any{"type": "content_block_delta", "index": index}))
		}
		send("content_block_stop", map[string]any{"type": "content_block_stop", "index": index})
		index++
	}

	if turn.Thinking != "" {
		send("content_block_start", map[string]any{
			"type": "content_block_start", "index": index,
			"content_block": map[string]any{"type": "thinking", "thinking": "", "signature": ""},
		})
		half := len(turn.Thinking) / 2
		for _, part := range []string{turn.Thinking[:half], turn.Thinking[half:]} {
			send("content_block_delta", map[string]any{
				"type": "content_block_delta", "index": index,
				"delta": map[string]any{"type": "thinking_delta", "thinking": part},
			})
			if turn.PauseMidThinking > 0 {
				time.Sleep(turn.PauseMidThinking)
				turn.PauseMidThinking = 0
			}
		}
		send("content_block_delta", map[string]any{
			"type": "content_block_delta", "index": index,
			"delta": map[string]any{"type": "signature_delta", "signature": "mock-signature"},
		})
		send("content_block_stop", map[string]any{"type": "content_block_stop", "index": index})
		index++
	}

	if turn.RedactedThinking != "" {
		block(map[string]any{"content_block": map[string]any{"type": "redacted_thinking", "data": turn.RedactedThinking}}, nil)
	}

	for _, use := range turn.ServerTools {
		input, _ := json.Marshal(inputOf(use.Input))
		block(
			map[string]any{"content_block": map[string]any{
				"type": "server_tool_use", "id": use.ID, "name": use.Name, "input": map[string]any{},
			}},
			[]any{map[string]any{"delta": map[string]any{"type": "input_json_delta", "partial_json": string(input)}}},
		)
		if !use.Unanswered {
			block(map[string]any{"content_block": use.result()}, nil)
		}
	}

	if turn.Text != "" {
		block(
			map[string]any{"content_block": map[string]any{"type": "text", "text": ""}},
			[]any{map[string]any{"delta": map[string]any{"type": "text_delta", "text": turn.Text}}},
		)
	}

	for _, tool := range turn.Tools {
		input, _ := json.Marshal(tool.Input)
		block(
			map[string]any{"content_block": map[string]any{
				"type": "tool_use", "id": tool.ID, "name": tool.Name, "input": map[string]any{},
			}},
			[]any{map[string]any{"delta": map[string]any{"type": "input_json_delta", "partial_json": string(input)}}},
		)
	}

	send("message_delta", map[string]any{
		"type":  "message_delta",
		"delta": map[string]any{"stop_reason": turn.stop(), "stop_sequence": nil},
		"usage": map[string]any{"output_tokens": turn.Usage.usage()["output_tokens"]},
	})
	send("message_stop", map[string]any{"type": "message_stop"})
}

func merge(a any, b map[string]any) map[string]any {
	out := map[string]any{}
	if m, ok := a.(map[string]any); ok {
		for k, v := range m {
			out[k] = v
		}
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

// message builds the non-streaming form of a scripted turn.
func message(turn Turn) map[string]any {
	content := []any{}
	if turn.Thinking != "" {
		content = append(content, map[string]any{
			"type": "thinking", "thinking": turn.Thinking, "signature": "mock-signature",
		})
	}
	if turn.RedactedThinking != "" {
		content = append(content, map[string]any{"type": "redacted_thinking", "data": turn.RedactedThinking})
	}
	for _, use := range turn.ServerTools {
		content = append(content, map[string]any{
			"type": "server_tool_use", "id": use.ID, "name": use.Name, "input": inputOf(use.Input),
		})
		if !use.Unanswered {
			content = append(content, use.result())
		}
	}
	if turn.Text != "" {
		content = append(content, map[string]any{"type": "text", "text": turn.Text})
	}
	for _, tool := range turn.Tools {
		input := tool.Input
		if input == nil {
			input = map[string]any{}
		}
		content = append(content, map[string]any{
			"type": "tool_use", "id": tool.ID, "name": tool.Name, "input": input,
		})
	}
	return map[string]any{
		"id": "msg_mock", "type": "message", "role": "assistant", "model": turn.model(),
		"content": content, "stop_reason": turn.stop(), "stop_sequence": nil,
		"usage": turn.Usage.usage(),
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
