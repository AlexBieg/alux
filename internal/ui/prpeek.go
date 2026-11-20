package ui

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/alexbieg/alux/internal/prs"
)

const prPeekWide = 56

// focusedTarget is where the running box's cursor is and the box row its item starts on.
func (m *Model) focusedTarget() (sideTarget, int, bool) {
	if !m.sideFocused() {
		return sideTarget{}, 0, false
	}
	_, targets := m.sidebar()
	stops := sideStops(targets)
	i := m.focusedStop(stops)
	if i < 0 {
		return sideTarget{}, 0, false
	}
	return stops[i].target, stops[i].first, true
}

// focusedPR is the PR the running box's cursor is on and the box row its item starts on.
func (m *Model) focusedPR() (prs.Item, int, bool) {
	t, at, ok := m.focusedTarget()
	if !ok || t.url == "" {
		return prs.Item{}, 0, false
	}
	for _, r := range m.sideItems().myPRs {
		if r.item.URL == t.url {
			return r.item, at, true
		}
	}
	return prs.Item{}, 0, false
}

// pickedPR is the PR under the /prs picker's cursor.
func (m *Model) pickedPR() (prs.Item, bool) {
	p := m.picker
	if p == nil || p.offer != nil || p.cursor >= len(p.rows) {
		return prs.Item{}, false
	}
	r := p.rows[p.cursor]
	if r.ghost || r.item.Number == 0 {
		return prs.Item{}, false
	}
	return r.item, true
}

// prPeek is the detail box's rows: the whole title, where the PR is and how old, its status, and its review and CI chips.
func (m *Model) prPeek(it prs.Item, width int) []string {
	rows := styledWrap(it.Title, lipgloss.NewStyle().Bold(true), width)
	where := fmt.Sprintf("%s#%d", it.Repo, it.Number)
	if it.Head != "" && it.Base != "" {
		where += " · " + it.Head + " → " + it.Base
	}
	if !it.CreatedAt.IsZero() {
		where += " · " + tileAge(it.Age(m.now()))
	}
	rows = append(rows, styledWrap(where, dimStyle, width)...)
	if it.ChangedFiles > 0 {
		rows = append(rows, wrapChips([]chip{
			{fmt.Sprintf("+%d", it.Additions), lipgloss.NewStyle().Foreground(readyColor)},
			{fmt.Sprintf("−%d", it.Deletions), errorStyle},
			{plural(it.ChangedFiles, "file"), dimStyle},
		}, width)...)
	}
	if it.Status != "" {
		glyph, style := itemIcon(it)
		rows = append(rows, styledWrap(glyph+" "+string(it.Status), style, width)...)
	}
	rows = append(rows, wrapChips(prChips(&it.PR, ""), width)...)
	return append(rows, m.reviewRows(it.Reviews, width)...)
}

// reviewRows is each reviewer's latest verdict and how long ago it came, under a blank row.
func (m *Model) reviewRows(reviews []prs.Review, width int) []string {
	latest := prs.LatestReviews(reviews)
	if len(latest) == 0 {
		return nil
	}
	rows := []string{""}
	for _, r := range latest {
		glyph, style := " ", dimStyle
		switch r.State {
		case "APPROVED":
			glyph, style = "✓", lipgloss.NewStyle().Foreground(readyColor)
		case "CHANGES_REQUESTED":
			glyph, style = "✗", errorStyle
		}
		verdict := strings.ToLower(strings.ReplaceAll(r.State, "_", " "))
		rows = append(rows, hang(style.Render(glyph+" "), 2, r.Author+" "+verdict+" · "+tileAge(m.now().Sub(r.SubmittedAt)), plainStyle, width)...)
	}
	return rows
}

// overlayPeek draws the detail box for the PR under the picker's cursor, else for the item under the
// running box's cursor against the box's left edge, level with the cursor's row.
func (m *Model) overlayPeek(body string) string {
	right, top, room := m.mainWidth(), m.sidebarTop(), m.sidebarCap()
	var rows []string
	var row, w int
	if it, ok := m.pickedPR(); ok {
		// Docked to the input box's left edge, bottom row just above the picker.
		w, row = min(prPeekWide, m.width-2), room
		right = w + 1
		rows = m.prPeek(it, panelInner(w))
	} else if it, at, ok := m.focusedPR(); ok {
		w, row = min(prPeekWide, right-1), at
		rows = m.prPeek(it, panelInner(w))
	} else if s, at, ok := m.focusedSession(); ok {
		w, row = min(sessionPeekWide, right-1), at
		rows = m.sessionPeekRows(s, panelInner(w), room*2/3-2)
	} else if run, at, ok := m.focusedRun(); ok {
		w, row = min(agentPeekWide, right-1), at
		rows = m.agentPeekRows(run, panelInner(w), room*2/3-2)
	} else if p, at, ok := m.focusedProc(); ok {
		w, row = min(procPeekWide, right-1), at
		rows = procPeekRows(p, panelInner(w), room*2/3-2)
	} else if run, at, ok := m.focusedLand(); ok {
		w, row = min(agentPeekWide, right-1), at
		rows = m.landPeekRows(run, panelInner(w))
	} else if at, ok := m.focusedSkill(); ok {
		row = at
		rows, w = m.skillPeekRows(m.skillPeekWidth(), right-1, room-2)
	}
	if rows == nil || w < 12 {
		return body
	}
	rows = clip(rows, room-2)
	box := framed("", rows, w, 1, lipgloss.NewStyle().Foreground(userColor))
	y := max(top, min(top+1+row, top+room-len(box)))
	return lipgloss.NewCompositor(
		lipgloss.NewLayer(body),
		lipgloss.NewLayer(lipgloss.JoinVertical(lipgloss.Left, box...)).X(right-w).Y(y).Z(2),
	).Render()
}
