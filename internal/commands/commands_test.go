package commands

import (
	"strings"
	"testing"
)

// run drives one command and returns everything it showed. Show and ShowBlock are captured
// unless the caller supplied its own, which is how the two can be told apart.
func run(t *testing.T, name, args string, ctx Context) string {
	t.Helper()
	command, ok := Find(name)
	if !ok {
		t.Fatalf("no command named %q", name)
	}
	var shown []string
	capture := func(text string) { shown = append(shown, text) }
	if ctx.Show == nil {
		ctx.Show = capture
	}
	if ctx.ShowBlock == nil {
		ctx.ShowBlock = capture
	}
	command.Run(ctx, args)
	return strings.Join(shown, "\n")
}

func TestSkillsRoutesItsVerbs(t *testing.T) {
	var ran [2]string
	ended, listed := false, false
	ctx := func() Context {
		return Context{
			Skills:   func() (string, error) { listed = true; return "list", nil },
			RunSkill: func(name, text string) { ran = [2]string{name, text} },
			EndSkill: func() { ended = true },
		}
	}
	run(t, "skills", "run deep-research  how do harnesses check research? ", ctx())
	if ran != [2]string{"deep-research", "how do harnesses check research?"} {
		t.Errorf("run got %q", ran)
	}
	run(t, "skills", "end", ctx())
	if !ended {
		t.Error("end did not close the run")
	}
	if got := run(t, "skills", "strat deep-research", ctx()); listed || !strings.Contains(got, "unknown argument strat") {
		t.Errorf("a typo'd verb must be refused, not listed: %q", got)
	}
	if got := run(t, "skills", "run", ctx()); !strings.Contains(got, "/skills run <name>") {
		t.Errorf("run without a name = %q", got)
	}
}

func values(list []Suggestion) []string {
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = s.Value
	}
	return out
}

func fakeSources(t *testing.T) {
	t.Helper()
	s, l := skillNames, LandCandidates
	t.Cleanup(func() { skillNames, LandCandidates = s, l })
	skillNames = func() []Suggestion { return words("deep-research", "", "record-cleanup", "") }
	LandCandidates = func() []Suggestion { return words("wxpyzons", "pool fix", "lptryswt", "land completion") }
}

func TestCompleteOffersEachArgumentLevel(t *testing.T) {
	fakeSources(t)
	for _, tc := range []struct {
		input string
		start int
		want  string
	}{
		{"/skills ", 8, "run show lanes end"},
		{"/skills run research", 12, "deep-research"},
		{"/skills run deep-research some text", 0, ""},
		{"/prs re", 5, "refresh"},
		{"/land ", 6, "wxpyzons lptryswt"},
		{"/land lp", 6, "lptryswt"},
		{"/land wxpyzons ", 0, ""},
		{"/clear ", 0, ""},
		{"hello /skills ", 0, ""},
	} {
		start, got := Complete(tc.input)
		if strings.Join(values(got), " ") != tc.want || len(got) > 0 && start != tc.start {
			t.Errorf("Complete(%q) = %d %v, want %d %q", tc.input, start, values(got), tc.start, tc.want)
		}
	}
}

// Tab takes the first row, so an exact name must outrank a longer one it prefixes, and a prefix
// must hide substring matches that would otherwise crowd it.
func TestCompleteRanksExactThenPrefixThenSubstring(t *testing.T) {
	got := rank(words("runner", "", "run", "", "rerun", ""), [][]string{{"runner"}, {"run"}, {"rerun"}}, "run")
	if v := values(got); strings.Join(v, " ") != "run runner" {
		t.Errorf("rank = %v, want run before runner and rerun hidden", v)
	}
	got = rank(words("deep-research", ""), [][]string{{"deep-research"}}, "RESEARCH")
	if len(got) != 1 {
		t.Errorf("a substring should match, case-insensitively, when nothing has the prefix: %v", values(got))
	}
}

func TestCompleteOmitsUnconfiguredCommandsButTheyStillRun(t *testing.T) {
	old := Unconfigured
	t.Cleanup(func() { Unconfigured = old })
	Unconfigured = map[string]bool{"prs": true, "land": true, "resume": true}

	_, got := Complete("/")
	for _, s := range got {
		for _, hidden := range []string{"/prs", "/land", "/resume"} {
			if s.Value == hidden {
				t.Errorf("Complete offered %s, which is not configured", hidden)
			}
		}
	}
	if _, got := Complete("/sk"); len(got) != 1 || got[0].Value != "/skills" {
		t.Errorf("a configured command went missing: %v", values(got))
	}
	if out := run(t, "prs", "", Context{}); !strings.Contains(out, "PR tracking is off") {
		t.Errorf("/prs typed in full did not run: %q", out)
	}
}

// An alias that was being typed is what tab should insert, not the canonical name.
func TestCompleteKeepsTheAliasBeingTyped(t *testing.T) {
	if _, got := Complete("/ne"); len(got) != 1 || got[0].Value != "/new" {
		t.Errorf("/ne completed to %v, want /new", values(got))
	}
}

// /prs answers in markdown, which only Show renders and wraps; ShowBlock would print it verbatim.
func TestPRsIsShownAsMarkdown(t *testing.T) {
	var prose, block []string
	command, _ := Find("prs")
	command.Run(Context{
		Show:      func(s string) { prose = append(prose, s) },
		ShowBlock: func(s string) { block = append(block, s) },
		PRs:       func(arg string) (string, error) { return "### acme/web\n\n| PR |\n| --- |\n| #1 |", nil },
	}, "")
	if len(block) != 0 || len(prose) != 1 {
		t.Fatalf("Show got %d, ShowBlock got %d; want the report through Show", len(prose), len(block))
	}
}
