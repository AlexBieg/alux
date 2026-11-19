package main

import (
	"fmt"
	"regexp"
	"strings"
)

func init() {
	cov := func(fx fixes) viewFunc {
		return func(s *session) (string, error) {
			vecs, err := sessionVectors(s)
			if err != nil {
				return "", err
			}
			j := &coverJudge{vecs: centered(vecs), k: 2, thr: 0.12}
			return reverseMMRFixed(s.steps, s.cut, true, fx, j, func(st []step, cut int, reply func([]step, int, int) string) string {
				return collapse(st, cut, false, true, true, reply)
			}), nil
		}
	}
	tidied := func(f viewFunc) viewFunc {
		return func(s *session) (string, error) {
			t, err := f(s)
			if err != nil {
				return "", err
			}
			return tidyLedger(s.steps, s.cut, t), nil
		}
	}
	both := fixes{keptOnly: true, ids: true}
	registry["cov2fix"] = cov(both)
	registry["cov2tidy"] = tidied(cov(fixes{}))
	registry["cov2fixtidy"] = tidied(cov(both))
	registry["cov2idstidy"] = tidied(cov(fixes{ids: true}))
	registry["cov2kepttidy"] = tidied(cov(fixes{keptOnly: true}))
	viewNames = append(viewNames, "cov2fix", "cov2tidy", "cov2fixtidy", "cov2idstidy", "cov2kepttidy")
}

var (
	blockHeadRe = regexp.MustCompile(`^(\[[\d-]+\] (?:read|explore):) .*$`)
	citedRe     = regexp.MustCompile(`^    @\d+ `)
	citedNoTgt  = regexp.MustCompile(`^    @\d+ \S+  →`)
	rawToolRe   = regexp.MustCompile(`^@(\d+) TOOL `)
	nextMarkRe  = regexp.MustCompile(`^(\[\d|@\d+ (USER|ASSISTANT|TOOL)|## Turn|    @\d)`)
)

// tidyLedger removes what a ledger says twice or says about nothing: block headers repeating the targets
// their cited lines name, the read tool's name, zero-valued turn-status fields, and tool steps printed whole
// only because their output happened to contain the word "refused".
func tidyLedger(steps []step, cut int, text string) string {
	lines := strings.Split(text, "\n")
	ws := workspaceOf(steps, cut)
	var out []string
	for k := 0; k < len(lines); k++ {
		l := lines[k]
		if m := rawToolRe.FindStringSubmatch(l); m != nil {
			var i int
			fmt.Sscan(m[1], &i)
			if fold, ok := falseRefusal(steps, i, ws); ok {
				out = append(out, fold)
				for k+1 < len(lines) && !nextMarkRe.MatchString(lines[k+1]) && !strings.HasPrefix(lines[k+1], "\n") {
					if strings.TrimSpace(lines[k+1]) == "" && k+2 < len(lines) && strings.HasPrefix(lines[k+2], "## Turn") {
						break
					}
					k++
				}
				continue
			}
		}
		if m := blockHeadRe.FindStringSubmatch(l); m != nil && blockFullyCited(lines[k+1:]) {
			l = m[1]
		}
		if citedRe.MatchString(l) {
			l = strings.Replace(l, " str_replace_based_edit_tool ", " ", 1)
		}
		l = strings.Replace(l, " → used later: ", " → ", 1)
		if strings.HasPrefix(l, "## Turn") {
			l = strings.Replace(l, " (0 listed items)", "", 1)
			l = strings.Replace(l, "edited 0 files (); ", "", 1)
			l = strings.Replace(l, "status: last check none; ", "status: ", 1)
			l = strings.Replace(l, "; last check none", "", 1)
			l = strings.TrimSuffix(strings.TrimSuffix(l, "status: last check none"), " — ")
			l = strings.TrimSuffix(l, " — status: ")
		}
		out = append(out, l)
		if k == 0 && strings.HasPrefix(l, "Compacted history") {
			out = append(out, "An arrow → lists identifiers from that step's output that a later step used.")
		}
	}
	return strings.Join(out, "\n")
}

// blockFullyCited reports whether every step of the block whose cited lines follow has its target named there.
func blockFullyCited(rest []string) bool {
	n := 0
	for _, l := range rest {
		if strings.HasPrefix(l, "    nothing later used") || citedNoTgt.MatchString(l) {
			return false
		}
		if !citedRe.MatchString(l) {
			break
		}
		n++
	}
	return n > 0
}

// falseRefusal folds a tool step the ledger printed whole as a refusal although its output's first line is not one.
func falseRefusal(steps []step, i int, ws string) (string, bool) {
	if i >= len(steps) {
		return "", false
	}
	e := steps[i].ev
	if e.Name == "ask_user" || e.Name == "decline_suggestion" || refusalLineRe.MatchString(firstLine(e.Output)) {
		return "", false
	}
	switch e.Name {
	case "bash":
		cmd := strings.ReplaceAll(inputField(e.Input, "command"), ws+"/", "")
		r := "exit ?"
		if m := exitRe.FindStringSubmatch(e.Output); m != nil {
			r = "exit " + m[1]
			if m[1] != "0" {
				r = "RED " + r + ": " + firstError(e.Output)
			}
		}
		return fmt.Sprintf("[%d] bash: %s; %s", i, short(cmd, 70), r), true
	case "str_replace_based_edit_tool":
		return fmt.Sprintf("[%d] edit: %s", i, strings.ReplaceAll(inputField(e.Input, "path"), ws+"/", "")), true
	}
	return "", false
}
