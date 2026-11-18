package ui

import (
	"charm.land/lipgloss/v2"
	"github.com/alexbieg/alux/internal/subagent"
)

const agentPeekWide = 72

// focusedRun is the agent run the running box's cursor is on and the box row its item starts on.
func (m *Model) focusedRun() (subagent.Run, int, bool) {
	t, at, ok := m.focusedTarget()
	if !ok || t.run == 0 || t.scroll {
		return subagent.Run{}, 0, false
	}
	run, found := m.findRun(t.run)
	return run, at, found
}

// agentPeekRows is the run's title, status and task over the newest of its trail that fits in room rows, then how it ended.
func (m *Model) agentPeekRows(run subagent.Run, width, room int) []string {
	tone := m.pillColor(run)
	head := styledWrap(tileTitle(run), lipgloss.NewStyle().Foreground(tone).Bold(true), width)
	status := runStatus(run)
	if run.Model != "" {
		status += " · " + run.Model
	}
	head = append(head, styledWrap(status, dimStyle, width)...)
	if run.Live() && run.Activity != "" {
		head = append(head, styledWrap(run.Activity, plainStyle, width)...)
	}
	if run.Task != "" {
		head = append(append(head, ""), styledWrap(run.Task, plainStyle, width)...)
	}
	var tail []string
	switch {
	case run.Err != "":
		tail = append([]string{"", runRule("error", width)}, styledWrap(run.Err, errorStyle, width)...)
	case run.Result != "":
		tail = append([]string{"", runRule("report", width)}, splitBlock(prose(run.Result, width))...)
	}
	trail := runTrail(run, width)
	if len(trail) > 0 {
		trail = append([]string{"", runRule("trail", width)}, trail...)
	}
	if keep := max(0, room-len(head)-len(tail)); len(trail) > keep {
		trail = trail[len(trail)-keep:]
		if keep > 0 {
			trail[0] = runRule("trail", width)
		}
	}
	return append(append(head, trail...), tail...)
}
