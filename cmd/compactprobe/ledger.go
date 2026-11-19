package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/alexbieg/alux/internal/mine"
)

var (
	exitRe  = regexp.MustCompile(`\[exit (\d+)`)
	identRe = regexp.MustCompile(`\b[a-z][a-z0-9]*[A-Z][A-Za-z0-9]{2,}\b|\b[A-Z][a-z0-9]+[A-Z][A-Za-z0-9]{2,}\b|\b[A-Za-z]+_[A-Za-z0-9_]{3,}\b`)
	itemRe  = regexp.MustCompile(`(?m)^\s*([-*•]|\d+[.)])\s+\S`)
)

var classOf = map[string]string{
	"grep": "explore", "glob": "explore", "vault_search": "explore", "vault_read": "explore",
	"vault_record_read": "explore", "web_search": "explore", "web_fetch": "explore", "read_rule": "explore",
	"pr_detail": "explore", "pr_diff": "explore", "pr_threads": "explore", "agent_status": "explore",
	"mcp__linear__list_issues": "explore", "mcp__linear__get_issue": "explore", "view": "read",
	"vault_record": "record", "vault_migration": "record",
	"task": "delegate", "land_run": "delegate", "agent_reply": "delegate", "kill_shell": "delegate",
	"browser": "browser", "poll": "wait", "run_background": "wait",
	"pr_edit": "github", "pr_create": "github", "pr_bugbot_run": "github", "land_session": "vcs",
	"start_skill": "skill", "finish_skill": "skill", "fail_run": "skill",
}

// verbatim classes: never collapsed, so an instruction or answer cannot live only in a fold.
var verbatim = map[string]bool{"user": true, "assistant": true, "ask_user": true, "refusal": true}

type lstep struct {
	i      int
	class  string
	tool   string
	target string // file, pattern or command, for the label
	exit   int    // -1 when the output carries none
	full   string
}

func inputField(raw json.RawMessage, keys ...string) string {
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	for _, k := range keys {
		if v, ok := m[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

func short(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

func stepFullText(e event) string {
	switch e.Kind {
	case "user":
		return "USER: " + e.Text
	case "text":
		return "ASSISTANT: " + e.Text
	}
	return "TOOL " + e.Name + " " + string(e.Input) + "\n" + e.Output
}

func classify(i int, s step) lstep {
	e := s.ev
	l := lstep{i: i, exit: -1, full: stepFullText(e), tool: e.Name}
	switch e.Kind {
	case "user":
		l.class = "user"
		return l
	case "text":
		l.class = "assistant"
		return l
	}
	if m := exitRe.FindStringSubmatch(e.Output); m != nil {
		fmt.Sscan(m[1], &l.exit)
	}
	low := strings.ToLower(e.Output)
	switch {
	case e.Name == "ask_user", e.Name == "decline_suggestion":
		l.class = map[bool]string{true: "ask_user", false: "refusal"}[e.Name == "ask_user"]
	case len(e.Output) < 800 && (strings.Contains(low, "refused") || strings.Contains(low, "is blocked") || strings.Contains(low, "not allowed")):
		l.class = "refusal"
	case e.Name == "str_replace_based_edit_tool":
		cmd := inputField(e.Input, "command")
		l.target = inputField(e.Input, "path")
		l.class = map[bool]string{true: "read", false: "edit"}[cmd == "view"]
	case e.Name == "bash":
		cmd := inputField(e.Input, "command")
		l.target = short(cmd, 70)
		l.class = "bash"
		for _, sym := range mine.Encode("bash", e.Input) {
			switch {
			case strings.HasPrefix(sym, "go_test"), strings.HasPrefix(sym, "go_vet"), strings.HasPrefix(sym, "go_build"),
				sym == "pytest", sym == "tsc", strings.HasPrefix(sym, "npm_"), strings.HasPrefix(sym, "pnpm_"):
				l.class = "check"
			case (strings.HasPrefix(sym, "jj_") || strings.HasPrefix(sym, "git_")) && l.class == "bash":
				l.class = "vcs"
			}
		}
	default:
		l.class = classOf[e.Name]
		if l.class == "" {
			l.class = "other"
		}
		l.target = inputField(e.Input, "path", "pattern", "query", "url", "name", "title", "objective")
		if l.class != "read" {
			l.target = short(l.target, 60)
		}
	}
	return l
}

func filesIn(ls []lstep) string {
	seen := map[string]int{}
	var order []string
	for _, l := range ls {
		t := l.target
		if t == "" {
			continue
		}
		if seen[t] == 0 {
			order = append(order, t)
		}
		seen[t]++
	}
	var parts []string
	for _, t := range order[:min(6, len(order))] {
		if seen[t] > 1 {
			parts = append(parts, fmt.Sprintf("%s×%d", t, seen[t]))
		} else {
			parts = append(parts, t)
		}
	}
	if len(order) > 6 {
		parts = append(parts, fmt.Sprintf("+%d more", len(order)-6))
	}
	return strings.Join(parts, ", ")
}

func firstError(out string) string {
	for _, line := range strings.Split(out, "\n") {
		ll := strings.ToLower(line)
		if strings.Contains(ll, "error") || strings.Contains(ll, "fail") || strings.Contains(ll, "panic") || strings.Contains(ll, ".go:") {
			return short(line, 140)
		}
	}
	return short(out, 140)
}

// cited reports, for each read/explore step, the identifiers from its output that a later step before the cut uses
// in its input or prose. Outputs are not counted as uses, so a read is not kept alive by another read.
func cited(steps []step, ls []lstep, cut int) map[int][]string {
	uses := make([]string, cut)
	for i := 0; i < cut; i++ {
		e := steps[i].ev
		uses[i] = e.Text + string(e.Input)
	}
	out := map[int][]string{}
	for i := 0; i < cut; i++ {
		if ls[i].class != "explore" && ls[i].class != "read" {
			continue
		}
		ids := map[string]bool{}
		for _, t := range tokenRe.FindAllString(steps[i].ev.Output, -1) {
			ids[t] = true
		}
		for _, t := range identRe.FindAllString(steps[i].ev.Output, -1) {
			ids[t] = true
		}
		var hits []string
		for t := range ids {
			for j := i + 1; j < cut; j++ {
				if strings.Contains(uses[j], t) {
					hits = append(hits, t)
					break
				}
			}
		}
		sort.Strings(hits)
		out[i] = hits
	}
	return out
}

var replyIDRe = regexp.MustCompile("`[^`]+`|#\\d+|\\b[A-Z]{2,}-\\d+\\b|https?://\\S+")

// idLines keeps a reply's first and last lines and every line between that carries an identifier.
func idLines(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) <= 2 {
		return strings.Join(lines, "\n")
	}
	kept := []string{lines[0]}
	for _, l := range lines[1 : len(lines)-1] {
		if replyIDRe.MatchString(l) || tokenRe.MatchString(l) || identRe.MatchString(l) {
			kept = append(kept, l)
		}
	}
	return strings.Join(append(kept, lines[len(lines)-1]), "\n")
}

// idList keeps a reply's first and last lines and replaces the lines between with their identifiers, deduplicated.
func idList(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) <= 2 {
		return strings.Join(lines, "\n")
	}
	seen := map[string]bool{}
	var found []string
	for _, l := range lines[1 : len(lines)-1] {
		for _, re := range []*regexp.Regexp{replyIDRe, tokenRe, identRe} {
			for _, id := range re.FindAllString(l, -1) {
				if id = strings.Trim(id, "`"); !seen[id] {
					seen[id] = true
					found = append(found, id)
				}
			}
		}
	}
	out := lines[0] + "\n"
	if len(found) > 0 {
		out += "ids: " + strings.Join(found, ", ") + "\n"
	}
	return out + lines[len(lines)-1]
}

var styledRe = regexp.MustCompile("\\*\\*[^*]+\\*\\*|\\*[^*\\s][^*]*\\*|`[^`]+`|\\[[^\\]]+\\]\\([^)]+\\)")

// styled keeps a reply's first and last lines, whole headings, and only the bold, italic, code and link spans
// of the lines between; a line with none is dropped.
func styled(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) <= 2 {
		return strings.Join(lines, "\n")
	}
	kept := []string{lines[0]}
	for _, l := range lines[1 : len(lines)-1] {
		if strings.HasPrefix(strings.TrimSpace(l), "#") {
			kept = append(kept, l)
			continue
		}
		if spans := styledRe.FindAllString(l, -1); len(spans) > 0 {
			kept = append(kept, strings.Join(spans, " "))
		}
	}
	return strings.Join(append(kept, lines[len(lines)-1]), "\n")
}

var (
	boldRe = regexp.MustCompile(`\*\*[^*]+\*\*:?\s*`)
	// a bold run that opens a line or bullet and ends in a colon: a section label, not content
	labelRe = regexp.MustCompile(`(?m)^(\s*(?:[-*•]|\d+[.)])?\s*)\*\*[^*]+:\*\*\s*`)
)

// stripSpans deletes every span re matches from a reply.
func stripSpans(re *regexp.Regexp) func(string) string {
	return func(text string) string { return re.ReplaceAllString(text, "") }
}

// recentTurns is how many of the last user turns keep their replies whole in the lead view.
const recentTurns = 2

var (
	cueRe      = regexp.MustCompile(`(?i)\b(because|so|since|instead|rather than|the reason|reason is|chose|choose|decided|decision|fails?|failed|broke|doesn'?t|don'?t|didn'?t|isn'?t|wasn'?t|can'?t|cannot|won'?t|not|never|only|but|however|unless|still)\b|\d`)
	boldLeadRe = regexp.MustCompile(`^(\s*(?:[-*•]|\d+[.)])?\s*\*\*[^*]+\*\*:?)\s*(.*)$`)
)

// sentences splits a line at a sentence end followed by a space and a capital, backtick, quote or bold mark.
func sentences(line string) []string {
	var out []string
	start := 0
	for i := 0; i+2 < len(line); i++ {
		if (line[i] == '.' || line[i] == '!' || line[i] == '?') && line[i+1] == ' ' {
			c := line[i+2]
			if c >= 'A' && c <= 'Z' || c == '`' || c == '"' || c == '*' || c == '(' {
				out = append(out, line[start:i+1])
				start = i + 2
			}
		}
	}
	return append(out, line[start:])
}

// lead compresses an older reply: whole first and last lines, and for each line between its bold lead,
// its first sentence and any later sentence with a cue word or number. age is user turns since the reply.
func lead(text string, age int, keepIDs bool) string {
	if age < recentTurns {
		return text
	}
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) <= 2 {
		return strings.Join(lines, "\n")
	}
	kept := []string{lines[0]}
	for _, l := range lines[1 : len(lines)-1] {
		if strings.TrimSpace(l) == "" || strings.HasPrefix(strings.TrimSpace(l), "|---") {
			continue
		}
		prefix, body := "", l
		if m := boldLeadRe.FindStringSubmatch(l); m != nil {
			prefix, body = m[1], m[2]
		}
		var keep []string
		for k, s := range sentences(body) {
			if k == 0 || cueRe.MatchString(s) || keepIDs && (replyIDRe.MatchString(s) || tokenRe.MatchString(s) || identRe.MatchString(s)) {
				keep = append(keep, s)
			}
		}
		kept = append(kept, strings.TrimSpace(prefix+" "+strings.Join(keep, " ")))
	}
	return strings.Join(append(kept, lines[len(lines)-1]), "\n")
}

// minNovelty is the share of a sentence's content words that must be new for the mmr view to keep it.
const minNovelty = 1.0 / 3

var (
	wordRe   = regexp.MustCompile("`[^`]+`|rec_[0-9a-f]{16}|[\\w./-]*[A-Za-z][\\w./-]*")
	stopword = map[string]bool{}
)

func init() {
	for _, w := range strings.Fields(`the and for that this with from into onto have has had was were are is be been being not but
		its it's they them their there then than which who whom what when where while will would should could can may might
		also only just about over under after before because since so such some any all each every more most other our ours
		your yours you we he she his her one two out off very still even does did done doing it on in at by of to as or if no
		yes an a i me my let's let now here how why both either neither same new use used using get got make made`) {
		stopword[w] = true
	}
}

func contentWords(s string) []string {
	var out []string
	for _, w := range wordRe.FindAllString(s, -1) {
		w = strings.ToLower(strings.Trim(w, "`.,-/"))
		if len(w) >= 3 && !stopword[w] {
			out = append(out, w)
		}
	}
	return out
}

// mmr drops, from replies older than recentTurns, sentences whose content words were mostly said already by
// the user or an earlier reply. It is stateful: build one per view render, and call it in step order.
func mmr() func(steps []step, i, age int) string {
	seen := map[string]bool{}
	fed := 0
	see := func(s string) {
		for _, w := range contentWords(s) {
			seen[w] = true
		}
	}
	return func(steps []step, i, age int) string {
		for ; fed < i; fed++ {
			if steps[fed].ev.Kind == "user" {
				see(steps[fed].ev.Text)
			}
		}
		text := steps[i].ev.Text
		defer see(text)
		if age < recentTurns {
			return text
		}
		lines := strings.Split(strings.TrimSpace(text), "\n")
		if len(lines) <= 2 {
			return strings.Join(lines, "\n")
		}
		see(lines[0])
		kept := []string{lines[0]}
		for _, l := range lines[1 : len(lines)-1] {
			prefix, body := "", l
			if m := boldLeadRe.FindStringSubmatch(l); m != nil {
				prefix, body = m[1], m[2]
			}
			var keep []string
			for _, s := range sentences(body) {
				ws := contentWords(s)
				fresh := 0
				for _, w := range ws {
					if !seen[w] {
						fresh++
					}
				}
				if len(ws) > 0 && float64(fresh)/float64(len(ws)) >= minNovelty {
					keep = append(keep, s)
				}
				see(s)
			}
			if len(keep) > 0 {
				kept = append(kept, strings.TrimSpace(prefix+" "+strings.Join(keep, " ")))
			}
		}
		return strings.Join(append(kept, lines[len(lines)-1]), "\n")
	}
}

// The refusal class also catches short outputs that merely mention refusing (a test name, a diff), so only
// a first line that reads as a refusal is shortened.
var refusalLineRe = regexp.MustCompile(`(?i)\b(refused|is blocked|not allowed)\b`)

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if k := strings.IndexByte(s, '\n'); k >= 0 {
		return s[:k]
	}
	return s
}

func workspaceOf(steps []step, cut int) string {
	return (&sess{steps: steps, cut: cut}).workspace()
}

// collapse renders steps [0, cut) as the episode ledger; v3 adds what each tool returned, and a non-nil
// reply rewrites each kept assistant reply at step i, given how many user turns follow it. tight merges an
// explore block's same-tool, same-target calls into one line listing the union of each call's first five
// identifiers, and writes paths relative to the workspace. shortRefusals writes a refused call as one line:
// tool, target and the reason's first sentence.
func collapse(steps []step, cut int, v3, tight, shortRefusals bool, reply func(steps []step, i, age int) string) string {
	ws := ""
	if tight {
		ws = workspaceOf(steps, cut)
	}
	ls := make([]lstep, cut)
	for i := 0; i < cut; i++ {
		s := steps[i]
		if ws != "" {
			// relative before classify, so the label's length cap is spent on the path inside the workspace
			s.ev.Input = json.RawMessage(strings.ReplaceAll(string(s.ev.Input), ws+"/", ""))
		}
		ls[i] = classify(i, s)
		if tight && s.ev.Name == "str_replace_based_edit_tool" {
			ls[i].tool = inputField(s.ev.Input, "command")
		}
	}
	cites := cited(steps, ls, cut)
	if tight {
		pageTargets(steps[:cut], ls)
	}
	seenRule := map[string]bool{}
	var b strings.Builder
	fmt.Fprintf(&b, "Compacted history, steps 0-%d. Each line names a step range; ask to expand a range for its exact text.\n", cut-1)
	if ws != "" {
		fmt.Fprintf(&b, "Paths are relative to the workspace %s.\n", ws)
	}

	// turn status: computed per user turn from the steps up to the next user turn or the cut
	turnStatus := func(from int) string {
		to := cut
		for j := from + 1; j < cut; j++ {
			if ls[j].class == "user" {
				to = j
				break
			}
		}
		var edits []lstep
		lastCheck, lastText := "none", ""
		for _, l := range ls[from+1 : to] {
			switch l.class {
			case "edit":
				edits = append(edits, l)
			case "check":
				lastCheck = map[bool]string{true: "ok", false: "red"}[l.exit == 0]
				lastCheck += fmt.Sprintf(" @%d", l.i)
			case "assistant":
				lastText = steps[l.i].ev.Text
			}
		}
		running := to == cut && ls[cut-1].class != "assistant"
		asked := !running && strings.Contains(lastText[max(0, len(lastText)-400):], "?")
		if tight {
			return tightStatus(edits, lastCheck, running, asked)
		}
		status := fmt.Sprintf("edited %d files (%s); last check %s", len(edits), filesIn(edits), lastCheck)
		if running {
			status += "; turn still running at the cut"
		} else if asked {
			status += "; reply ended by asking the user"
		}
		return status
	}

	finalReply := map[int]bool{}
	for i := 0; i < cut; i++ {
		if ls[i].class != "assistant" {
			continue
		}
		next := cut
		for j := i + 1; j < cut; j++ {
			if ls[j].class == "user" || ls[j].class == "assistant" {
				next = j
				break
			}
		}
		finalReply[i] = next == cut || ls[next].class == "user"
	}
	// the turn still running at the cut keeps all its prose: its plan lives in mid-turn notes
	for i := cut - 1; i >= 0 && ls[i].class != "user"; i-- {
		if ls[i].class == "assistant" {
			finalReply[i] = true
		}
	}
	for i := 0; i < cut; {
		l := ls[i]
		if l.class == "assistant" && !finalReply[i] {
			text := steps[i].ev.Text
			first := text
			if k := strings.IndexAny(text, ".\n"); k > 0 {
				first = text[:k]
			}
			fmt.Fprintf(&b, "[%d] note: %s\n", i, short(first, 120))
			i++
			continue
		}
		if e := steps[i].ev; l.class == "refusal" && shortRefusals && (e.Name == "decline_suggestion" || refusalLineRe.MatchString(firstLine(e.Output))) {
			target := inputField(e.Input, "path", "url", "command", "pattern", "query", "id")
			if ws != "" {
				target = strings.ReplaceAll(target, ws+"/", "")
			}
			reason := strings.TrimSpace(e.Output)
			if k := strings.Index(reason, ". "); k > 0 {
				reason = reason[:k]
			}
			fmt.Fprintf(&b, "@%d refused %s %s: %s\n", i, e.Name, short(target, 60), short(reason, 160))
			i++
			continue
		}
		if verbatim[l.class] {
			text := l.full
			if l.class == "assistant" && reply != nil {
				age := 0
				for j := i + 1; j < cut; j++ {
					if ls[j].class == "user" {
						age++
					}
				}
				text = "ASSISTANT: " + reply(steps, i, age)
			}
			if l.class == "user" {
				n := len(itemRe.FindAllString(steps[i].ev.Text, -1))
				if tight {
					b.WriteString(turnHead(i, n, turnStatus(i)))
				} else {
					fmt.Fprintf(&b, "\n## Turn @%d (%d listed items) — status: %s\n", i, n, turnStatus(i))
				}
			}
			if e := steps[i].ev; tight && l.class == "refusal" && e.Name == "str_replace_based_edit_tool" {
				text = editResult(e.Input, e.Output)
			}
			fmt.Fprintf(&b, "@%d %s\n", i, text)
			i++
			continue
		}
		// episode: a maximal run of one class; edits and checks join into one edit-loop
		j := i + 1
		loop := l.class == "edit" || l.class == "check"
		for j < cut && !verbatim[ls[j].class] {
			c := ls[j].class
			if loop && (c == "edit" || c == "check") || c == l.class {
				j++
				continue
			}
			break
		}
		ep := ls[i:j]
		rng := fmt.Sprintf("%d", i)
		if j-1 > i {
			rng = fmt.Sprintf("%d-%d", i, j-1)
		}
		switch {
		case loop:
			var edits []lstep
			var checks []string
			for _, x := range ep {
				if x.class == "edit" {
					edits = append(edits, x)
				} else {
					r := "ok"
					if v3 && strings.Contains(steps[x.i].ev.Output, "still running") {
						r = "still running, not finished"
					} else if x.exit != 0 {
						r = fmt.Sprintf("RED exit %d: %s", x.exit, firstError(steps[x.i].ev.Output))
					}
					checks = append(checks, fmt.Sprintf("check@%d %s", x.i, r))
				}
			}
			fmt.Fprintf(&b, "[%s] edit-loop: %d edits (%s)", rng, len(edits), filesIn(edits))
			if len(checks) > 0 {
				fmt.Fprintf(&b, "; %s", strings.Join(checks, "; "))
			}
			b.WriteString("\n")
		case l.class == "explore" || l.class == "read":
			var live, dead []string
			type group struct {
				at       []string
				tool, tg string
				ids      map[string]bool
			}
			var groups []*group
			byKey := map[string]*group{}
			named := map[string]bool{}
			for _, x := range ep {
				c := cites[x.i]
				if len(c) == 0 {
					dead = append(dead, fmt.Sprint(x.i))
					continue
				}
				named[fmt.Sprint(x.i)] = true
				if !tight {
					live = append(live, fmt.Sprintf("@%d %s %s → used later: %s", x.i, x.tool, x.target, strings.Join(c[:min(5, len(c))], ", ")))
					continue
				}
				k := x.tool + "\x00" + x.target
				g := byKey[k]
				if g == nil {
					g = &group{tool: x.tool, tg: x.target, ids: map[string]bool{}}
					byKey[k] = g
					groups = append(groups, g)
				}
				g.at = append(g.at, fmt.Sprint(x.i))
				for _, id := range c[:min(5, len(c))] {
					g.ids[id] = true
				}
			}
			var runs []liveLine
			for _, g := range groups {
				var ids []string
				for id := range g.ids {
					ids = append(ids, id)
				}
				sort.Strings(ids)
				runs = append(runs, liveLine{g.at, g.tool, fmt.Sprintf("%s → used later: %s", g.tg, strings.Join(ids, ", "))})
			}
			var rest []lstep
			for _, x := range ep {
				if !named[fmt.Sprint(x.i)] {
					rest = append(rest, x)
				}
			}
			if fs := filesIn(rest); fs != "" {
				fmt.Fprintf(&b, "[%s] %s: %s\n", rng, l.class, fs)
			} else {
				fmt.Fprintf(&b, "[%s] %s\n", rng, l.class)
			}
			for _, s := range live {
				fmt.Fprintf(&b, "    %s\n", s)
			}
			writeRuns(&b, runs)
			if len(dead) > 0 {
				fmt.Fprintf(&b, "    nothing later used from @%s\n", strings.Join(dead, ","))
			}
			if v3 {
				for _, x := range ep {
					if r := returned(x, steps[x.i]); r != "" {
						fmt.Fprintf(&b, "    @%d %s\n", x.i, r)
					}
					for _, rl := range ruleLines(steps[x.i].ev.Output, seenRule) {
						fmt.Fprintf(&b, "    @%d rule shown: %s\n", x.i, rl)
					}
				}
			}
		default:
			var res []string
			for _, x := range ep {
				if x.exit > 0 {
					res = append(res, fmt.Sprintf("@%d exit %d: %s", x.i, x.exit, firstError(steps[x.i].ev.Output)))
				}
				if v3 {
					if r := returned(x, steps[x.i]); r != "" {
						res = append(res, fmt.Sprintf("@%d %s", x.i, r))
					}
				}
			}
			fmt.Fprintf(&b, "[%s] %s: %s", rng, l.class, filesIn(ep))
			if len(res) > 0 {
				fmt.Fprintf(&b, "; %s", strings.Join(res, "; "))
			}
			b.WriteString("\n")
		}
		i = j
	}
	if ws == "" {
		return b.String()
	}
	header, body, _ := strings.Cut(b.String(), "\n")
	header2, body, _ := strings.Cut(body, "\n")
	body = strings.ReplaceAll(strings.ReplaceAll(body, ws+"/", ""), ws, ".")
	return header + "\n" + header2 + "\n" + body
}
