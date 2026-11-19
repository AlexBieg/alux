package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// These mirror internal/compact's cleanups, applied to tight views only so older views keep their text.

var (
	fetchedRe    = regexp.MustCompile(`(?m)^(https?://\S+) → \S*/(web/[0-9a-f]+/page\.md)`)
	cachedPageRe = regexp.MustCompile(`/\.cache/alux/web/[0-9a-f]+/page\.md$`)
)

func pageTargets(steps []step, ls []lstep) {
	url := map[string]string{}
	for _, s := range steps {
		if s.ev.Name == "web_fetch" {
			for _, m := range fetchedRe.FindAllStringSubmatch(s.ev.Output, -1) {
				url[m[2]] = m[1]
			}
		}
	}
	for i := range ls {
		if m := cachedPageRe.FindString(ls[i].target); m != "" {
			if u := url[strings.TrimPrefix(m, "/.cache/alux/")]; u != "" {
				ls[i].target = u
			}
		}
	}
}

func tightStatus(edits []lstep, lastCheck string, running, asked bool) string {
	var parts []string
	seen := map[string]bool{}
	for _, l := range edits {
		if l.target != "" {
			seen[l.target] = true
		}
	}
	if len(seen) > 0 {
		parts = append(parts, fmt.Sprintf("edited %d files", len(seen)))
	}
	if lastCheck != "none" {
		parts = append(parts, "last check "+lastCheck)
	}
	if running {
		parts = append(parts, "turn still running at the cut")
	} else if asked {
		parts = append(parts, "reply ended by asking the user")
	}
	return strings.Join(parts, "; ")
}

func turnHead(at, items int, status string) string {
	h := fmt.Sprintf("\n## Turn @%d", at)
	if items > 0 {
		h += fmt.Sprintf(" (%d listed items)", items)
	}
	if status != "" {
		h += " — status: " + status
	}
	return h + "\n"
}

func editResult(input json.RawMessage, output string) string {
	return fmt.Sprintf("TOOL %s %s result:\n%s", inputField(input, "command"), inputField(input, "path"), strings.TrimSpace(output))
}

type liveLine struct {
	at         []string
	tool, rest string
}

func writeRuns(b *strings.Builder, lines []liveLine) {
	for i := 0; i < len(lines); {
		j := i + 1
		for j < len(lines) && lines[j].tool == lines[i].tool {
			j++
		}
		if j-i == 1 {
			fmt.Fprintf(b, "    @%s %s %s\n", strings.Join(lines[i].at, ","), lines[i].tool, lines[i].rest)
			i = j
			continue
		}
		fmt.Fprintf(b, "    %s\n", lines[i].tool)
		for _, l := range lines[i:j] {
			fmt.Fprintf(b, "        - @%s %s\n", strings.Join(l.at, ","), l.rest)
		}
		i = j
	}
}
