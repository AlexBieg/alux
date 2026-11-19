package main

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

var (
	pathTokRe = regexp.MustCompile(`[\w./-]+`)
	extRe     = regexp.MustCompile(`\.[A-Za-z][A-Za-z0-9]{0,5}$`)
	varTokRe  = regexp.MustCompile(`[A-Za-z0-9_][A-Za-z0-9_./:#-]*[A-Za-z0-9_]`)
)

// Below this an identifier is not worth a variable: the name and its definition cost about as much.
const varMinLen = 12

// splitHeader separates the ledger's opening lines, which name the workspace and must stay literal.
func splitHeader(text string) (string, string) {
	var head []string
	rest := text
	for strings.HasPrefix(rest, "Compacted history") || strings.HasPrefix(rest, "Paths are relative") {
		line, after, _ := strings.Cut(rest, "\n")
		head = append(head, line)
		rest = after
	}
	if len(head) == 0 {
		return "", text
	}
	return strings.Join(head, "\n") + "\n", rest
}

// replaceTokens rewrites each match of re through f, skipping a match that continues a URL.
func replaceTokens(text string, re *regexp.Regexp, f func(string) string) string {
	var b strings.Builder
	last := 0
	for _, m := range re.FindAllStringIndex(text, -1) {
		if m[0] > 0 && text[m[0]-1] == ':' {
			continue
		}
		b.WriteString(text[last:m[0]])
		b.WriteString(f(text[m[0]:m[1]]))
		last = m[1]
	}
	b.WriteString(text[last:])
	return b.String()
}

func filePath(tok string) (string, bool) {
	tok = strings.TrimRight(tok, ".")
	if !strings.Contains(tok, "/") || strings.Contains(tok, "//") || strings.HasSuffix(tok, "/") {
		return "", false
	}
	return tok, extRe.MatchString(tok[strings.LastIndexByte(tok, '/')+1:])
}

// shortPaths writes each file path as its shortest suffix that no other path in the ledger shares.
func shortPaths(text string) string {
	head, body := splitHeader(text)
	paths := map[string]bool{}
	for _, tok := range pathTokRe.FindAllString(body, -1) {
		if p, ok := filePath(tok); ok {
			paths[p] = true
		}
	}
	short := map[string]string{}
	for p := range paths {
		parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
		for k := 1; k <= len(parts); k++ {
			s := strings.Join(parts[len(parts)-k:], "/")
			unique := true
			for q := range paths {
				if q != p && (q == s || strings.HasSuffix(q, "/"+s)) {
					unique = false
					break
				}
			}
			if unique {
				short[p] = s
				break
			}
		}
	}
	return head + replaceTokens(body, pathTokRe, func(tok string) string {
		p, ok := filePath(tok)
		if s, found := short[p]; ok && found {
			return s + tok[len(p):]
		}
		return tok
	})
}

// varsAtTop moves each long identifier that repeats enough to pay for its definition into a $N variable
// declared under the header.
func varsAtTop(text string) string {
	head, body := splitHeader(text)
	count := map[string]int{}
	replaceTokens(body, varTokRe, func(tok string) string {
		if len(tok) >= varMinLen {
			count[tok]++
		}
		return tok
	})
	type cand struct {
		tok  string
		gain int
	}
	var cands []cand
	for tok, n := range count {
		name := 4 // "$NN" plus slack
		if gain := n*(len(tok)-name) - (len(tok) + name + 4); gain > 0 && n >= 2 {
			cands = append(cands, cand{tok, gain})
		}
	}
	sort.Slice(cands, func(i, j int) bool {
		return cands[i].gain > cands[j].gain || cands[i].gain == cands[j].gain && cands[i].tok < cands[j].tok
	})
	if len(cands) == 0 {
		return text
	}
	names := map[string]string{}
	var defs strings.Builder
	defs.WriteString("Variables ($N stands for the value given here):\n")
	for i, c := range cands {
		names[c.tok] = fmt.Sprintf("$%d", i+1)
		fmt.Fprintf(&defs, "$%d = %s\n", i+1, c.tok)
	}
	return head + defs.String() + replaceTokens(body, varTokRe, func(tok string) string {
		if n, ok := names[tok]; ok {
			return n
		}
		return tok
	})
}
