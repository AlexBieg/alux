package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// maskWindow is how many steps before the cut keep their tool outputs in the masking view.
const maskWindow = 10

type viewFunc func(s *session) (string, error)

var viewNames = []string{"summary", "raw", "masking", "ledger2", "ledger2tight", "ledger2tightrefusals", "trpaths", "trvars", "ledger2tightnolabel", "ledger2tightnobold", "ledger2tightnostyle", "ledger3", "ledger2ids", "ledger2idlist", "ledger2styled", "ledger2lead", "ledger2leadids", "ledger2mmr", "designer", "techlead", "compiler", "merged"}

var registry = map[string]viewFunc{
	"summary": func(s *session) (string, error) {
		b, err := os.ReadFile(s.summaryPath())
		return string(b), err
	},
	"masking": built(masking),
	"raw": built(func(st []step, cut int) string {
		var b strings.Builder
		for i := 0; i < cut; i++ {
			fmt.Fprintf(&b, "[%d] %s\n", i, stepFullText(st[i].ev))
		}
		return b.String()
	}),
	"ledger2":              built(func(st []step, cut int) string { return collapse(st, cut, false, false, false, nil) }),
	"ledger2tight":         built(func(st []step, cut int) string { return collapse(st, cut, false, true, false, nil) }),
	"ledger2tightrefusals": built(func(st []step, cut int) string { return collapse(st, cut, false, true, true, nil) }),
	"trpaths":              built(func(st []step, cut int) string { return shortPaths(collapse(st, cut, false, true, true, nil)) }),
	"trvars":               built(func(st []step, cut int) string { return varsAtTop(collapse(st, cut, false, true, true, nil)) }),
	"ledger2tightnolabel": built(func(st []step, cut int) string {
		return collapse(st, cut, false, true, false, ignoreAge(func(t string) string { return labelRe.ReplaceAllString(t, "$1") }))
	}),
	"ledger2tightnobold": built(func(st []step, cut int) string {
		return collapse(st, cut, false, true, false, ignoreAge(stripSpans(boldRe)))
	}),
	"ledger2tightnostyle": built(func(st []step, cut int) string {
		return collapse(st, cut, false, true, false, ignoreAge(stripSpans(styledRe)))
	}),
	"ledger3":       built(func(st []step, cut int) string { return collapse(st, cut, true, false, false, nil) }),
	"ledger2ids":    built(func(st []step, cut int) string { return collapse(st, cut, false, false, false, ignoreAge(idLines)) }),
	"ledger2idlist": built(func(st []step, cut int) string { return collapse(st, cut, false, false, false, ignoreAge(idList)) }),
	"ledger2styled": built(func(st []step, cut int) string { return collapse(st, cut, false, false, false, ignoreAge(styled)) }),
	"ledger2lead": built(func(st []step, cut int) string {
		return collapse(st, cut, false, false, false, func(st []step, i, age int) string { return lead(st[i].ev.Text, age, false) })
	}),
	"ledger2leadids": built(func(st []step, cut int) string {
		return collapse(st, cut, false, false, false, func(st []step, i, age int) string { return lead(st[i].ev.Text, age, true) })
	}),
	"ledger2mmr": built(func(st []step, cut int) string { return collapse(st, cut, false, false, false, mmr()) }),
	"designer":   built(persona(designerLedger)),
	"techlead":   built(persona(techleadLedger)),
	"compiler":   built(persona(compilerLedger)),
	"merged":     built(persona(mergedLedger)),
}

// legacyDirs are where views were written before <root>/views existed, for comparison only.
var legacyDirs = map[string]string{
	"ledger2": "ledger-v2", "ledger3": "ledger-v3",
	"designer": "ledger-designer", "techlead": "ledger-techlead", "compiler": "ledger-compiler", "merged": "ledger-merged",
}

func built(f func(steps []step, cut int) string) viewFunc {
	return func(s *session) (string, error) { return f(s.steps, s.cut), nil }
}

func ignoreAge(f func(string) string) func([]step, int, int) string {
	return func(st []step, i, _ int) string { return f(st[i].ev.Text) }
}

func persona(f func(*sess) string) func([]step, int) string {
	return func(steps []step, cut int) string { return f(newSess(steps, cut)) }
}

// masking keeps all prose and tool inputs and drops tool outputs older than maskWindow steps before the cut.
func masking(steps []step, cut int) string {
	var b strings.Builder
	for i := 0; i < cut; i++ {
		e := steps[i].ev
		switch e.Kind {
		case "user":
			fmt.Fprintf(&b, "[%d] USER: %s\n", i, e.Text)
		case "text":
			fmt.Fprintf(&b, "[%d] ASSISTANT: %s\n", i, e.Text)
		case "tool":
			out := e.Output
			if i < cut-maskWindow {
				out = fmt.Sprintf("[output omitted: %d chars]", len(out))
			}
			fmt.Fprintf(&b, "[%d] TOOL %s %s\n%s\n", i, e.Name, e.Input, out)
		}
	}
	return b.String()
}

func viewPath(root, view, tag string) string { return filepath.Join(root, "views", view, tag+".txt") }

// previousView is the view as last written: under <root>/views, else in its legacy directory.
func previousView(root, view, tag string) (string, bool) {
	paths := []string{viewPath(root, view, tag)}
	if d, ok := legacyDirs[view]; ok {
		paths = append(paths, filepath.Join(root, d, tag+".txt"))
	}
	for _, p := range paths {
		if b, err := os.ReadFile(p); err == nil {
			return string(b), true
		}
	}
	return "", false
}

// tokens returns the view's input-token count from cache or, with a key and outside a dry run, from count_tokens.
func tokens(c *config, text string) (int, bool) {
	path := filepath.Join(c.root, "cache", "tokens", hash([]byte(text), 16)+".json")
	var t struct {
		InputTokens int `json:"input_tokens"`
	}
	if b, err := os.ReadFile(path); err == nil && json.Unmarshal(b, &t) == nil {
		return t.InputTokens, true
	}
	if c.key == "" || c.dryRun {
		return 0, false
	}
	n, err := countTokens(c.key, text)
	if err != nil {
		fmt.Fprintln(os.Stderr, "count_tokens:", err)
		return 0, false
	}
	b, _ := json.Marshal(map[string]int{"input_tokens": n})
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err == nil {
		_ = os.WriteFile(path, b, 0o644)
	}
	return n, true
}

func viewsCmd(c *config) error {
	chars := map[string]map[string]int{}
	toks := map[string]map[string]int{}
	same, differ, fresh := map[string]int{}, map[string][]string{}, map[string]int{}
	var tags []string
	for _, v := range c.views {
		chars[v], toks[v] = map[string]int{}, map[string]int{}
	}
	for _, id := range c.sessions {
		s, err := loadSession(c.root, id)
		if err != nil {
			return err
		}
		tags = append(tags, s.tag)
		for _, v := range c.views {
			text, err := registry[v](s)
			if err != nil {
				fmt.Fprintf(os.Stderr, "%s %s: %v\n", s.tag, v, err)
				continue
			}
			chars[v][s.tag] = len(text)
			switch prev, ok := previousView(c.root, v, s.tag); {
			case !ok:
				fresh[v]++
			case prev == text:
				same[v]++
			default:
				differ[v] = append(differ[v], s.tag)
			}
			if !c.dryRun {
				p := viewPath(c.root, v, s.tag)
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					return err
				}
				if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
					return err
				}
			}
			if n, ok := tokens(c, text); ok {
				toks[v][s.tag] = n
			}
		}
	}
	printSizes("chars", tags, c.views, chars)
	if c.key != "" || hasAny(toks) {
		printSizes("input tokens (count_tokens; blank = not counted)", tags, c.views, toks)
	}
	fmt.Println("\ncompared with the previous file (views/<view>, else the legacy directory):")
	for _, v := range c.views {
		fmt.Printf("  %-9s %d identical, %d differ, %d with no previous file", v, same[v], len(differ[v]), fresh[v])
		if len(differ[v]) > 0 {
			fmt.Printf(" (differ: %s)", strings.Join(differ[v], ", "))
		}
		fmt.Println()
	}
	if c.dryRun {
		fmt.Println("dry run: nothing written")
	} else {
		fmt.Println("views written to", filepath.Join(c.root, "views"))
	}
	return nil
}

func hasAny(m map[string]map[string]int) bool {
	for _, x := range m {
		if len(x) > 0 {
			return true
		}
	}
	return false
}

func printSizes(title string, tags, views []string, m map[string]map[string]int) {
	fmt.Printf("\n%s\n%-24s", title, "session")
	for _, v := range views {
		fmt.Printf(" %9s", v)
	}
	fmt.Println()
	total := map[string]int{}
	for _, t := range tags {
		fmt.Printf("%-24s", t)
		for _, v := range views {
			n, ok := m[v][t]
			total[v] += n
			if ok {
				fmt.Printf(" %9d", n)
			} else {
				fmt.Printf(" %9s", "")
			}
		}
		fmt.Println()
	}
	fmt.Printf("%-24s", "total")
	for _, v := range views {
		fmt.Printf(" %9d", total[v])
	}
	fmt.Println()
}
