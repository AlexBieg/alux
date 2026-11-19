package main

import (
	"regexp"
	"strings"
)

func init() {
	tight := func(st []step, cut int, reply func([]step, int, int) string) string {
		return collapse(st, cut, false, true, true, reply)
	}
	registry["trpathsrmmr"] = built(func(st []step, cut int) string {
		return shortPaths(reverseMMRWith(st, cut, false, tight))
	})
	registry["tightrmmr"] = built(func(st []step, cut int) string { return reverseMMRWith(st, cut, false, tight) })
	registry["tightrmmrinj"] = built(func(st []step, cut int) string { return reverseMMRWith(st, cut, true, tight) })
	viewNames = append(viewNames, "trpathsrmmr", "tightrmmr", "tightrmmrinj")
}

// injectedRe marks a user turn the harness wrote (a subagent report, a background-command notice), not the user.
var injectedRe = regexp.MustCompile(`^\s*<(background-agents|subagent-requests|background-commands)>`)

// judge decides whether a sentence says something newer text has not, and records text as seen.
type judge interface {
	novel(sentence string) bool
	see(text string)
}

// wordJudge keeps a sentence when at least minNovelty of its content words are absent from everything newer.
type wordJudge map[string]bool

func (w wordJudge) see(s string) {
	for _, x := range contentWords(s) {
		w[x] = true
	}
}

func (w wordJudge) novel(s string) bool {
	ws := contentWords(s)
	fresh := 0
	for _, x := range ws {
		if !w[x] {
			fresh++
		}
	}
	return len(ws) > 0 && float64(fresh)/float64(len(ws)) >= minNovelty
}

func reverseMMRWith(steps []step, cut int, injected bool, render func([]step, int, func([]step, int, int) string) string) string {
	return reverseMMRJudged(steps, cut, injected, wordJudge{}, render)
}

func reverseMMRJudged(steps []step, cut int, injected bool, j judge, render func([]step, int, func([]step, int, int) string) string) string {
	return reverseMMRFixed(steps, cut, injected, fixes{}, j, render)
}

// fixes switches the corrections to the reverse-MMR walk; any of them also tidies reply layout.
type fixes struct {
	keptOnly bool // only kept sentences count as said, so a drop cannot license the next drop
	ids      bool // a sentence carrying an identifier no kept newer text has is kept
}

var fenceRe = regexp.MustCompile("^\\s*```")

// replyIDs are the identifiers a sentence must not lose: record ids and file paths.
func replyIDs(s string) []string {
	return tokenRe.FindAllString(s, -1)
}

// reverseMMRFixed renders a ledger with sentences of older replies dropped when j finds later user turns and
// replies already say them, so a restated fact survives only in its newest form. With injected,
// harness-written user turns are treated as replies. With any fix on, fenced blocks stay whole, blank lines
// and labels whose items all dropped go, and a table that keeps any row keeps its header. render is called
// twice: once to learn which replies the ledger keeps whole, once to draw it.
func reverseMMRFixed(steps []step, cut int, injected bool, fx fixes, j judge, render func([]step, int, func([]step, int, int) string) string) string {
	fixed := fx.keptOnly || fx.ids
	ages := map[int]int{}
	render(steps, cut, func(st []step, i, age int) string {
		ages[i] = age
		return st[i].ev.Text
	})
	users := 0
	for i := cut - 1; i >= 0; i-- {
		if steps[i].ev.Kind == "user" {
			if injected && injectedRe.MatchString(steps[i].ev.Text) {
				ages[i] = users
			}
			users++
		}
	}
	see, novel := j.see, j.novel
	if fixed {
		keptIDs := map[string]bool{}
		see = func(s string) {
			j.see(s)
			for _, id := range replyIDs(s) {
				keptIDs[id] = true
			}
		}
		if fx.ids {
			novel = func(s string) bool {
				for _, id := range replyIDs(s) {
					if !keptIDs[id] {
						return true
					}
				}
				return j.novel(s)
			}
		}
	}
	compress := func(text string, age int) string {
		if fixed {
			return compressFixed(text, age, fx.keptOnly, see, novel)
		}
		lines := strings.Split(strings.TrimSpace(text), "\n")
		if age < recentTurns || len(lines) <= 2 {
			see(text)
			return text
		}
		see(lines[len(lines)-1])
		var mid []string
		for k := len(lines) - 2; k >= 1; k-- {
			prefix, body := "", lines[k]
			if m := boldLeadRe.FindStringSubmatch(lines[k]); m != nil {
				prefix, body = m[1], m[2]
			}
			ss := sentences(body)
			var keep []string
			for j := len(ss) - 1; j >= 0; j-- {
				if novel(ss[j]) {
					keep = append([]string{ss[j]}, keep...)
				}
				see(ss[j])
			}
			if len(keep) > 0 {
				mid = append([]string{strings.TrimSpace(prefix + " " + strings.Join(keep, " "))}, mid...)
			}
		}
		see(lines[0])
		return strings.Join(append(append([]string{lines[0]}, mid...), lines[len(lines)-1]), "\n")
	}
	out := append([]step(nil), steps...)
	kept := map[int]string{}
	for i := cut - 1; i >= 0; i-- {
		age, ok := ages[i]
		switch {
		case steps[i].ev.Kind == "user" && ok:
			out[i].ev.Text = compress(steps[i].ev.Text, age)
		case steps[i].ev.Kind == "user":
			see(steps[i].ev.Text)
		case ok:
			kept[i] = compress(steps[i].ev.Text, age)
		}
	}
	return render(out, cut, func(_ []step, i, _ int) string { return kept[i] })
}

// compressFixed is the fixed walk over one reply, newest line first; with keptOnly a dropped sentence is not seen.
func compressFixed(text string, age int, keptOnly bool, see func(string), novel func(string) bool) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if age < recentTurns || len(lines) <= 2 {
		see(text)
		return text
	}
	inFence := make([]bool, len(lines))
	for k, open := 0, false; k < len(lines); k++ {
		if fenceRe.MatchString(lines[k]) {
			inFence[k] = true
			open = !open
			continue
		}
		inFence[k] = open
	}
	out := make([]string, len(lines))
	out[0], out[len(lines)-1] = lines[0], lines[len(lines)-1]
	see(lines[len(lines)-1])
	for k := len(lines) - 2; k >= 1; k-- {
		l := lines[k]
		switch {
		case inFence[k]:
			out[k] = l
			see(l)
			continue
		case strings.TrimSpace(l) == "", strings.HasPrefix(strings.TrimSpace(l), "|---"):
			continue
		}
		prefix, body := "", l
		if m := boldLeadRe.FindStringSubmatch(l); m != nil {
			prefix, body = m[1], m[2]
		}
		if strings.TrimSpace(body) == "" {
			out[k] = l
			continue
		}
		ss := sentences(body)
		var keep []string
		for j := len(ss) - 1; j >= 0; j-- {
			if novel(ss[j]) {
				keep = append([]string{ss[j]}, keep...)
				see(ss[j])
			} else if !keptOnly {
				see(ss[j])
			}
		}
		if len(keep) > 0 {
			out[k] = strings.TrimSpace(prefix + " " + strings.Join(keep, " "))
		}
	}
	see(lines[0])
	for k := 1; k < len(lines)-1; k++ {
		if !strings.HasPrefix(strings.TrimSpace(lines[k]), "|") || out[k] == "" {
			continue
		}
		top := k
		for top > 1 && strings.HasPrefix(strings.TrimSpace(lines[top-1]), "|") {
			top--
		}
		for h := top; h < k && h <= top+1; h++ {
			out[h] = lines[h]
		}
	}
	for k := 1; k < len(lines)-1; k++ {
		if out[k] == "" || inFence[k] || boldLeadRe.FindStringSubmatch(lines[k]) == nil {
			continue
		}
		if m := boldLeadRe.FindStringSubmatch(lines[k]); strings.TrimSpace(m[2]) != "" {
			continue
		}
		next := k + 1
		for next < len(lines)-1 && strings.TrimSpace(lines[next]) == "" {
			next++
		}
		if out[next] == "" || boldLeadRe.FindStringSubmatch(out[next]) != nil && strings.TrimSpace(boldLeadRe.FindStringSubmatch(out[next])[2]) == "" {
			out[k] = ""
		}
	}
	var kept []string
	for _, l := range out {
		if l != "" {
			kept = append(kept, l)
		}
	}
	return strings.Join(kept, "\n")
}
