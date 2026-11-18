package ui

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/alexbieg/alux/internal/procs"
	"github.com/charmbracelet/x/ansi"
)

const procPeekWide = 80

// focusedProc is the background command the running box's cursor is on and the box row its item starts on.
func (m *Model) focusedProc() (procs.Info, int, bool) {
	t, at, ok := m.focusedTarget()
	if !ok || t.call == "" {
		return procs.Info{}, 0, false
	}
	for _, p := range m.rowProcs() {
		if p.Call == t.call {
			return p, at, true
		}
	}
	return procs.Info{}, 0, false
}

// procPeekRows is the whole command and how long it has run over the newest of its output that fits in room rows.
func procPeekRows(p procs.Info, width, room int) []string {
	head := styledWrap(p.Command, lipgloss.NewStyle().Foreground(procTone(p)).Bold(true), width)
	kind := "background"
	if p.Poll {
		kind = "poll"
	}
	head = append(head, styledWrap(kind+" · running "+tileAge(p.Elapsed), dimStyle, width)...)
	var body []string
	for _, line := range strings.Split(strings.TrimRight(ansi.Strip(p.Tail), "\n"), "\n") {
		body = append(body, styledWrap(line, plainStyle, width)...)
	}
	if strings.TrimSpace(p.Tail) == "" {
		body = styledWrap("no output yet", dimStyle, width)
	}
	if keep := max(0, room-len(head)-1); len(body) > keep {
		body = body[len(body)-keep:]
	}
	return append(append(head, ""), body...)
}
