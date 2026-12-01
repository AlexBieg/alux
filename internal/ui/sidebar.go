package ui

import (
	"cmp"
	"fmt"
	"image/color"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/alexbieg/alux/internal/agent"
	"github.com/alexbieg/alux/internal/procs"
	"github.com/alexbieg/alux/internal/registry"
	"github.com/alexbieg/alux/internal/session"
	"github.com/alexbieg/alux/internal/skills"
	"github.com/alexbieg/alux/internal/subagent"
	"github.com/charmbracelet/x/ansi"
)

const (
	sidebarRail      = 5
	sidebarWide      = 36
	sidebarMinScreen = 90
	sideCountMax     = 99
	sessionTitleRows = 3
	sideTitle        = "running"
	untitledSession  = "new session"
	tooNarrow        = "too narrow to open the running box; widen past 90 columns"
	nothingToOpen    = "nothing running to open"
	sideFocusHint    = "↑↓/jk move · enter opens · esc/q back"

	needGlyph    = "!"
	landGlyph    = "⇣"
	skillGlyph   = "▸"
	todoGlyph    = "≡"
	sessionGlyph = "◎"
	// A stacked PR I never opened, and the branch a stack sits on, drawn where a PR's status icon would be.
	stackGhostGlyph = "·"
	stackBaseGlyph  = "◆"
	// No lock glyph fits one cell outside Nerd Font private use, so a boxed square stands in.
	claimGlyph = "▣"
	// Drawn down every line of a session a TUI is attached to.
	attachedBar = "▎"
)

// sidebarWidth is the running box's columns: the rail unless it is open and the screen is wide enough.
func (m *Model) sidebarWidth() int {
	if m.sidebarOpen && m.width >= sidebarMinScreen {
		return sidebarWide
	}
	return sidebarRail
}

func (m *Model) sidebarDrawnOpen() bool {
	return m.sidebarWidth() == sidebarWide
}

// mainWidth is the left column the transcript, graph view and run view lay out to.
func (m *Model) mainWidth() int {
	return max(0, m.width-m.sidebarWidth())
}

// sidebarTop is the screen row the box starts on, directly under the top bar.
func (m *Model) sidebarTop() int {
	if bar := m.renderTopBar(); bar != "" {
		return lipgloss.Height(bar)
	}
	return 0
}

// sidebarCap is the rows between the top bar and the bottom section, which the box never passes.
func (m *Model) sidebarCap() int {
	return m.height - lipgloss.Height(m.renderBottom()) - m.sidebarTop()
}

// toggleSidebar flips what is drawn: an open box collapses, a rail opens unless the screen is too narrow.
func (m *Model) toggleSidebar() tea.Cmd {
	if m.sidebarDrawnOpen() {
		m.setSidebar(false)
		return nil
	}
	return m.openSidebar()
}

func (m *Model) openSidebar() tea.Cmd {
	if m.width < sidebarMinScreen {
		return m.Notify(tooNarrow)
	}
	m.setSidebar(true)
	return nil
}

func (m *Model) setSidebar(open bool) {
	m.sidebarOpen = open
	if !open {
		m.sideFocus.on = false
	}
	m.blocks = nil
	m.layout()
}

// sideFocus is the keyboard cursor on the running box; at tells apart two items that go to the same place.
type sideFocus struct {
	on     bool
	target sideTarget
	at     int
}

// sideStop is one item the cursor can rest on and the box rows it is drawn across.
type sideStop struct {
	target      sideTarget
	first, last int
}

// sideStops groups the box's rows into items, skipping headings, gaps and "+N more", which go nowhere.
func sideStops(targets []sideTarget) []sideStop {
	var out []sideStop
	for i, t := range targets {
		if t == (sideTarget{}) {
			continue
		}
		if n := len(out); n > 0 && out[n-1].target == t && out[n-1].last == i-1 {
			out[n-1].last = i
			continue
		}
		out = append(out, sideStop{target: t, first: i, last: i})
	}
	return out
}

func (m *Model) sideFocused() bool {
	return m.sideFocus.on && m.sidebarDrawnOpen() && !m.panelOpen()
}

// focusedStop is the item the cursor is on: the one it was put on, or the nearest place once that has left the box.
func (m *Model) focusedStop(stops []sideStop) int {
	if len(stops) == 0 {
		return -1
	}
	f := m.sideFocus
	if f.at < len(stops) && stops[f.at].target == f.target {
		return f.at
	}
	for i, s := range stops {
		if s.target == f.target {
			return i
		}
	}
	return min(f.at, len(stops)-1)
}

// focusSidebar opens the box over whatever view is up and puts the cursor on its first item, NEEDS YOU when there is one.
func (m *Model) focusSidebar() tea.Cmd {
	if m.width < sidebarMinScreen {
		return m.Notify(tooNarrow)
	}
	if m.panelOpen() {
		m.closePanel()
	}
	if !m.sidebarOpen {
		m.setSidebar(true)
	}
	_, targets := m.sidebar()
	stops := sideStops(targets)
	if len(stops) == 0 {
		return m.Notify(nothingToOpen)
	}
	m.sideFocus = sideFocus{on: true, target: stops[0].target}
	return nil
}

// onSideKey moves the cursor, wrapping at both ends, opens its item on enter, and hands the keys back on esc.
func (m *Model) onSideKey(key string) tea.Cmd {
	_, targets := m.sidebar()
	stops := sideStops(targets)
	i := m.focusedStop(stops)
	switch key {
	case "esc", "q", "super+e":
		m.sideFocus.on = false
	case "up", "k", "down", "j":
		if i < 0 {
			return nil
		}
		step := 1
		if key == "up" || key == "k" {
			step = -1
		}
		next := (i + step + len(stops)) % len(stops)
		m.sideFocus = sideFocus{on: true, target: stops[next].target, at: next}
	case "enter":
		if i >= 0 {
			return m.activate(stops[i].target)
		}
	case "x":
		if i >= 0 {
			return m.stopSessionKey(stops[i].target)
		}
	case "o":
		if i >= 0 && stops[i].target.url != "" {
			return m.activate(stops[i].target)
		}
	case "l", "c":
		if i < 0 || stops[i].target.url == "" {
			return nil
		}
		for _, r := range m.sideItems().myPRs {
			if r.item.URL != stops[i].target.url {
				continue
			}
			if key == "c" {
				m.claimPR(r.item)
				return nil
			}
			m.sideFocus.on = false
			m.askAboutPR(r.item)
			return nil
		}
	}
	return nil
}

// stopSessionKey arms on the first x and stops the row's session on a second x at the same row while the notice is up.
func (m *Model) stopSessionKey(t sideTarget) tea.Cmd {
	if t.stop == 0 || m.StopSession == nil {
		return nil
	}
	if m.stopArmed != t.stop || m.now().Sub(m.stopArmedAt) > noticeLife {
		m.stopArmed, m.stopArmedAt = t.stop, m.now()
		return m.Notify("x again to stop " + t.stopName)
	}
	m.stopArmed = 0
	stop, pid, name := m.StopSession, t.stop, t.stopName
	return func() tea.Msg {
		if err := stop(pid); err != nil {
			return NoticeMsg{Text: "not stopping " + name + ": " + err.Error()}
		}
		return NoticeMsg{Text: "stopped " + name}
	}
}

// sideTarget is where a click on one of the box's rows goes; the zero value goes nowhere.
type sideTarget struct {
	run        int
	call       string
	scroll     bool
	skill      bool
	workspaces bool
	url        string
	pid        int
	// stop is the session x stops from this row, named stopName in the prompt.
	stop     int
	stopName string
	// session is the id of the session a session or worker row stands for, whose claimed PRs the cursor tints.
	session string
}

type sideRow struct {
	lines []string
	// compact is the one-line form a crowded box falls back to, empty for a row that is one line already.
	compact string
	target  sideTarget
}

type sideGroup struct {
	head string
	rows []sideRow
	// fixed is a group that is never cut; the last tail rows of any group are never cut either.
	fixed bool
	tail  int
}

// sideItems is everything running, sorted into the box's groups; NEEDS YOU takes its items from the others.
type sideItems struct {
	needRuns []subagent.Run
	agents   []subagent.Run
	land     []subagent.Run
	procs    []procs.Info
	skill    *session.SkillView
	todos    []agent.TodoItem
	// own is this session, whose name titles the box; mine, its family tree from its topmost running ancestor, closes the SESSIONS list.
	own          *registry.Info
	mine         []registry.Info
	sessions     []registry.Info
	needSessions []registry.Info
	// nested is each child drawn under its parent's row.
	nested map[int]bool
	myPRs  []pickerRow
	// held is the session at the sidebar cursor, whose claimed PRs draw their claim glyph in heldColor.
	held string
}

// nestWorkers moves each child to just after its parent's row.
func (it *sideItems) nestWorkers() {
	it.nested = map[int]bool{}
	find := func(session string, not int, lists ...*[]registry.Info) (*[]registry.Info, int) {
		for _, list := range lists {
			if i := slices.IndexFunc(*list, func(s registry.Info) bool { return s.Session == session && s.PID != not }); i >= 0 {
				return list, i
			}
		}
		return nil, -1
	}
	for _, w := range slices.Clone(it.sessions) {
		if w.ParentSession == "" || it.nested[w.PID] {
			continue
		}
		if list, _ := find(w.ParentSession, w.PID, &it.needSessions, &it.sessions); list == nil {
			continue
		}
		it.sessions = slices.DeleteFunc(it.sessions, func(s registry.Info) bool { return s.PID == w.PID })
		list, i := find(w.ParentSession, w.PID, &it.needSessions, &it.sessions)
		at := i + 1
		for at < len(*list) && it.nested[(*list)[at].PID] {
			at++
		}
		*list = slices.Insert(*list, at, w)
		it.nested[w.PID] = true
	}
}

// takeMine moves this session's topmost running ancestor, with everything nested under it, out of the lists into mine.
func (it *sideItems) takeMine(own int) {
	at := func(match func(registry.Info) bool) (*[]registry.Info, int) {
		for _, list := range []*[]registry.Info{&it.needSessions, &it.sessions} {
			if i := slices.IndexFunc(*list, match); i >= 0 {
				return list, i
			}
		}
		return nil, -1
	}
	list, i := at(func(s registry.Info) bool { return s.PID == own })
	if list == nil {
		return
	}
	self := (*list)[i]
	it.own = &self
	for it.nested[(*list)[i].PID] {
		parent := (*list)[i].ParentSession
		list, i = at(func(s registry.Info) bool { return s.Session == parent })
	}
	j := i + 1
	for j < len(*list) && it.nested[(*list)[j].PID] {
		j++
	}
	it.mine = slices.Clone((*list)[i:j])
	*list = slices.Delete(*list, i, j)
}

func (m *Model) sideItems() sideItems {
	var it sideItems
	if m.Registry != nil {
		own := m.Registry.OwnPID()
		for _, s := range m.Registry.All(m.others, m.sessionState()) {
			switch {
			// A child's prompts reach the user through its parent, so it never counts as waiting on them here.
			case s.PID != own && s.State == registry.Waiting && s.ParentSession == "":
				it.needSessions = append(it.needSessions, s)
			default:
				it.sessions = append(it.sessions, s)
			}
		}
		it.nestWorkers()
		it.takeMine(own)
	}
	needs := false
	for _, run := range m.tileRuns() {
		// A navigator goes wherever its driver went, so the pair stays together.
		if run.Parent == 0 {
			needs = run.State == subagent.Waiting || run.State == subagent.Failed && !run.Seen
		}
		if needs {
			it.needRuns = append(it.needRuns, run)
		} else {
			it.agents = append(it.agents, run)
		}
	}
	for _, run := range m.snap.Runs {
		if len(run.Kept) > 0 {
			it.land = append(it.land, run)
		}
	}
	it.procs = m.rowProcs()
	it.skill = m.snap.Skill
	it.todos = m.snap.Todos
	for _, r := range pickerRows(m.prStates) {
		if r.section == "mine" {
			it.myPRs = append(it.myPRs, r)
		}
	}
	return it
}

func (it sideItems) runs() []subagent.Run {
	out := append([]subagent.Run{}, it.needRuns...)
	out = append(out, it.agents...)
	return append(out, it.land...)
}

// sidebar is the box as drawn and, when open, the click target of each row inside its border.
func (m *Model) sidebar() (string, []sideTarget) {
	room := m.sidebarCap()
	if room < 3 {
		return "", nil
	}
	it := m.sideItems()
	edge := dimStyle
	for _, run := range it.runs() {
		if m.viewing(run) {
			edge = lipgloss.NewStyle().Foreground(m.pillColor(run))
		}
	}
	if !m.sidebarDrawnOpen() {
		return strings.Join(framed("", clip(m.railRows(it), room-2), sidebarRail, 0, edge), "\n"), nil
	}
	width := panelInner(sidebarWide)
	rows, targets := m.openRows(it, width, room-2)
	if m.sideFocused() {
		edge = lipgloss.NewStyle().Foreground(userColor)
		stops := sideStops(targets)
		if i := m.focusedStop(stops); i >= 0 {
			if session := stops[i].target.session; session != "" {
				it.held = session
				rows, _ = m.openRows(it, width, room-2)
			}
			for r := stops[i].first; r <= stops[i].last; r++ {
				row := ansi.Truncate(rows[r], width, "")
				rows[r] = highlightRange(row+strings.Repeat(" ", max(0, width-ansi.StringWidth(row))), 0, width, selectionColor)
			}
		}
	}
	return strings.Join(framed(m.sideTitle(it), rows, sidebarWide, 1, edge), "\n"), targets
}

// sideTitle is the open box's top edge: this session's workspace, else its name, else what the box shows.
func (m *Model) sideTitle(it sideItems) string {
	if it.own == nil {
		return sideTitle
	}
	return cmp.Or(it.own.Workspace, it.own.Name, sideTitle)
}

func clip[T any](rows []T, n int) []T {
	if len(rows) > n {
		return rows[:max(0, n)]
	}
	return rows
}

// railRows is one glyph and count per kind running, the glyph in its most urgent member's colour.
func (m *Model) railRows(it sideItems) []string {
	var rows []string
	add := func(glyph string, c color.Color, n int) {
		if n > 0 {
			rows = append(rows, lipgloss.NewStyle().Foreground(c).Render(glyph)+strconv.Itoa(min(n, sideCountMax)))
		}
	}
	add(needGlyph, m.needColor(it), drivers(it.needRuns)+len(it.needSessions))
	if len(it.agents) > 0 {
		add(dot, m.pillColor(mostUrgent(it.agents)), drivers(it.agents))
	}
	add(landGlyph, readyColor, len(it.land))
	if len(it.procs) > 0 {
		add(procGlyph, procTone(it.procs[0]), len(it.procs))
	}
	if v := it.skill; v != nil {
		rows = append(rows, lipgloss.NewStyle().Foreground(skillColor(v)).Render(skillGlyph)+strconv.Itoa(min(skillDone(v), sideCountMax)))
	}
	if len(it.todos) > 0 {
		rows = append(rows, lipgloss.NewStyle().Foreground(todoColor(it.todos)).Render(todoGlyph)+strconv.Itoa(min(todosDone(it.todos), sideCountMax)))
	}
	others := slices.DeleteFunc(slices.Concat(it.mine, it.sessions), func(s registry.Info) bool { return it.own != nil && s.PID == it.own.PID })
	if len(others) > 0 {
		add(sessionGlyph, m.sessionTone(mostUrgentSession(others)), len(others))
	}
	if len(rows) == 0 {
		rows = []string{dimStyle.Render(" ·")}
	}
	return rows
}

// drivers counts runs that are not a pair's navigator, so the rail counts a pair once.
func drivers(runs []subagent.Run) int {
	n := 0
	for _, run := range runs {
		if run.Parent == 0 {
			n++
		}
	}
	return n
}

func (m *Model) needColor(it sideItems) color.Color {
	if len(it.needSessions) > 0 {
		return pulse(m.poseTick, waitingPulse)
	}
	for _, run := range it.needRuns {
		if run.State == subagent.Waiting {
			return m.pillColor(run)
		}
	}
	return errorColor
}

// mostUrgent is the run whose state most wants a look: a failure, then a wait, then work.
func mostUrgent(runs []subagent.Run) subagent.Run {
	rank := func(s subagent.State) int {
		switch s {
		case subagent.Failed:
			return 0
		case subagent.Waiting:
			return 1
		case subagent.Running:
			return 2
		default:
			return 3
		}
	}
	top := runs[0]
	for _, run := range runs[1:] {
		if rank(run.State) < rank(top.State) {
			top = run
		}
	}
	return top
}

func skillColor(v *session.SkillView) color.Color {
	for _, n := range v.Nodes {
		if n.State == skills.OutOfOrder {
			return pendingColor
		}
	}
	if v.Complete {
		return readyColor
	}
	return workingColor
}

func todosDone(todos []agent.TodoItem) int {
	return len(slices.DeleteFunc(slices.Clone(todos), func(t agent.TodoItem) bool { return t.Status != agent.TodoDone }))
}

// todoColor is green once every item is done, cyan while one is in progress, else yellow.
func todoColor(todos []agent.TodoItem) color.Color {
	switch {
	case todosDone(todos) == len(todos):
		return readyColor
	case slices.ContainsFunc(todos, func(t agent.TodoItem) bool { return t.Status == agent.TodoActive }):
		return workingColor
	}
	return pendingColor
}

// todoSideRows is one row per item: its mark, then its text wrapped under itself; done items are dimmed, the active one in workingColor.
func todoSideRows(todos []agent.TodoItem, width int) []sideRow {
	rows := make([]sideRow, len(todos))
	for i, t := range todos {
		mark, ink := agent.TodoMark(t.Status), plainStyle
		switch t.Status {
		case agent.TodoDone:
			mark, ink = dimStyle.Render(mark), dimStyle
		case agent.TodoActive:
			ink = lipgloss.NewStyle().Foreground(workingColor)
			mark = ink.Render(mark)
		}
		rows[i] = sideRow{lines: hang(mark+" ", 2, t.Text, ink, width), compact: inkedGlyphRow(mark, oneLine(t.Text), ink, "", width)}
	}
	return rows
}

// cutDoneTodos drops done rows from the front of the TODO group, one at a time, until the box fits room, leaving a count of them.
func cutDoneTodos(g *sideGroup, over int, todos []agent.TodoItem) {
	done := 0
	// One more, for the "+N done" row that replaces them.
	over++
	var kept []sideRow
	for i, r := range g.rows {
		if over > 0 && todos[i].Status == agent.TodoDone {
			over -= len(r.lines)
			done++
			continue
		}
		kept = append(kept, r)
	}
	if done > 0 {
		more := sideRow{lines: []string{dimStyle.Render(fmt.Sprintf("+%d done", done))}}
		g.rows = append([]sideRow{more}, kept...)
		g.tail = 0
	}
}

// openRows is the open box's groups, fitted to room rows: agents go to one line first, then the largest group is cut.
func (m *Model) openRows(it sideItems, width, room int) ([]string, []sideTarget) {
	var groups []sideGroup
	add := func(head string, fixed bool, rows []sideRow) {
		if len(rows) > 0 {
			groups = append(groups, sideGroup{head: head, rows: rows, fixed: fixed})
		}
	}
	var need, agents, land, commands, skill, sessions, myPRs []sideRow
	need = m.paneSideRows(it, it.needSessions, width)
	list := slices.Concat(it.sessions, it.mine)
	for i := len(it.sessions); i < len(list); i++ {
		if list[i].PID == it.own.PID {
			list[i].Topic = cmp.Or(m.snap.Topic, list[i].Topic)
		}
	}
	sessions = m.paneSideRows(it, list, width)
	ownRows := len(list) - len(it.sessions)
	if it.own != nil {
		rule := sideRow{lines: []string{dimStyle.Render("── you " + strings.Repeat("─", max(0, width-7)))}}
		sessions = slices.Insert(sessions, len(it.sessions), rule)
		ownRows++
	}
	need = append(need, m.agentSideRows(it.needRuns, width)...)
	agents = m.agentSideRows(it.agents, width)
	for _, run := range it.land {
		glyph := lipgloss.NewStyle().Foreground(readyColor).Render(landGlyph)
		right := dimStyle.Render(plural(len(run.Kept), "file") + " " + tileAge(m.landAge(run)))
		land = append(land, sideRow{lines: []string{glyphRow(glyph, tileTitle(run), right, width)},
			target: sideTarget{run: run.ID, scroll: true}})
	}
	for _, p := range it.procs {
		glyph := lipgloss.NewStyle().Foreground(procTone(p)).Render(procGlyph)
		commands = append(commands, sideRow{lines: []string{glyphRow(glyph, oneLine(p.Command), dimStyle.Render(tileAge(p.Elapsed)), width)},
			target: sideTarget{call: p.Call, scroll: true}})
	}
	if v := it.skill; v != nil {
		glyph := lipgloss.NewStyle().Foreground(skillColor(v)).Render(skillGlyph)
		done, total := skillCount(v)
		count := dimStyle.Render(strconv.Itoa(done) + "/" + strconv.Itoa(total))
		skill = append(skill, sideRow{lines: []string{glyphRow(glyph, v.Name, count, width)}, target: sideTarget{skill: true}})
	}
	add("NEEDS YOU", true, need)
	add("SESSIONS", false, sessions)
	if len(groups) > 0 && groups[len(groups)-1].head == "SESSIONS" {
		groups[len(groups)-1].tail = ownRows
	}
	add("AGENTS", false, agents)
	add("TO LAND", false, land)
	add("COMMANDS", false, commands)
	add("SKILL", false, skill)
	add("TODO", false, todoSideRows(it.todos, width))
	manyRepos := slices.ContainsFunc(it.myPRs, func(r pickerRow) bool { return r.repo != it.myPRs[0].repo })
	for i, r := range it.myPRs {
		if manyRepos && (i == 0 || r.repo != it.myPRs[i-1].repo) {
			myPRs = append(myPRs, sideRow{lines: []string{dimStyle.Render(ellipsize("── "+r.repo+" "+strings.Repeat("─", max(0, width-4-ansi.StringWidth(r.repo))), width))}})
		}
		if r.base != "" {
			myPRs = append(myPRs, sideRow{lines: []string{dimStyle.Render(ellipsize(stackBaseGlyph+" "+r.base, width))}})
			continue
		}
		if r.item.Number == 0 {
			myPRs = append(myPRs, sideRow{lines: []string{dimStyle.Render(r.tree)}})
			continue
		}
		glyph, style := itemIcon(r.item)
		ink := plainStyle
		if r.ghost {
			glyph, style, ink = stackGhostGlyph, dimStyle, dimStyle
		}
		lead := dimStyle.Render(r.tree) + style.Render(glyph)
		line := inkedGlyphRow(lead, r.item.Title, ink, claimMark(r, it.held), width)
		myPRs = append(myPRs, sideRow{lines: []string{line}, target: sideTarget{url: r.item.URL}})
	}
	add("MY PRS", false, myPRs)
	if len(groups) == 0 {
		return []string{dimStyle.Render("nothing running")}, []sideTarget{{}}
	}

	height := func() int {
		n := len(groups) - 1
		for _, g := range groups {
			if g.head != "" {
				n++
			}
			for _, r := range g.rows {
				n += len(r.lines)
			}
		}
		return n
	}
	if height() > room {
		for gi := range groups {
			for ri, r := range groups[gi].rows {
				if r.compact != "" {
					groups[gi].rows[ri].lines = []string{r.compact}
				}
			}
		}
	}
	if over := height() - room; over > 0 {
		for gi := range groups {
			if groups[gi].head == "TODO" {
				cutDoneTodos(&groups[gi], over, it.todos)
			}
		}
	}
	for over := height() - room; over > 0; over = height() - room {
		largest := -1
		for gi, g := range groups {
			if !g.fixed && len(g.rows)-g.tail > 1 && (largest < 0 || len(g.rows) > len(groups[largest].rows)) {
				largest = gi
			}
		}
		if largest < 0 {
			break
		}
		g := &groups[largest]
		head, tail := g.rows[:len(g.rows)-g.tail], g.rows[len(g.rows)-g.tail:]
		keep := max(0, len(head)-over-1)
		more := sideRow{lines: []string{dimStyle.Render(fmt.Sprintf("+%d more", len(head)-keep))}}
		g.rows = slices.Concat(head[:keep:keep], []sideRow{more}, tail)
		g.fixed = true
	}

	var rows []string
	var targets []sideTarget
	for gi, g := range groups {
		if gi > 0 {
			rows, targets = append(rows, ""), append(targets, sideTarget{})
		}
		if g.head != "" {
			rows, targets = append(rows, dimStyle.Render(g.head)), append(targets, sideTarget{})
		}
		for _, r := range g.rows {
			for _, line := range r.lines {
				rows, targets = append(rows, line), append(targets, r.target)
			}
		}
	}
	return clip(rows, room), clip(targets, room)
}

// agentSideRow is the run's dot, its kind's hat and name over his face, kind and age.
// agentSideRows is each run's row, a pair's two joined by a bracket in a gutter the group's other rows leave blank.
func (m *Model) agentSideRows(runs []subagent.Run, width int) []sideRow {
	paired := slices.ContainsFunc(runs, func(run subagent.Run) bool { return run.Parent != 0 })
	if !paired {
		var out []sideRow
		for _, run := range runs {
			out = append(out, m.agentSideRow(run, width))
		}
		return out
	}
	out := make([]sideRow, len(runs))
	for i, run := range runs {
		top, rest := " ", " "
		switch {
		case run.Parent != 0:
			top = "╰"
		case i+1 < len(runs) && runs[i+1].Parent == run.ID:
			top, rest = "╭", "│"
		}
		row := m.agentSideRow(run, width-1)
		for j, line := range row.lines {
			g := rest
			if j == 0 {
				g = top
			}
			row.lines[j] = dimStyle.Render(g) + line
		}
		row.compact = dimStyle.Render(top) + row.compact
		out[i] = row
	}
	return out
}

// navigatorWord is what a pair's navigator is doing, which its row says where a run's agent would go.
func navigatorWord(state subagent.State) string {
	switch state {
	case subagent.Idle:
		return "idle"
	case subagent.Running:
		return "consulting"
	case subagent.Failed:
		return "failed"
	default:
		return "done"
	}
}

func (m *Model) agentSideRow(run subagent.Run, width int) sideRow {
	tone, mini, paint, _ := m.runInk(run)
	name, kind, title := run.Label(), run.Agent, tileTitle(run)
	if name == "" {
		name = run.Agent
	}
	age := dimStyle.Render(tileAge(m.runElapsed(run)))
	// A navigator shares its driver's name and time, so it shows its kind and the consultations it has had.
	if run.Parent != 0 {
		name, kind, title = run.Agent, navigatorWord(run.State), run.Agent
		age = dimStyle.Render(stepCount(run))
	}
	if family := modelFamily(run.Model); family != "" {
		kind += "·" + family
	}
	top, bottom, short := aluxBlank, aluxBlank, ""
	if mini != nil {
		top, bottom, short = mini[0], mini[1], mini[2]
	}
	left := "  " + bottom + " " + dimStyle.Render(kind)
	second := left + strings.Repeat(" ", max(1, width-ansi.StringWidth(left)-ansi.StringWidth(age))) + age
	return sideRow{
		lines:   []string{statusRow(tone, top, name, paint, width), second},
		compact: statusRow(tone, short, title, paint, width, age),
		target:  sideTarget{run: run.ID},
	}
}

// sessionPose is a session's alux hat and face rows, posed for its state as a run's are.
func (m *Model) sessionPose(s registry.Info) (hat, face string) {
	hat, face = sessionHat(s.Session), aluxEyesUp
	switch s.State {
	case registry.Working:
		face = gaze(int(sessionHash(s.Session)), m.poseTick)
	case registry.Waiting:
		face = aluxWaveUp
		if (m.poseTick/aluxBeat)%2 == 1 {
			face = aluxWaveDown
		}
	case registry.Idle:
		hat, face = tipHat(hat, 1), aluxEyesShut
		if (m.poseTick/(2*aluxHold))%2 == 1 {
			face = aluxEyesDoze
		}
	}
	return hat, face
}

// sessionTile is glyph and a session's posed alux as two rows, and as one for a compact row.
func (m *Model) sessionTile(s registry.Info, glyph string) (tile [2]string, short string) {
	// This pane's own alux already stands at the corner of its transcript.
	if s.PID == m.Registry.OwnPID() {
		return [2]string{glyph, " "}, glyph
	}
	hat, face := m.sessionPose(s)
	tile = [2]string{glyph + " " + sessionHatStyle(s.Session).Render(hat), "  " + aluxFace.Render(face)}
	return tile, glyph + " " + aluxFace.Render(strings.TrimPrefix(face, " "))
}

// sessionSideRow is a pane's state dot, alux hat and topic, his face, its project and doing under it, this pane marked; a click
// switches to a served session, or else opens the workspace view when there is a pool.
func (m *Model) sessionSideRow(s registry.Info, width int) sideRow {
	target := sideTarget{workspaces: m.Land != nil}
	if s.PID != m.Registry.OwnPID() && m.CanAttach != nil && m.CanAttach(s.PID) {
		target = sideTarget{pid: s.PID}
	}
	if s.PID != m.Registry.OwnPID() {
		target.stop, target.stopName = s.PID, s.Name
	}
	target.session = s.Session
	glyph := lipgloss.NewStyle().Foreground(m.sessionTone(s)).Render(dot)
	ink := plainStyle
	if s.PID == m.Registry.OwnPID() {
		ink = thisSessionStyle
	}
	name, place := cmp.Or(s.Topic, untitledSession), dimStyle.Render(s.Name)
	word := dimStyle.Render(withModel(s.Model, sessionWord(s)))
	tile, short := m.sessionTile(s, glyph)
	lines := tiledTitleRows(tile, name, ink, width, sessionTitleRows)
	wordW := ansi.StringWidth(word)
	left := "  "
	if len(lines) == 1 {
		left = tile[1] + " "
	}
	left = ansi.Truncate(left+place, max(0, width-wordW-1), "…")
	lines = append(lines, left+strings.Repeat(" ", max(1, width-ansi.StringWidth(left)-wordW))+word)
	right := word
	if place != "" {
		right = place + " " + word
	}
	compact := inkedGlyphRow(short, name, ink, right, width)
	return sideRow{lines: lines, compact: compact, target: target}
}

// paneSideRows is each of list's rows behind a column barred down every line of a session a TUI is attached to.
func (m *Model) paneSideRows(it sideItems, list []registry.Info, width int) []sideRow {
	out := make([]sideRow, len(list))
	for i, s := range list {
		row := m.paneSideRow(it, s, i+1 < len(list) && it.nested[list[i+1].PID], width-1)
		bar := " "
		switch {
		// An attached TUI's own entry is read before the server marks it watched, so it can still say detached.
		case s.PID == m.Registry.OwnPID(), !s.Detached:
			bar = userStyle.Render(attachedBar)
		}
		for j := range row.lines {
			row.lines[j] = bar + row.lines[j]
		}
		if row.compact != "" {
			row.compact = bar + row.compact
		}
		out[i] = row
	}
	return out
}

// paneSideRow is a session's or worker's row, a nested child drawn behind a bracket in a gutter;
// more is whether a nested child follows, so the rail must reach past this row's lower lines.
func (m *Model) paneSideRow(it sideItems, s registry.Info, more bool, width int) sideRow {
	draw := func(width int) sideRow { return m.workerSideRow(s, width) }
	if s.Worker == "" {
		draw = func(width int) sideRow { return m.sessionSideRow(s, width) }
	}
	if !it.nested[s.PID] {
		row := draw(width)
		if more {
			for j := 1; j < len(row.lines); j++ {
				row.lines[j] = dimStyle.Render("│") + ansi.Cut(row.lines[j], 1, width)
			}
		}
		return row
	}
	top, rest := "╰", " "
	if more {
		top, rest = "├", "│"
	}
	row := draw(width - 1)
	for j, line := range row.lines {
		g := rest
		if j == 0 {
			g = top
		}
		row.lines[j] = dimStyle.Render(g) + line
	}
	if row.compact != "" {
		row.compact = dimStyle.Render(top) + row.compact
	}
	return row
}

// workerSideRow is a headless session's dot, alux hat, worker key and worker state, his face, stage and workspace under it.
func (m *Model) workerSideRow(s registry.Info, width int) sideRow {
	target := sideTarget{workspaces: m.Land != nil, stop: s.PID, stopName: "worker " + s.Worker, session: s.Session}
	if s.PID != m.Registry.OwnPID() && m.CanAttach != nil && m.CanAttach(s.PID) {
		target.pid = s.PID
	}
	glyph := lipgloss.NewStyle().Foreground(m.sessionTone(s)).Render(dot)
	word := s.WorkerState
	if word == "" {
		word = sessionWord(s)
	}
	ink := plainStyle
	if s.PID == m.Registry.OwnPID() {
		ink = thisSessionStyle
	}
	right := dimStyle.Render(withModel(s.Model, word))
	tile, short := m.sessionTile(s, glyph)
	head := inkedGlyphRow(tile[0], s.Worker, ink, "", width)
	var under []string
	if s.Stage != "" {
		under = append(under, s.Stage)
	}
	if s.Workspace != "" {
		under = append(under, s.Workspace+"@")
	}
	rightW := ansi.StringWidth(right)
	left := ansi.Truncate(tile[1]+" "+dimStyle.Render(strings.Join(under, " ")), max(0, width-rightW-1), "…")
	second := left + strings.Repeat(" ", max(1, width-ansi.StringWidth(left)-rightW)) + right
	return sideRow{lines: []string{head, second}, compact: inkedGlyphRow(short, s.Worker, ink, right, width), target: target}
}

// sessionTone is a pane's dot colour: another pane waiting pulses, and one that finished unseen is green.
func (m *Model) sessionTone(s registry.Info) color.Color {
	switch {
	case s.PID != m.Registry.OwnPID() && s.State == registry.Waiting:
		return pulse(m.poseTick, waitingPulse)
	case s.PID != m.Registry.OwnPID() && s.State == registry.Idle && s.Unseen:
		return unseenColor
	case s.State == registry.Idle && s.Tasks > 0:
		return tasksColor
	default:
		return stateColor[s.State]
	}
}

// modelFamily is the family a model id names, as claude-opus-5-5 reads opus.
func modelFamily(model string) string {
	family, _, _ := strings.Cut(strings.TrimPrefix(model, "claude-"), "-")
	return family
}

// withModel puts the model's family after word; an unknown model leaves word alone.
func withModel(model, word string) string {
	if family := modelFamily(model); family != "" {
		return word + " · " + family
	}
	return word
}

func sessionWord(s registry.Info) string {
	switch {
	case s.State == registry.Idle && s.Unseen:
		return "done"
	case s.State == registry.Idle && s.Tasks > 0:
		return plural(s.Tasks, "task")
	}
	return string(s.State)
}

func (m *Model) otherSessions(all []registry.Info) []registry.Info {
	var out []registry.Info
	for _, s := range all {
		if s.PID != m.Registry.OwnPID() {
			out = append(out, s)
		}
	}
	return out
}

// mostUrgentSession is the pane that most wants a look: one finished unseen, then one working.
func mostUrgentSession(all []registry.Info) registry.Info {
	rank := func(s registry.Info) int {
		switch {
		case s.State == registry.Idle && s.Unseen:
			return 0
		case s.State == registry.Working:
			return 1
		default:
			return 2
		}
	}
	top := all[0]
	for _, s := range all[1:] {
		if rank(s) < rank(top) {
			top = s
		}
	}
	return top
}

// claimMark is a PR row's right-hand claim glyph, dim when another session holds the PR, cyan when held does.
func claimMark(r pickerRow, held string) string {
	switch {
	case !r.claimed:
		return ""
	case held != "" && r.holder == held:
		return lipgloss.NewStyle().Foreground(heldColor).Render(claimGlyph)
	case r.mine:
		return lipgloss.NewStyle().Foreground(pickerColor).Render(claimGlyph)
	}
	return dimStyle.Render(claimGlyph)
}

// glyphRow is a one-cell glyph, a name cut to fit, and right flush with the edge when there is room for it.
func glyphRow(glyph, name, right string, width int) string {
	return inkedGlyphRow(glyph, name, plainStyle, right, width)
}

// inkedGlyphRow is glyphRow with the name drawn in ink once it is cut to fit.
func inkedGlyphRow(glyph, name string, ink lipgloss.Style, right string, width int) string {
	lead := ansi.StringWidth(glyph) + 1
	rightW := ansi.StringWidth(right)
	room := width - lead - 1 - rightW
	if right == "" || room < 4 {
		right, rightW, room = "", 0, width-lead
	}
	name = ellipsize(name, max(1, room))
	row := glyph + " " + ink.Render(name)
	if right != "" {
		row += strings.Repeat(" ", max(1, width-lead-ansi.StringWidth(name)-rightW)) + right
	}
	return row
}

// tiledTitleRows wraps name beside a two-row tile, then under it at full width, over at most rows lines, the last cut to fit.
func tiledTitleRows(tile [2]string, name string, ink lipgloss.Style, width, rows int) []string {
	lead := ansi.StringWidth(tile[0]) + 1
	lines := wrapPlain(name, max(1, width-lead))
	if len(lines) > 2 {
		lines = append(lines[:2:2], wrapPlain(strings.Join(lines[2:], " "), max(1, width-2))...)
	}
	if len(lines) > rows {
		lines = append(lines[:rows-1:rows-1], strings.Join(lines[rows-1:], " "))
	}
	out := make([]string, len(lines))
	for i, line := range lines {
		switch i {
		case 0, 1:
			out[i] = tile[i] + " " + ink.Render(ellipsize(line, max(1, width-lead)))
		default:
			out[i] = "  " + ink.Render(ellipsize(line, max(1, width-2)))
		}
	}
	return out
}

// landAge is how long a run's change has waited to be landed.
func (m *Model) landAge(run subagent.Run) time.Duration {
	if run.Ended.IsZero() {
		return m.runElapsed(run)
	}
	return m.now().Sub(run.Ended)
}

type sideHit int

const (
	sideMiss sideHit = iota
	sideOnRail
	sideOnTitle
	sideOnRow
)

// inSidebarColumn reports whether a cell is right of the main column, between the top bar and the bottom section.
func (m *Model) inSidebarColumn(x, y int) bool {
	return x >= m.mainWidth() && y >= m.sidebarTop() && y < m.height-lipgloss.Height(m.renderBottom())
}

// sidebarAt is what of the box a cell lands on, read from the same rows the box was drawn from.
func (m *Model) sidebarAt(x, y int) (sideHit, sideTarget) {
	box, targets := m.sidebar()
	top, left := m.sidebarTop(), m.mainWidth()
	if box == "" || x < left || y < top || y >= top+lipgloss.Height(box) {
		return sideMiss, sideTarget{}
	}
	if !m.sidebarDrawnOpen() {
		return sideOnRail, sideTarget{}
	}
	if y == top {
		from := left + ansi.StringWidth(panelLead)
		if x >= from && x < from+ansi.StringWidth(panelHeadTitle(m.sideTitle(m.sideItems()), sidebarWide)) {
			return sideOnTitle, sideTarget{}
		}
		return sideMiss, sideTarget{}
	}
	if row := y - top - 1; row < len(targets) {
		return sideOnRow, targets[row]
	}
	return sideMiss, sideTarget{}
}

// onSidebarClick opens the rail, collapses on the title, and sends a row's click where its target says.
func (m *Model) onSidebarClick(x, y int) tea.Cmd {
	hit, t := m.sidebarAt(x, y)
	switch hit {
	case sideOnRail:
		return m.openSidebar()
	case sideOnTitle:
		m.setSidebar(false)
	case sideOnRow:
		return m.activate(t)
	}
	return nil
}

// activate opens what a row stands for, from a click or from enter on the cursor, and gives the keys back to the prompt.
func (m *Model) activate(t sideTarget) tea.Cmd {
	m.sideFocus.on = false
	switch {
	case t.pid != 0:
		m.SwitchTo, m.quit = t.pid, true
		return tea.Quit
	case t.skill:
		return m.openSkill()
	case t.workspaces:
		return m.openWorkspaces()
	case t.url != "":
		url := t.url
		return func() tea.Msg { return openedMsg{err: openURL(url)} }
	case t.run != 0 && !t.scroll:
		return m.openRun(t.run)
	case t.run != 0 || t.call != "":
		if m.panelOpen() {
			m.closePanel()
		}
		m.scrollToEntry(t)
	}
	return nil
}
