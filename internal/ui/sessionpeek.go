package ui

import (
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/alexbieg/alux/internal/registry"
	"github.com/alexbieg/alux/internal/subagent"
)

const sessionPeekWide = 80

// sessionPeek is the transcript of the session under the running box's cursor, read off the update goroutine.
type sessionPeek struct {
	pid int
	// activity is the session's registry stamp when events was read, so a read is redone only once it moves.
	activity int64
	read     bool
	loading  bool
	events   []subagent.TranscriptEvent
}

type sessionTranscriptMsg struct {
	pid      int
	activity int64
	events   []subagent.TranscriptEvent
}

func readSessionLog(path string) ([]subagent.TranscriptEvent, error) {
	return subagent.ReadTranscript(filepath.Dir(path), strings.TrimSuffix(filepath.Base(path), ".jsonl"))
}

// focusedSession is the other session the running box's cursor is on and the box row its item starts on.
func (m *Model) focusedSession() (registry.Info, int, bool) {
	if !m.sideFocused() {
		return registry.Info{}, 0, false
	}
	_, targets := m.sidebar()
	stops := sideStops(targets)
	i := m.focusedStop(stops)
	if i < 0 || stops[i].target.stop == 0 {
		return registry.Info{}, 0, false
	}
	it := m.sideItems()
	for _, s := range append(it.needSessions, it.sessions...) {
		if s.PID == stops[i].target.stop {
			return s, stops[i].first, true
		}
	}
	return registry.Info{}, 0, false
}

func sessionActivity(s registry.Info) int64 {
	if s.LastActivity > s.UpdatedAt {
		return s.LastActivity
	}
	return s.UpdatedAt
}

// loadSessionPeek reads the focused session's transcript when it has not been read or the session has moved since.
func (m *Model) loadSessionPeek() tea.Cmd {
	s, _, ok := m.focusedSession()
	if !ok || s.Transcript == "" || m.readSessionLog == nil {
		return nil
	}
	p := m.peek
	if p == nil || p.pid != s.PID {
		p = &sessionPeek{pid: s.PID}
		m.peek = p
	}
	if p.loading || p.read && p.activity == sessionActivity(s) {
		return nil
	}
	p.loading = true
	read, pid, path, activity := m.readSessionLog, s.PID, s.Transcript, sessionActivity(s)
	return func() tea.Msg {
		events, _ := read(path)
		return sessionTranscriptMsg{pid: pid, activity: activity, events: events}
	}
}

func (m *Model) onSessionTranscript(msg sessionTranscriptMsg) tea.Cmd {
	if p := m.peek; p != nil && p.pid == msg.pid {
		p.loading, p.read, p.activity, p.events = false, true, msg.activity, msg.events
	}
	return m.loadSessionPeek()
}

// sessionPeekRows is the session's name and topic over the newest of its transcript that fits in room rows.
func (m *Model) sessionPeekRows(s registry.Info, width, room int) []string {
	head := styledWrap(strings.Join(nonEmpty(s.Name, s.Topic), " · "), plainStyle.Bold(true), width)
	var body []string
	switch p := m.peek; {
	case s.Transcript == "":
		body = styledWrap("this session keeps no transcript", dimStyle, width)
	case p == nil || p.pid != s.PID || !p.read:
		body = styledWrap("reading the transcript…", dimStyle, width)
	case len(p.events) == 0:
		body = styledWrap("nothing said yet", dimStyle, width)
	default:
		var o owned
		items, _ := transcriptItems(p.events, sessionPeekIDBase)
		m.drawItems(&o, items, width)
		body = o.lines
	}
	if keep := max(0, room-len(head)-1); len(body) > keep {
		body = body[len(body)-keep:]
	}
	return append(append(head, ""), body...)
}

func nonEmpty(ss ...string) []string {
	var out []string
	for _, s := range ss {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}
