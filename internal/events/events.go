// Package events writes a per-session usage log, one JSON line per event, for querying with DuckDB.
// It records counts, timings and token usage only, never tool inputs, outputs, prompts or model text.
package events

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/alexbieg/alux/internal/agent"
	"github.com/alexbieg/alux/internal/paths"
	"github.com/anthropics/anthropic-sdk-go"
)

// Event kinds.
const (
	KindTool         = "tool"
	KindRequest      = "request"
	KindHold         = "hold"
	KindRules        = "rules"
	KindSessionStart = "session_start"
	KindSessionEnd   = "session_end"
)

// Main is the agent name of the main session.
const Main = "main"

type Event struct {
	Time             time.Time         `json:"time"`
	Session          string            `json:"session"`
	Agent            string            `json:"agent,omitempty"`
	Run              string            `json:"run,omitempty"`
	Turn             int               `json:"turn,omitempty"`
	Kind             string            `json:"kind"`
	Tool             string            `json:"tool,omitempty"`
	Failed           bool              `json:"failed,omitempty"`
	DurationMS       int64             `json:"duration_ms,omitempty"`
	Model            string            `json:"model,omitempty"`
	InputTokens      *int64            `json:"input_tokens,omitempty"`
	CacheReadTokens  *int64            `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens *int64            `json:"cache_write_tokens,omitempty"`
	OutputTokens     *int64            `json:"output_tokens,omitempty"`
	StopReason       string            `json:"stop_reason,omitempty"`
	Error            string            `json:"error,omitempty"`
	LatencyMS        int64             `json:"latency_ms,omitempty"`
	Rules            []agent.FiredRule `json:"rules,omitempty"`
}

// Who is the agent whose callbacks an event came through.
type Who struct {
	Agent string
	Run   string
	Turn  int
}

// Log appends one session's events to its file, shared by every agent in the process; nil records nothing.
type Log struct {
	session string
	path    string
	mu      sync.Mutex
}

func DefaultDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, paths.State, "events")
}

func New(dir, session string) *Log {
	if dir == "" || session == "" {
		return nil
	}
	return &Log{session: session, path: filepath.Join(dir, filepath.Base(session)+".jsonl")}
}

// Path is the log file; "" for a nil log.
func (l *Log) Path() string {
	if l == nil {
		return ""
	}
	return l.path
}

func (l *Log) Start() { l.add(Event{Agent: Main, Kind: KindSessionStart}) }

func (l *Log) End() { l.add(Event{Agent: Main, Kind: KindSessionEnd}) }

// add drops write failures, so logging never fails a turn.
func (l *Log) add(e Event) {
	if l == nil {
		return
	}
	e.Time, e.Session = time.Now(), l.session
	line, err := json.Marshal(e)
	if err != nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if os.MkdirAll(filepath.Dir(l.path), 0o700) != nil {
		return
	}
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(line, '\n'))
}

func (l *Log) as(who Who, e Event) {
	e.Agent, e.Run, e.Turn = who.Agent, who.Run, who.Turn
	l.add(e)
}

// Request records one model request made outside any agent's callbacks.
func (l *Log) Request(name string, r agent.Request) { l.as(Who{Agent: name}, requestEvent(r)) }

// requestEvent sets all four token fields, zeros included, which only request events carry.
func requestEvent(r agent.Request) Event {
	u := r.Usage
	input := u.Prompt - u.CacheRead - u.CacheWrite
	return Event{Kind: KindRequest, Model: r.Model, InputTokens: &input, CacheReadTokens: &u.CacheRead,
		CacheWriteTokens: &u.CacheWrite, OutputTokens: &u.Output, StopReason: r.StopReason, Error: r.Err,
		LatencyMS: r.Latency.Milliseconds()}
}

// Watch wraps cb so every tool call, model request, hold and shown rule reaches the log.
func (l *Log) Watch(cb *agent.Callbacks, who Who) {
	if l == nil {
		return
	}
	var mu sync.Mutex
	started := map[string]time.Time{}
	onStart, onCall, onRequest, onHold, onRules := cb.OnToolStart, cb.OnCall, cb.OnRequest, cb.OnHold, cb.OnRules
	cb.OnToolStart = func(id, label string, kind agent.ToolKind) {
		mu.Lock()
		if _, seen := started[id]; !seen {
			started[id] = time.Now()
		}
		mu.Unlock()
		if onStart != nil {
			onStart(id, label, kind)
		}
	}
	cb.OnCall = func(call agent.Call, res anthropic.ContentBlockParamUnion) {
		mu.Lock()
		at, ok := started[call.ID]
		delete(started, call.ID)
		mu.Unlock()
		e := Event{Kind: KindTool, Tool: call.Name, Failed: res.OfToolResult != nil && res.OfToolResult.IsError.Or(false)}
		if ok {
			e.DurationMS = time.Since(at).Milliseconds()
		}
		l.as(who, e)
		if onCall != nil {
			onCall(call, res)
		}
	}
	cb.OnRequest = func(r agent.Request) {
		l.as(who, requestEvent(r))
		if onRequest != nil {
			onRequest(r)
		}
	}
	cb.OnHold = func(call agent.Call, rules []agent.FiredRule) {
		l.as(who, Event{Kind: KindHold, Tool: call.Name, Rules: rules})
		if onHold != nil {
			onHold(call, rules)
		}
	}
	cb.OnRules = func(rules []agent.FiredRule) {
		l.as(who, Event{Kind: KindRules, Rules: rules})
		if onRules != nil {
			onRules(rules)
		}
	}
}
