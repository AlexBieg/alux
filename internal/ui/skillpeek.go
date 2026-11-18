package ui

import (
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// focusedSkill reports whether the running box's cursor is on the skill, and the box row its item starts on.
func (m *Model) focusedSkill() (int, bool) {
	t, at, ok := m.focusedTarget()
	return at, ok && t.skill && m.snap.Skill != nil
}

// skillPeekWidth is the columns the popup's diagram is laid out to: all of the main column the box leaves.
func (m *Model) skillPeekWidth() int {
	return panelInner(m.mainWidth() - 1)
}

// loadSkillPeek lays the running skill's diagram out for the popup while the cursor is on it.
func (m *Model) loadSkillPeek() tea.Cmd {
	if _, ok := m.focusedSkill(); !ok {
		return nil
	}
	if m.skillPeek == nil {
		m.skillPeek = &skillPane{}
	}
	return m.drawSkill(m.skillPeek, m.skillPeekWidth(), true)
}

// loadPeek starts whatever read or layout the popup for the item under the cursor waits on.
func (m *Model) loadPeek() tea.Cmd {
	return tea.Batch(m.loadSessionPeek(), m.loadSkillPeek())
}

// skillPeekRows is the skill's progress over its diagram, or over its steps in order when the diagram is taller than
// room, and the box width that holds them, never past most.
func (m *Model) skillPeekRows(width, most, room int) ([]string, int) {
	p := m.skillPeek
	if p == nil {
		p = &skillPane{view: m.snap.Skill}
	}
	title, styles := skillProgress(m.snap.Skill)
	rows := append(styledWrap(title, lipgloss.NewStyle().Foreground(skillColor(m.snap.Skill)).Bold(true), width), "")
	body := skillRows(p, width)
	if p.drawn && len(rows)+len(body) > room {
		width = min(width, panelInner(sessionPeekWide))
		rows = append(styledWrap(title, lipgloss.NewStyle().Foreground(skillColor(m.snap.Skill)).Bold(true), width), "")
		body = chainRows(m.snap.Skill, styles, width)
	}
	inner := 0
	for _, r := range append(rows, body...) {
		inner = max(inner, ansi.StringWidth(r))
	}
	for i, r := range body {
		body[i] = ansi.Truncate(r, width, "")
	}
	return append(rows, body...), min(most, inner+4)
}
