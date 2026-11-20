package session

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/alexbieg/alux/internal/agent"
	"github.com/alexbieg/alux/internal/events"
	"github.com/alexbieg/alux/internal/mockapi"
	"github.com/anthropics/anthropic-sdk-go"
)

func TestATurnWritesItsToolCallAndRequestsToTheEventsLog(t *testing.T) {
	s, _ := newTestSession(t,
		mockapi.Turn{Tools: []mockapi.ToolUse{{ID: "t1", Name: "probe", Input: map[string]any{}}},
			Usage: mockapi.Usage{InputTokens: 7, CacheRead: 11, OutputTokens: 13}},
		mockapi.Turn{Text: "probed"},
	)
	s.agent.Handlers["probe"] = func(_ context.Context, call agent.Call, cb agent.Callbacks) anthropic.ContentBlockParamUnion {
		cb.OnToolStart(call.ID, "probe", agent.KindBash)
		time.Sleep(30 * time.Millisecond)
		return anthropic.NewToolResultBlock(call.ID, "done", false)
	}
	s.Events = events.New(t.TempDir(), "sess1")

	s.Submit("go")
	settled(t, s, "probed")

	f, err := os.Open(s.Events.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var tools, requests []events.Event
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var e events.Event
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		switch e.Kind {
		case events.KindTool:
			tools = append(tools, e)
		case events.KindRequest:
			requests = append(requests, e)
		}
	}
	if len(tools) != 1 || tools[0].Tool != "probe" || tools[0].Failed || tools[0].DurationMS < 30 ||
		tools[0].Agent != events.Main || tools[0].Turn != 1 || tools[0].Session != "sess1" {
		t.Errorf("tool events %+v, want one probe call of at least 30ms from the main agent's first turn", tools)
	}
	if len(requests) != 2 {
		t.Fatalf("request events %+v, want one per model request", requests)
	}
	if first := requests[0]; first.Model != "mock" || first.InputTokens != 7 || first.CacheReadTokens != 11 ||
		first.OutputTokens != 13 || first.StopReason != "tool_use" {
		t.Errorf("first request %+v, want mock's reported 7 uncached, 11 cache-read and 13 output tokens", first)
	}
}
