package main

import (
	"fmt"
	"regexp"
	"strings"
)

var (
	storedRe   = regexp.MustCompile(`Stored (rec_[0-9a-f]{16})`)
	carriedRe  = regexp.MustCompile(`supersedes? (rec_[0-9a-f]{16})|Carried from (rec_[0-9a-f]{16})`)
	jjStateRe  = regexp.MustCompile(`(?m)^(Working copy|Parent commit)[^:]*:( now at:)? ?(.*)$`)
	changeIDRe = regexp.MustCompile(`(?m)^Change ID: ([k-z]{8})`)
	statRe     = regexp.MustCompile(`(?m)^.*\d+ files? changed.*$`)
	ruleRecRe  = regexp.MustCompile(`(?m)^(?:\(\w+\) )?(rec_[0-9a-f]{16}) \[rule about ([^\],]+)[^\]]*\] (.*)$`)
	goDefRe    = regexp.MustCompile(`(?m)\b(?:func (?:\([^)]*\) )?|type )([A-Za-z_]\w*)`)
	grepPathRe = regexp.MustCompile(`^([\w./~-]+\.\w{1,5})[:-]\d+[:-]`)
	prRe       = regexp.MustCompile(`pull/(\d+)|#(\d{5,})`)
	pageRe     = regexp.MustCompile(`(?m)^✓ (.+)\n\s+(https?://\S+)`)
)

func uniq(xs []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range xs {
		if x != "" && !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

// definitions groups Go func/type names in a read or grep output by the file they appear in.
func definitions(l lstep, out string) string {
	byFile := map[string][]string{}
	var order []string
	note := func(file, name string) {
		if _, ok := byFile[file]; !ok {
			order = append(order, file)
		}
		byFile[file] = append(byFile[file], name)
	}
	if l.class == "read" {
		for _, m := range goDefRe.FindAllStringSubmatch(out, -1) {
			note(shortPath(l.target), m[1])
		}
	} else {
		for _, line := range strings.Split(out, "\n") {
			p := grepPathRe.FindStringSubmatch(line)
			if p == nil {
				continue
			}
			for _, m := range goDefRe.FindAllStringSubmatch(line, -1) {
				note(p[1], m[1])
			}
		}
	}
	var parts []string
	for _, f := range order[:min(4, len(order))] {
		names := uniq(byFile[f])
		if len(names) > 10 {
			names = append(names[:10], "…")
		}
		parts = append(parts, f+": "+strings.Join(names, ", "))
	}
	return strings.Join(parts, "; ")
}

func shortPath(p string) string {
	if k := strings.Index(p, "/internal/"); k >= 0 {
		return p[k+1:]
	}
	if k := strings.Index(p, "/cmd/"); k >= 0 {
		return p[k+1:]
	}
	return p
}

// returned is the one-line account of what a step's tool gave back, for v3 views.
func returned(l lstep, s step) string {
	out := s.ev.Output
	var parts []string
	switch {
	case l.tool == "vault_record":
		if m := storedRe.FindStringSubmatch(out); m != nil {
			p := "stored " + m[1]
			var sup []string
			for _, c := range carriedRe.FindAllStringSubmatch(out, -1) {
				sup = append(sup, c[1]+c[2])
			}
			if sup = uniq(sup); len(sup) > 0 {
				p += " (replacing " + strings.Join(sup, ", ") + ")"
			}
			parts = append(parts, p)
		}
	case l.class == "vcs":
		for _, m := range changeIDRe.FindAllStringSubmatch(out, -1) {
			desc := ""
			if k := strings.Index(out, "\n\n    "); k >= 0 {
				desc = short(strings.SplitN(out[k+6:], "\n", 2)[0], 80)
			}
			parts = append(parts, fmt.Sprintf("change %s %q", m[1], desc))
		}
		for _, m := range jjStateRe.FindAllStringSubmatch(out, -1) {
			parts = append(parts, short(m[1]+": "+m[3], 110))
		}
		for _, m := range statRe.FindAllString(out, 2) {
			parts = append(parts, strings.TrimSpace(m))
		}
	case l.class == "github":
		var prs []string
		for _, m := range prRe.FindAllStringSubmatch(out, -1) {
			prs = append(prs, "#"+m[1]+m[2])
		}
		if prs = uniq(prs); len(prs) > 0 {
			parts = append(parts, "PR "+strings.Join(prs, ", "))
		}
	case l.class == "browser":
		if ms := pageRe.FindAllStringSubmatch(out, -1); len(ms) > 0 {
			m := ms[len(ms)-1]
			parts = append(parts, fmt.Sprintf("page %q %s", short(m[1], 60), m[2]))
		}
	case l.class == "read" || l.class == "explore":
		if d := definitions(l, out); d != "" {
			parts = append(parts, "defines "+d)
		}
	}
	return strings.Join(uniq(parts), "; ")
}

// ruleLines returns the rule records a record read matched directly, at most 5, each shown once per view.
func ruleLines(out string, seen map[string]bool) []string {
	var rs []string
	for _, m := range ruleRecRe.FindAllStringSubmatch(out, -1) {
		if strings.HasPrefix(m[0], "(") || seen[m[1]] {
			continue
		}
		seen[m[1]] = true
		rs = append(rs, fmt.Sprintf("%s [rule about %s] %s", m[1], m[2], short(m[3], 200)))
		if len(rs) == 5 {
			break
		}
	}
	return rs
}
