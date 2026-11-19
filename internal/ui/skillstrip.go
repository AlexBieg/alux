package ui

import (
	"fmt"
	"image/color"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/alexbieg/alux/internal/session"
	"github.com/alexbieg/alux/internal/skills"
	"github.com/charmbracelet/x/ansi"
)

var skillStateColor = map[skills.State]color.Color{
	skills.Done:       readyColor,
	skills.OutOfOrder: pendingColor,
	skills.Skipped:    mutedColor,
	skills.Running:    workingColor,
	skills.Waived:     pendingColor,
}

// nodeStyle is a node drawn in its state's colour, or the waived colour for a stage that holds a waiver.
func nodeStyle(n skills.NodeResult) lipgloss.Style {
	st := lipgloss.NewStyle()
	if n.Waived > 0 {
		return st.Foreground(skillStateColor[skills.Waived])
	}
	if c, ok := skillStateColor[n.State]; ok {
		st = st.Foreground(c)
	}
	return st
}

func finished(s skills.State) bool {
	return s == skills.Done || s == skills.OutOfOrder || s == skills.Waived
}

// unrolled is the path of each parallel foreach whose lanes are in nodes.
func unrolled(nodes []skills.NodeResult) map[string]bool {
	out := map[string]bool{}
	for _, n := range nodes {
		if n.Lane != "" {
			p, _, _ := strings.Cut(n.Name, "["+n.Lane+"].")
			out[p] = true
		}
	}
	return out
}

// laneTemplate is the unrolled foreach whose own copy of a stage n is, which its lanes stand in for.
func laneTemplate(n skills.NodeResult, foreach map[string]bool) (string, bool) {
	if n.Lane != "" {
		return "", false
	}
	for p := range foreach {
		if strings.HasPrefix(n.Name, p+".") {
			return p, true
		}
	}
	return "", false
}

// skillCount is the skill's stages done out of its stages, lane nodes left out so the totals hold as lanes come and go.
func skillCount(v *session.SkillView) (int, int) {
	foreach := unrolled(v.Nodes)
	state := map[string]skills.State{}
	for _, n := range v.Nodes {
		state[n.Name] = n.State
	}
	done, total := 0, 0
	for _, n := range v.Nodes {
		if n.Lane != "" {
			continue
		}
		total++
		s := n.State
		if p, ok := laneTemplate(n, foreach); ok {
			s = state[p]
		}
		if finished(s) {
			done++
		}
	}
	return done, total
}

func skillDone(v *session.SkillView) int {
	done, _ := skillCount(v)
	return done
}

// skillProgress is the skill's title with how far it has got, and each node's style by its state.
func skillProgress(v *session.SkillView) (string, []lipgloss.Style) {
	styles := make([]lipgloss.Style, len(v.Nodes))
	for i, n := range v.Nodes {
		styles[i] = nodeStyle(n)
	}
	done, total := skillCount(v)
	title := fmt.Sprintf("skill %s · %d of %d done", v.Name, done, total)
	if v.Complete {
		title += " · complete"
	}
	return title, styles
}

// chainRows is the nodes in order joined by arrows, each name whole on a row in its state's colour, and each lane
// of an unrolled foreach on rows of its own in place of the foreach's own stages.
func chainRows(v *session.SkillView, styles []lipgloss.Style, width int) []string {
	foreach := unrolled(v.Nodes)
	var lines []string
	var run []int
	lane := ""
	for i, n := range v.Nodes {
		if _, ok := laneTemplate(n, foreach); ok {
			continue
		}
		if n.Lane != lane && len(run) > 0 {
			lines = append(lines, chain(v.Nodes, run, styles, width)...)
			run = nil
		}
		run, lane = append(run, i), n.Lane
	}
	return append(lines, chain(v.Nodes, run, styles, width)...)
}

// chain is the nodes at idx joined by arrows, wrapped to width.
func chain(nodes []skills.NodeResult, idx []int, styles []lipgloss.Style, width int) []string {
	width = max(1, width)
	arrow := lipgloss.NewStyle().Foreground(mutedColor).Render(" " + skillGlyph)
	var lines []string
	var row strings.Builder
	rowW := 0
	for k, i := range idx {
		n := nodes[i]
		w := ansi.StringWidth(n.Name)
		if k < len(idx)-1 {
			w += 2
		}
		if rowW > 0 && rowW+1+w > width {
			lines = append(lines, row.String())
			row.Reset()
			rowW = 0
		}
		if rowW > 0 {
			row.WriteString(" ")
			rowW++
		}
		for _, part := range wrapPlain(n.Name, width) {
			if row.Len() > 0 && rowW+ansi.StringWidth(part) > width {
				lines = append(lines, row.String())
				row.Reset()
				rowW = 0
			}
			row.WriteString(styles[i].Render(part))
			rowW += ansi.StringWidth(part)
		}
		if k < len(idx)-1 {
			row.WriteString(arrow)
			rowW += 2
		}
	}
	return append(lines, row.String())
}
