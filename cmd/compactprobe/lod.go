package main

import (
	"regexp"
	"strings"
)

// lodBudget is the characters each session's view may use (about 2.4 per token); below the leader for the
// four largest sessions.
const lodBudget = 12000

var (
	turnHeadRe  = regexp.MustCompile(`(?m)^## Turn @(\d+)`)
	replyLineRe = regexp.MustCompile(`(?m)^@\d+ ASSISTANT: (.*)$`)
)

func init() {
	lod := func(graded bool) viewFunc {
		return func(s *session) (string, error) {
			text, err := registry["tightcov2_12"](s)
			if err != nil {
				return "", err
			}
			return fitLOD(text, lodBudget, graded), nil
		}
	}
	registry["lod"] = lod(true)
	registry["lodtail"] = lod(false)
	viewNames = append(viewNames, "lod", "lodtail")
}

// fitLOD keeps the preamble and the newest turn whole, then walks older turns newest first giving each the
// finest of full, ids and line that fits the budget; once full stops fitting no older turn gets it. Without
// graded a turn is full or dropped, the leader cut to its newest turns.
func fitLOD(view string, budget int, graded bool) string {
	pre, turns := splitTurns(view)
	if len(turns) == 0 || len(view) <= budget {
		return view
	}
	note := ""
	if graded {
		note = "Older turns are shortened to their request, last reply and identifiers, or to one line; expand a turn's steps for its full text.\n"
	}
	n := len(turns)
	out := make([]string, n)
	out[n-1] = turns[n-1]
	used := len(pre) + len(note) + len(out[n-1])
	full := true
	for k := n - 2; k >= 0; k-- {
		levels := []string{turnIDs(turns[k]), turnLine(turns[k])}
		if !graded {
			levels = nil
		}
		if full {
			levels = append([]string{turns[k]}, levels...)
		}
		out[k] = ""
		for li, l := range levels {
			if used+len(l) <= budget {
				out[k], used = l, used+len(l)
				full = full && li == 0
				break
			}
		}
		if out[k] == "" {
			full = false
		}
	}
	var b strings.Builder
	b.WriteString(pre)
	b.WriteString(note)
	for _, t := range out {
		b.WriteString(t)
	}
	return b.String()
}

// splitTurns cuts a ledger view into its preamble and one string per "## Turn" section.
func splitTurns(view string) (string, []string) {
	starts := turnHeadRe.FindAllStringIndex(view, -1)
	if len(starts) == 0 {
		return view, nil
	}
	turns := make([]string, len(starts))
	for k, st := range starts {
		end := len(view)
		if k+1 < len(starts) {
			end = starts[k+1][0]
		}
		turns[k] = view[st[0]:end]
	}
	return view[:starts[0][0]], turns
}

// turnLine is a turn's header and the first line of its request.
func turnLine(turn string) string {
	lines := strings.SplitN(turn, "\n", 3)
	if len(lines) < 2 {
		return turn
	}
	return lines[0] + "\n" + short(firstLine(lines[1]), 160) + "\n"
}

// turnIDs is turnLine plus the first line of the turn's last reply and every identifier the turn names.
func turnIDs(turn string) string {
	b := strings.TrimSuffix(turnLine(turn), "\n")
	if ms := replyLineRe.FindAllStringSubmatch(turn, -1); len(ms) > 0 {
		b += "\nlast reply: " + short(ms[len(ms)-1][1], 240)
	}
	seen := map[string]bool{}
	var ids []string
	for _, id := range tokenRe.FindAllString(turn, -1) {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) > 0 {
		b += "\nids: " + strings.Join(ids, " ")
	}
	return b + "\n"
}
