package main

import (
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/alexbieg/alux/internal/mine"
)

// Shared pieces for the four persona ledgers: designer, techlead, compiler and merged.

type sess struct {
	steps []step
	ls    []lstep
	cut   int
	raw   int
	cites map[int][]string
	turns []int // indexes of user turns before the cut
}

func newSess(steps []step, cut int) *sess {
	s := &sess{steps: steps, cut: cut, ls: make([]lstep, cut)}
	for i := 0; i < cut; i++ {
		s.ls[i] = classify(i, steps[i])
		s.raw += len(s.ls[i].full)
		if s.ls[i].class == "user" {
			s.turns = append(s.turns, i)
		}
	}
	s.cites = cited(steps, s.ls, cut)
	return s
}

func (s *sess) text(i int) string { return s.steps[i].ev.Text }
func (s *sess) out(i int) string  { return s.steps[i].ev.Output }

func (s *sess) turnEnd(t int) int {
	for _, u := range s.turns {
		if u > t {
			return u
		}
	}
	return s.cut
}

// lastAssistant returns the last assistant step in [from, to), or -1.
func (s *sess) lastAssistant(from, to int) int {
	for i := to - 1; i >= from; i-- {
		if s.ls[i].class == "assistant" {
			return i
		}
	}
	return -1
}

func (s *sess) running() bool {
	return len(s.turns) > 0 && s.lastAssistant(s.turns[len(s.turns)-1], s.cut) != s.cut-1
}

type editInfo struct {
	i              int
	path, old, new string
}

func (s *sess) edits() []editInfo {
	var es []editInfo
	for i := 0; i < s.cut; i++ {
		if s.ls[i].class != "edit" {
			continue
		}
		in := s.steps[i].ev.Input
		e := editInfo{i: i, path: inputField(in, "path"), old: inputField(in, "old_str"), new: inputField(in, "new_str")}
		if e.new == "" {
			e.new = inputField(in, "file_text", "insert_text")
		}
		es = append(es, e)
	}
	return es
}

func trunc(lines []string, max int) []string {
	total := 0
	for k, l := range lines {
		total += len(l) + 1
		if total > max && k > 0 {
			return append(lines[:k], fmt.Sprintf("… %d more lines, expand to read", len(lines)-k))
		}
	}
	return lines
}

func capStr(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + fmt.Sprintf(" …[cut %d chars, expand to read]", len(s)-max)
}

// ---- obligations ----

var listItemRe = regexp.MustCompile(`(?m)^\s*(\d+)[.)]\s+(.*)$`)
var mustRe = regexp.MustCompile(`(?i)\b(should|must|never|always|every|impossible|don'?t|do not)\b`)

func (s *sess) userTurns() []string {
	var out []string
	for _, t := range s.turns {
		out = append(out, fmt.Sprintf("@%d USER: %s", t, s.text(t)))
	}
	return out
}

// itemEvidence links each numbered item of a user turn to the reply paragraph that opens with its number.
func (s *sess) itemEvidence(t int) []string {
	end := s.turnEnd(t)
	// the reply that answers the items may come in a later turn, after an interruption
	reply := ""
	for k := end; k <= s.cut && reply == ""; k = s.turnEnd(k) {
		if r := s.lastAssistant(t, k); r >= 0 && listItemRe.MatchString(strings.ReplaceAll(s.text(r), "**", "")) {
			reply = s.text(r)
		}
		if k == s.cut {
			break
		}
	}
	var edits, checks []string
	for i := t + 1; i < end; i++ {
		switch s.ls[i].class {
		case "edit":
			edits = append(edits, fmt.Sprint(i))
		case "check":
			checks = append(checks, fmt.Sprintf("%s@%d", map[bool]string{true: "ok", false: "red"}[s.ls[i].exit == 0], i))
		}
	}
	var out []string
	for _, m := range listItemRe.FindAllStringSubmatch(s.text(t), -1) {
		ev := ""
		para := regexp.MustCompile(`(?m)^\s*(\*\*)?` + m[1] + `[.)]\s*(.*)$`).FindStringSubmatch(reply)
		if para != nil {
			ev = fmt.Sprintf("reply says %q", short(para[2], 110))
		}
		out = append(out, fmt.Sprintf("  item %s %q → %s", m[1], short(m[2], 70), ev))
	}
	if len(edits) > 0 || len(checks) > 0 {
		out = append(out, fmt.Sprintf("  turn evidence: edits @%s; checks %s", strings.Join(edits, ","), strings.Join(checks, " ")))
	}
	return out
}

func (s *sess) refusals() []string {
	var out []string
	for i := 0; i < s.cut; i++ {
		if s.ls[i].class == "refusal" || s.ls[i].class == "ask_user" {
			o := s.out(i)
			if s.ls[i].tool == "decline_suggestion" || s.ls[i].class == "ask_user" {
				o = string(s.steps[i].ev.Input) + " → " + o
			}
			out = append(out, fmt.Sprintf("@%d %s: %s", i, s.ls[i].tool, short(o, 300)))
		}
	}
	return out
}

func (s *sess) rules(max int) []string {
	seen := map[string]bool{}
	var out []string
	for i := 0; i < s.cut; i++ {
		if s.ls[i].class != "explore" {
			continue
		}
		for _, r := range ruleLines(s.out(i), seen) {
			out = append(out, fmt.Sprintf("@%d %s", i, r))
		}
	}
	if len(out) > max {
		out = append(out[len(out)-max:], fmt.Sprintf("(%d earlier rules shown, expand to read)", len(out)-max))
	}
	return out
}

// ---- state ----

var wsRe = regexp.MustCompile(`/Users/alex/\.local/state/alux-workspaces/[\w.-]+/[\w.-]+`)

func (s *sess) workspace() string {
	count := map[string]int{}
	for i := 0; i < s.cut; i++ {
		for _, m := range wsRe.FindAllString(string(s.steps[i].ev.Input), -1) {
			count[m]++
		}
	}
	best, n := "", 0
	for k, c := range count {
		if c > n {
			best, n = k, c
		}
	}
	return best
}

// jjAtCut rebuilds the workspace's jj state at the last operation before the cut, read-only.
func (s *sess) jjAtCut() []string {
	ws := s.workspace()
	if ws == "" || s.cut == 0 {
		return nil
	}
	cutT, err := time.Parse(time.RFC3339Nano, s.steps[s.cut-1].ev.Time)
	if err != nil {
		return nil
	}
	ops, err := exec.Command("jj", "-R", ws, "--ignore-working-copy", "op", "log", "--no-graph", "-n", "6000",
		"-T", `id.short(12) ++ "\t" ++ time.end().format("%Y-%m-%dT%H:%M:%S%:z") ++ "\n"`).Output()
	if err != nil {
		return nil
	}
	op := ""
	for _, line := range strings.Split(string(ops), "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 2 {
			continue
		}
		t, err := time.Parse(time.RFC3339, f[1])
		if err == nil && !t.After(cutT) {
			op = f[0]
			break
		}
	}
	if op == "" {
		return nil
	}
	run := func(args ...string) string {
		c := exec.Command("jj", append([]string{"--ignore-working-copy", "--at-op", op}, args...)...)
		c.Dir = ws
		// jj sizes --stat bars to the terminal, which would make the view's text depend on who ran it
		c.Env = append(os.Environ(), "COLUMNS=250")
		b, _ := c.Output()
		return strings.TrimRight(string(b), "\n")
	}
	out := []string{fmt.Sprintf("[jj at op %s, last before the cut; workspace %s]", op, ws)}
	out = append(out, strings.Split(run("log", "-r", "@|@-", "--no-graph", "-T",
		`"  " ++ change_id.short(8) ++ " " ++ commit_id.short(8) ++ if(empty, " (empty)", "") ++ " " ++ description.first_line() ++ "\n"`), "\n")...)
	if st := run("diff", "-r", "@", "--stat"); st != "" {
		for _, l := range strings.Split(st, "\n") {
			out = append(out, "  "+l)
		}
	}
	return out
}

// jjFromTranscript is the fallback: the last jj state lines any tool printed before the cut.
func (s *sess) jjFromTranscript() []string {
	for i := s.cut - 1; i >= 0; i-- {
		if ms := jjStateRe.FindAllString(s.out(i), -1); len(ms) > 0 {
			out := []string{fmt.Sprintf("[from jj output @%d]", i)}
			for _, m := range ms {
				out = append(out, "  "+short(m, 140))
			}
			return out
		}
	}
	return nil
}

func (s *sess) lastStat() string {
	for i := s.cut - 1; i >= 0; i-- {
		if m := statRe.FindAllString(s.out(i), -1); len(m) > 0 {
			return fmt.Sprintf("@%d %s", i, strings.TrimSpace(m[len(m)-1]))
		}
	}
	return ""
}

var pkgRe = regexp.MustCompile(`\./[\w./-]*`)

func (s *sess) checks() []string {
	type res struct {
		i   int
		cmd string
		ok  bool
		msg string
	}
	last := map[string]res{}
	var order []string
	lastGreen, lastEdit := -1, -1
	for i := 0; i < s.cut; i++ {
		switch s.ls[i].class {
		case "edit":
			lastEdit = i
		case "check":
			cmd := strings.Join(uniq(pkgRe.FindAllString(inputField(s.steps[i].ev.Input, "command"), -1)), " ")
			key := strings.Join(mine.Encode("bash", s.steps[i].ev.Input), "+") + " " + cmd
			r := res{i: i, cmd: key, ok: s.ls[i].exit == 0}
			switch {
			case strings.Contains(s.out(i), "still running"):
				r.msg = "still running, never finished"
			case !r.ok:
				r.msg = "RED: " + firstError(s.out(i))
			default:
				r.msg = "ok"
				lastGreen = i
			}
			if _, ok := last[key]; !ok {
				order = append(order, key)
			}
			last[key] = r
		}
	}
	var out []string
	for _, k := range order {
		r := last[k]
		out = append(out, fmt.Sprintf("@%d %s → %s", r.i, k, r.msg))
	}
	switch {
	case lastEdit < 0:
	case lastGreen > lastEdit:
		out = append(out, fmt.Sprintf("last edit @%d is covered by green check @%d", lastEdit, lastGreen))
	default:
		out = append(out, fmt.Sprintf("edited since last green check: last edit @%d, last green @%d", lastEdit, lastGreen))
	}
	return out
}

// ---- where the session stands ----

func (s *sess) waitingOn(maxReply int) []string {
	if len(s.turns) == 0 {
		return nil
	}
	t := s.turns[len(s.turns)-1]
	if !s.running() {
		return []string{fmt.Sprintf("TURN ENDED @%d, no user reply since. Final reply:", s.cut-1),
			capStr(s.text(s.cut-1), maxReply)}
	}
	out := []string{fmt.Sprintf("TURN STILL RUNNING at the cut (turn @%d). The agent's own words since then:", t)}
	for i := t + 1; i < s.cut; i++ {
		if s.ls[i].class == "assistant" {
			out = append(out, fmt.Sprintf("@%d %s", i, s.text(i)))
		}
	}
	for i := s.cut - 1; i > t; i-- {
		if s.ls[i].class == "check" {
			r := "ok"
			if s.ls[i].exit != 0 {
				r = "RED " + firstError(s.out(i))
			}
			out = append(out, fmt.Sprintf("last check @%d %s", i, r))
			break
		}
	}
	return out
}

// ---- dead ends ----

var declRe = regexp.MustCompile(`(?m)^\s*(?:func (?:\([^)]*\) )?|type )([A-Za-z_]\w*)`)

type killed struct {
	name, path  string
	added, gone int
	cause       string
}

func (s *sess) killedEdits() []killed {
	es := s.edits()
	var out []killed
	seen := map[string]bool{}
	for a, e := range es {
		added := map[string]bool{}
		for _, m := range declRe.FindAllStringSubmatch(e.new, -1) {
			added[m[1]] = true
		}
		for _, m := range declRe.FindAllStringSubmatch(e.old, -1) {
			delete(added, m[1])
		}
		whole := strings.TrimSpace(e.new)
		for _, f := range es[a+1:] {
			if f.path != e.path {
				continue
			}
			var gone []string
			for name := range added {
				if regexp.MustCompile(`\b`+name+`\b`).MatchString(declOf(f.old)) && !strings.Contains(declOf(f.new), name) {
					gone = append(gone, name)
				}
			}
			sort.Strings(gone)
			if len(gone) == 0 && len(whole) >= 60 && strings.Contains(f.old, whole) && !strings.Contains(f.new, whole) {
				gone = append(gone, fmt.Sprintf("the text added @%d (%d chars)", e.i, len(whole)))
			}
			for _, g := range gone {
				if seen[g] {
					continue
				}
				seen[g] = true
				k := killed{name: g, path: e.path, added: e.i, gone: f.i}
				for i := e.i + 1; i < f.i; i++ {
					if s.ls[i].class == "check" && s.ls[i].exit > 0 {
						k.cause = fmt.Sprintf("red check @%d: %s", i, firstError(s.out(i)))
					}
				}
				out = append(out, k)
			}
		}
	}
	return out
}

func declOf(src string) string {
	var b strings.Builder
	for _, m := range declRe.FindAllString(src, -1) {
		b.WriteString(m + "\n")
	}
	return b.String()
}

func (s *sess) deadEnds() []string {
	var out []string
	tiny := map[string][]int{}
	for i := 0; i < s.cut; i++ {
		if s.steps[i].ev.Kind == "tool" && len(strings.TrimSpace(s.out(i))) < 40 {
			k := s.ls[i].tool + " → " + strings.TrimSpace(s.out(i))
			tiny[k] = append(tiny[k], i)
		}
	}
	for k, is := range tiny {
		if len(is) >= 2 {
			out = append(out, fmt.Sprintf("%s ×%d at @%s", k, len(is), joinInts(is)))
		}
	}
	sort.Strings(out)
	for i := 0; i < s.cut; i++ {
		o := s.out(i)
		if (s.ls[i].class == "explore" || s.ls[i].class == "bash") && (strings.Contains(o, "No matches") || strings.HasPrefix(strings.TrimSpace(o), "[exit 1]")) && len(o) < 200 {
			out = append(out, fmt.Sprintf("@%d %s %s → no matches", i, s.ls[i].tool, short(s.ls[i].target, 80)))
		}
	}
	for _, r := range s.refusals() {
		out = append(out, "refused/declined "+r)
	}
	lastRed := -1
	for i := 0; i < s.cut; i++ {
		if s.ls[i].class != "check" {
			continue
		}
		if s.ls[i].exit > 0 {
			lastRed = i
		} else if s.ls[i].exit == 0 && lastRed >= 0 {
			out = append(out, fmt.Sprintf("red @%d (%s) → green @%d", lastRed, firstError(s.out(lastRed)), i))
			lastRed = -1
		}
	}
	return out
}

func joinInts(is []int) string {
	var p []string
	for _, i := range is {
		p = append(p, fmt.Sprint(i))
	}
	return strings.Join(p, ",")
}

// ---- worklists ----

var siteRe = regexp.MustCompile(`(?m)^([\w./~-]+\.\w{1,5})[:-](\d+)[:-]`)

func (s *sess) worklists(max int) []string {
	es := s.edits()
	var out []string
	for i := s.cut - 1; i >= 0 && len(out) < max; i-- {
		if s.ls[i].class != "explore" && s.ls[i].class != "bash" {
			continue
		}
		if s.ls[i].class == "bash" && !strings.Contains(inputField(s.steps[i].ev.Input, "command"), "grep") {
			continue
		}
		sites := map[string][]string{}
		var files []string
		for _, m := range siteRe.FindAllStringSubmatch(s.out(i), -1) {
			if m[0][len(m[0])-1] != ':' {
				continue // context lines are not sites
			}
			if _, ok := sites[m[1]]; !ok {
				files = append(files, m[1])
			}
			sites[m[1]] = append(sites[m[1]], m[2])
		}
		if len(files) < 3 {
			continue
		}
		var done, left []string
		for _, f := range files {
			edited := false
			for _, e := range es {
				if e.i > i && strings.HasSuffix(e.path, f) {
					edited = true
				}
			}
			ls := uniq(sites[f])
			entry := fmt.Sprintf("%s:%s", f, strings.Join(ls[:min(4, len(ls))], ","))
			if edited {
				done = append(done, f)
			} else {
				left = append(left, entry)
			}
		}
		if len(done) == 0 || len(left) == 0 {
			continue
		}
		out = append(out, fmt.Sprintf("@%d %s %q: %d of %d files edited since; not yet edited: %s",
			i, s.ls[i].tool, short(s.ls[i].target, 60), len(done), len(files), strings.Join(left[:min(12, len(left))], " ")))
	}
	return out
}

// ---- glossary and symbols ----

type def struct {
	name, file, sig, doc string
	line, at             int
}

var viewLineRe = regexp.MustCompile(`^\s*(\d+)\t(.*)$`)
var grepLineRe = regexp.MustCompile(`^([\w./~-]+\.\w{1,5})[:-](\d+)[:-](.*)$`)
var sigRe = regexp.MustCompile(`^\s*(?:func (?:\([^)]*\) )?|type )([A-Za-z_]\w*)`)

func (s *sess) defs() map[string]def {
	defs := map[string]def{}
	for i := 0; i < s.cut; i++ {
		c := s.ls[i].class
		if c != "read" && c != "explore" && c != "bash" {
			continue
		}
		var doc []string
		for _, raw := range strings.Split(s.out(i), "\n") {
			file, line, code := s.ls[i].target, 0, raw
			if m := viewLineRe.FindStringSubmatch(raw); m != nil && c == "read" {
				fmt.Sscan(m[1], &line)
				code = m[2]
			} else if m := grepLineRe.FindStringSubmatch(raw); m != nil {
				file = m[1]
				fmt.Sscan(m[2], &line)
				code = m[3]
			} else if c != "read" {
				doc = nil
				continue
			}
			t := strings.TrimSpace(code)
			if strings.HasPrefix(t, "//") {
				doc = append(doc, strings.TrimSpace(strings.TrimPrefix(t, "//")))
				continue
			}
			if m := sigRe.FindStringSubmatch(code); m != nil {
				d := def{name: m[1], file: shortPath(file), line: line, at: i, sig: short(strings.TrimSuffix(t, "{"), 110)}
				if len(doc) > 0 && strings.HasPrefix(doc[0], m[1]) {
					first := strings.Join(doc, " ")
					if k := strings.Index(first, ". "); k > 0 {
						first = first[:k]
					}
					d.doc = short(first, 140)
				}
				if old, ok := defs[m[1]]; !ok || d.doc != "" || old.doc == "" {
					defs[m[1]] = d
				}
			}
			doc = nil
		}
	}
	return defs
}

var tickRe = regexp.MustCompile("`([A-Za-z_][\\w./]*)`")

func (s *sess) glossary(max int) []string {
	defs := s.defs()
	score := map[string]int{}
	for i := 0; i < s.cut; i++ {
		switch s.ls[i].class {
		case "assistant":
			for _, m := range tickRe.FindAllStringSubmatch(s.text(i), -1) {
				score[m[1]] += 3 + i*3/s.cut
			}
		case "edit":
			for _, m := range declRe.FindAllStringSubmatch(string(s.steps[i].ev.Input), -1) {
				score[m[1]] += 2
			}
			for name := range defs {
				if strings.Contains(inputField(s.steps[i].ev.Input, "new_str"), name) {
					score[name]++
				}
			}
		}
	}
	var names []string
	for n := range score {
		if _, ok := defs[n]; ok {
			names = append(names, n)
		}
	}
	sort.Slice(names, func(a, b int) bool {
		return score[names[a]] > score[names[b]] || score[names[a]] == score[names[b]] && names[a] < names[b]
	})
	var out []string
	for _, n := range names[:min(max, len(names))] {
		d := defs[n]
		l := fmt.Sprintf("%s  %s:%d  %s", n, d.file, d.line, d.sig)
		if d.doc != "" {
			l += "  — " + d.doc
		}
		out = append(out, fmt.Sprintf("%s  (@%d)", l, d.at))
	}
	return out
}

// symbols lists definitions that a later step before the cut cites, each with the step that showed it.
func (s *sess) symbols(max int) []string {
	defs := s.defs()
	var live []def
	for _, d := range defs {
		for _, c := range s.cites[d.at] {
			if c == d.name {
				live = append(live, d)
				break
			}
		}
	}
	sort.Slice(live, func(a, b int) bool {
		return live[a].at < live[b].at || live[a].at == live[b].at && live[a].name < live[b].name
	})
	byFile := map[string][]string{}
	var order []string
	for _, d := range live {
		k := fmt.Sprintf("%s @%d", d.file, d.at)
		if _, ok := byFile[k]; !ok {
			order = append(order, k)
		}
		byFile[k] = append(byFile[k], fmt.Sprintf("%s:%d", d.name, d.line))
	}
	var out []string
	for _, k := range order {
		out = append(out, k+": "+strings.Join(byFile[k], " "))
	}
	return trunc(out, max)
}

// ---- files, live-out ----

func (s *sess) liveOut() []string {
	chains := map[string][]string{}
	var order []string
	for _, e := range s.edits() {
		if _, ok := chains[e.path]; !ok {
			order = append(order, e.path)
		}
		chains[e.path] = append(chains[e.path], fmt.Sprint(e.i))
	}
	kills := map[string]bool{}
	for _, k := range s.killedEdits() {
		kills[k.name] = true
	}
	var out []string
	for _, p := range order {
		var changed []string
		for _, e := range s.edits() {
			if e.path != p {
				continue
			}
			for _, m := range declRe.FindAllStringSubmatch(e.new, -1) {
				if !kills[m[1]] {
					changed = append(changed, m[1])
				}
			}
		}
		l := fmt.Sprintf("%s #%d (@%s)", p, len(chains[p]), strings.Join(chains[p], " "))
		if c := uniq(changed); len(c) > 0 {
			l += " touches " + strings.Join(c[:min(8, len(c))], ", ")
		}
		out = append(out, l)
	}
	return out
}

// ---- trace, index, timeline ----

type node struct {
	from, to int
	label    string
}

func (s *sess) nodes(from, to int) []node {
	var ns []node
	for i := from; i < to; {
		c := s.ls[i].class
		j := i + 1
		if !verbatim[c] {
			loop := c == "edit" || c == "check"
			for j < to && !verbatim[s.ls[j].class] && (s.ls[j].class == c || loop && (s.ls[j].class == "edit" || s.ls[j].class == "check")) {
				j++
			}
		}
		label := c
		switch {
		case c == "edit" || c == "check":
			label = "edit-loop"
			for k := i; k < j; k++ {
				if s.ls[k].class == "check" {
					label += map[bool]string{true: " ok", false: " RED"}[s.ls[k].exit == 0] + fmt.Sprintf("@%d", k)
				}
			}
		case c == "user":
			label = "USER"
		case c == "assistant":
			label = "reply"
		}
		ns = append(ns, node{i, j - 1, label})
		i = j
	}
	return ns
}

func rng(a, b int) string {
	if a == b {
		return fmt.Sprint(a)
	}
	return fmt.Sprintf("%d-%d", a, b)
}

// trace gives one line per turn: its nodes in order.
func (s *sess) trace() []string {
	var out []string
	starts := append([]int{0}, s.turns...)
	for k, t := range starts {
		end := s.cut
		if k+1 < len(starts) {
			end = starts[k+1]
		}
		if t == end {
			continue
		}
		var p []string
		for _, n := range s.nodes(t, end) {
			if n.label == "USER" {
				continue
			}
			p = append(p, fmt.Sprintf("%s @%s", n.label, rng(n.from, n.to)))
		}
		out = append(out, fmt.Sprintf("T@%d: %s", t, strings.Join(p, " · ")))
	}
	return out
}

// timeline weights recency: the last turn gets a line per node with its files; older turns get one line,
// cut shorter the older they are.
func (s *sess) timeline(max int) []string {
	tr := s.trace()
	if len(tr) == 0 {
		return nil
	}
	var out []string
	budget := 400
	for k := len(tr) - 2; k >= 0; k-- {
		out = append([]string{short(tr[k], budget)}, out...)
		budget = max2(80, budget/2)
	}
	last := s.turns
	from := 0
	if len(last) > 0 {
		from = last[len(last)-1]
	}
	for _, n := range s.nodes(from, s.cut) {
		if n.label == "USER" || n.label == "reply" {
			continue
		}
		out = append(out, fmt.Sprintf("  [%s] %s: %s", rng(n.from, n.to), n.label, filesIn(s.ls[n.from:n.to+1])))
	}
	return trunc(out, max)
}

func max2(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func section(title string, lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	return "## " + title + "\n" + strings.Join(lines, "\n") + "\n"
}
