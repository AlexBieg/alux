//go:build cropdemo

package ui

import (
	"os"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/alexbieg/alux/internal/agent"
	"github.com/alexbieg/alux/internal/registry"
	"github.com/alexbieg/alux/internal/session"
	"github.com/alexbieg/alux/internal/subagent"
)

// CropDemo is the running box over a roster of runs from seed to ripe, with alux and his crops
// beneath it, as one frame of styled text.
func CropDemo() string {
	s := session.New(&agent.Agent{}, nil)
	s.Roster = subagent.NewRoster(nil)
	m := New(s)
	m.Init()
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 60})
	dir, _ := os.MkdirTemp("", "cropdemo")
	defer os.RemoveAll(dir)
	m.Registry = registry.New(dir, "alux", "/tmp/alux")
	m.Update(SessionsMsg{Sessions: []registry.Info{
		{PID: 101, Name: "alux", Topic: "sidebar crops", Session: "s1", State: registry.Working},
		{PID: 102, Name: "app", Topic: "checkout retries", Session: "s2", State: registry.Waiting},
		{PID: 103, Name: "dotfiles", Topic: "zsh startup time", Session: "s3", State: registry.Idle},
		{PID: 104, Name: "api", Topic: "rate limiter", Session: "s4", State: registry.Working},
	}})

	run := func(agent, name string, state subagent.State, age time.Duration) subagent.Run {
		r := subagent.Run{Agent: agent, Name: name, State: state, Step: 9, MaxSteps: 40, Started: time.Now().Add(-age)}
		if state == subagent.Done {
			r.Ended = time.Now()
		}
		return r
	}
	var done int
	for _, r := range []subagent.Run{
		run("research", "render pipeline", subagent.Running, 3*time.Minute),
		run("coder", "wrap long lines", subagent.Running, 2*time.Minute),
		run("verifier", "check sidebar", subagent.Running, 7*time.Second),
		run("research", "glyph survey", subagent.Running, 2*time.Second),
		run("research", "auth flow survey", subagent.Done, 3*time.Minute),
	} {
		id := s.Roster.AddForTest(r)
		if r.State == subagent.Done {
			done = id
		}
	}
	m.sidebarOpen = true
	m.Update(sessionChanged{})
	m.finished[done] = time.Now()
	m.poseTick = 3
	// After the last update, which publishes the session's own empty topic over this one.
	topic := "show off the crops"
	m.Registry.Publish(registry.Patch{Topic: &topic})

	box, _ := m.sidebar()
	top := lipgloss.Height(box)
	layers := []*lipgloss.Layer{
		lipgloss.NewLayer(box),
		lipgloss.NewLayer(strings.Join(m.aluxRows(), "\n")).X(m.alux.x).Y(top).Z(1),
	}
	layers = append(layers, m.fieldLayers(0, top+2)...)
	return lipgloss.NewCompositor(layers...).Render()
}
