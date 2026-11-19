// Command compactprobe compares context-compaction views of agent transcripts: each view of a session's
// compacted first half answers the same questions, and a judge grades the answers against reference answers.
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/alexbieg/alux/internal/llm"
)

const (
	defaultRoot = "/Users/alex/.local/state/alux/jobs/out/stubprobe"
	sessionsDir = "/Users/alex/.local/state/alux/sessions"
)

var defaultSessions = []string{"d18e676548ff27e3", "15359fd2c15df19a", "21f2c49c4e8b4731", "93c891e094ce6402", "58ed5cb147c57bdd", "4d00a225e6a0dc63"}

const usage = `usage: compactprobe <command> [flags] [args]

commands:
  views                  write every view per session to <root>/views/<view>/<tag>.txt and print sizes
  score                  answer and judge every view (cached by content), then print results
  report                 print the cached results and save them to <root>/reports/<UTC time>.md
  diff <viewA> <viewB>   list questions whose median verdict differs between two views
  migrate                copy legacy name-keyed answers and verdicts to content-keyed cache files
  coverage               count identifiers reused after the cut that each written view keeps
  layers                 simulate repeated compaction at -budget and print the view's size each time
  ladder                 print each ladder level's size per session and the level picked at each of -budgets

flags:
`

type config struct {
	root     string
	sessions []string
	views    []string
	repeats  int
	dryRun   bool
	key      string
}

func main() {
	fs := flag.NewFlagSet("compactprobe", flag.ExitOnError)
	fs.Usage = func() {
		fmt.Fprint(fs.Output(), usage)
		fs.PrintDefaults()
	}
	root := fs.String("root", defaultRoot, "directory holding summaries, questions, views, cache and reports")
	sessions := fs.String("sessions", strings.Join(defaultSessions, ","), "comma-separated session ids under "+sessionsDir)
	views := fs.String("views", strings.Join(viewNames, ","), "comma-separated views")
	repeats := fs.Int("repeats", 3, "answer and judge each view this many times")
	budget := fs.Int("budget", 200000, "layers: characters of context that trigger a compaction")
	budgets := fs.String("budgets", "12000,24000,48000", "ladder: comma-separated character budgets")
	dryRun := fs.Bool("dry-run", false, "write nothing and make no API calls; views compares, score estimates cost")
	if len(os.Args) < 2 || strings.HasPrefix(os.Args[1], "-") || os.Args[1] == "help" {
		_ = fs.Parse(os.Args[1:])
		fs.Usage()
		os.Exit(2)
	}
	cmd := os.Args[1]
	_ = fs.Parse(os.Args[2:])
	c := &config{root: *root, sessions: split(*sessions), views: split(*views), repeats: max(1, *repeats), dryRun: *dryRun,
		key: llm.APIKey()}
	for _, v := range c.views {
		if registry[v] == nil {
			fail(fmt.Errorf("unknown view %q; known: %s", v, strings.Join(viewNames, ", ")))
		}
	}
	var err error
	switch cmd {
	case "views":
		err = viewsCmd(c)
	case "score":
		err = scoreCmd(c)
	case "report":
		err = reportCmd(c)
	case "diff":
		if fs.NArg() != 2 {
			fail(fmt.Errorf("diff needs two views"))
		}
		err = diffCmd(c, fs.Arg(0), fs.Arg(1))
	case "migrate":
		err = migrateCmd(c)
	case "coverage":
		err = coverageCmd(c)
	case "layers":
		err = layersCmd(c, *budget)
	case "ladder":
		var bs []int
		for _, p := range split(*budgets) {
			n, convErr := strconv.Atoi(p)
			if convErr != nil {
				fail(fmt.Errorf("budgets: %w", convErr))
			}
			bs = append(bs, n)
		}
		err = ladderCmd(c, bs)
	default:
		fs.Usage()
		os.Exit(2)
	}
	if err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "compactprobe:", err)
	os.Exit(1)
}

func split(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

type event struct {
	Kind   string          `json:"kind"`
	Name   string          `json:"name"`
	Input  json.RawMessage `json:"input"`
	Output string          `json:"output"`
	Text   string          `json:"text"`
	Time   string          `json:"time"`
}

type step struct {
	ev     event
	allIDs map[string]bool
}

var tokenRe = regexp.MustCompile(`rec_[0-9a-f]{16}|[\w.~-]*/[\w./-]*\.[a-z]{1,5}\b`)

func ids(s string) map[string]bool {
	m := map[string]bool{}
	for _, t := range tokenRe.FindAllString(s, -1) {
		if len(t) >= 8 {
			m[t] = true
		}
	}
	return m
}

func load(path string) ([]step, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 1<<24)
	var out []step
	for sc.Scan() {
		var e event
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		var full string
		switch e.Kind {
		case "user", "text":
			full = e.Text
		case "tool":
			full = e.Name + " " + string(e.Input) + "\n" + e.Output
		default:
			continue
		}
		if strings.TrimSpace(full) == "" {
			continue
		}
		out = append(out, step{ev: e, allIDs: ids(full)})
	}
	return out, sc.Err()
}

// session is one transcript cut in half; steps [0, cut) are the compacted history every view renders.
type session struct {
	root, tag string
	steps     []step
	cut       int
}

// loadSession cuts at the midpoint, or at N when the id is written id@N.
func loadSession(root, id string) (*session, error) {
	id, at, pinned := strings.Cut(id, "@")
	steps, err := load(filepath.Join(sessionsDir, id+".jsonl"))
	if err != nil {
		return nil, err
	}
	cut := len(steps) / 2
	if pinned {
		n, err := strconv.Atoi(at)
		if err != nil || n < 1 || n > len(steps) {
			return nil, fmt.Errorf("session %s: cut %q is not a step between 1 and %d", id, at, len(steps))
		}
		cut = n
	}
	return &session{root: root, tag: fmt.Sprintf("%s_%d", id, cut), steps: steps, cut: cut}, nil
}

func (s *session) summaryPath() string { return filepath.Join(s.root, "summaries", s.tag+".txt") }
func (s *session) questionsPath() string {
	return filepath.Join(s.root, "qa", s.tag+".questions2.json")
}
