// Command routeprobe reruns logged subagent briefs on a chosen model, for comparing its reports with the originals.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/alexbieg/alux/internal/agent"
	"github.com/alexbieg/alux/internal/guardian"
	"github.com/alexbieg/alux/internal/llm"
	"github.com/alexbieg/alux/internal/sandbox"
	"github.com/alexbieg/alux/internal/subagent"
	"github.com/anthropics/anthropic-sdk-go"
)

func main() {
	model := flag.String("model", "", "model every rerun uses")
	out := flag.String("out", "", "directory to write <id>.orig.md and <id>.<model>.md to")
	replace := flag.String("replace", "", "old=new: rewrite a path in each brief that has since moved")
	score := flag.Bool("score", false, "print guardian's tier scores for each brief instead of rerunning it")
	prompts := flag.String("prompts", "", "with -score, a JSON file of named tier prompts to score with beside the default")
	declare := flag.String("declare", "", "a file holding a dispatch field's description: ask the main model, per brief, what value it would give that field")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: routeprobe [-score | -model <model> -out <dir>] [-replace old=new] <dispatch id>...")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() == 0 || (!*score && *declare == "" && (*model == "" || *out == "")) {
		flag.Usage()
		os.Exit(2)
	}
	rewrite := strings.NewReplacer()
	if *replace != "" {
		old, new, ok := strings.Cut(*replace, "=")
		if !ok || old == "" {
			flag.Usage()
			os.Exit(2)
		}
		rewrite = strings.NewReplacer(old, new)
	}
	runner := func() error { return run(*model, *out, rewrite, flag.Args()) }
	switch {
	case *score:
		runner = func() error { return scores(*prompts, rewrite, flag.Args()) }
	case *declare != "":
		runner = func() error { return declares(*declare, rewrite, flag.Args()) }
	}
	if err := runner(); err != nil {
		fmt.Fprintln(os.Stderr, "routeprobe:", err)
		os.Exit(1)
	}
}

func run(model, out string, rewrite *strings.Replacer, ids []string) error {
	briefs, err := load(subagent.DefaultDispatchLog(), ids)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	agents, err := subagent.NewManager(subagent.NewRoster(nil), subagent.Research(), subagent.Coder(nil))
	if err != nil {
		return err
	}
	agents.Transcripts = filepath.Join(out, "transcripts")
	// Every run scores small and small names the model, so it gets the effort routing would give it.
	agents.Routing = func() (subagent.Routing, bool) { return subagent.Routing{Small: model, Medium: model}, true }
	agents.Tier = func(context.Context, string) (map[string]float64, bool) {
		return map[string]float64{guardian.TierSmall: 1}, true
	}
	agents.Guardian = guardian.New(guardian.Config(), func(string) {})
	agents.Sandbox = sandbox.Enabled()
	foreground := false
	// Approves as a detached run does, inside the policy and sandbox; Require stays nil, so anything needing a person is denied.
	approve := agent.Callbacks{Approve: func(context.Context, string, string) bool { return true }}
	for _, id := range ids {
		d := briefs[id]
		if err := os.WriteFile(filepath.Join(out, id+".orig.md"), []byte(d.Report), 0o644); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "%s: %s on %s\n", id, d.Agent, model)
		report, err := agents.DispatchWith(context.Background(), d.Agent, rewrite.Replace(d.Task), rewrite.Replace(d.Context), &foreground, approve)
		if err != nil {
			report = "error: " + err.Error()
		}
		if err := os.WriteFile(filepath.Join(out, id+"."+model+".md"), []byte(report), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// scores prints one line per prompt and brief: prompt name, dispatch id, then the small, medium and large scores.
func scores(promptFile string, rewrite *strings.Replacer, ids []string) error {
	briefs, err := load(subagent.DefaultDispatchLog(), ids)
	if err != nil {
		return err
	}
	prompts := map[string]guardian.TierPrompt{}
	if promptFile != "" {
		data, err := os.ReadFile(promptFile)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(data, &prompts); err != nil {
			return fmt.Errorf("%s: %w", promptFile, err)
		}
	}
	prompts["default"] = guardian.DefaultTierPrompt
	names := slices.Sorted(maps.Keys(prompts))
	judge := guardian.New(guardian.Config(), func(string) {})
	for _, name := range names {
		for _, id := range ids {
			d := briefs[id]
			text := subagent.TierText(d.Agent, rewrite.Replace(d.Task), rewrite.Replace(d.Context))
			s, ok := judge.TierWith(context.Background(), text, prompts[name])
			if !ok {
				return fmt.Errorf("guardian could not score %s with prompt %s", id, name)
			}
			fmt.Printf("%s\t%s\t%.3f\t%.3f\t%.3f\n", name, id, s[guardian.TierSmall], s[guardian.TierMedium], s[guardian.TierLarge])
		}
	}
	return nil
}

// declares prints one line per brief: dispatch id, then the first word of the value the main model would give the field.
func declares(fieldFile string, rewrite *strings.Replacer, ids []string) error {
	field, err := os.ReadFile(fieldFile)
	if err != nil {
		return err
	}
	briefs, err := load(subagent.DefaultDispatchLog(), ids)
	if err != nil {
		return err
	}
	client := llm.Client()
	for _, id := range ids {
		d := briefs[id]
		ask := "You are dispatching this brief to the " + d.Agent + " subagent. The dispatch tool has a field " +
			"described as:\n\n" + strings.TrimSpace(string(field)) + "\n\nWhat value would you give it for this brief? Answer with the value only." +
			"\n\n<brief>\n" + rewrite.Replace(d.Task) + "\n" + rewrite.Replace(d.Context) + "\n</brief>"
		msg, err := client.Messages.New(context.Background(), anthropic.MessageNewParams{
			Model:     anthropic.Model(llm.Model()),
			MaxTokens: 400,
			Messages:  []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock(ask))},
		})
		if err != nil {
			return fmt.Errorf("%s: %w", id, err)
		}
		answer := "?"
		for _, b := range msg.Content {
			if words := strings.Fields(b.Text); b.Type == "text" && len(words) > 0 {
				answer = strings.ToLower(strings.Trim(words[0], ".,!*"))
			}
		}
		fmt.Printf("%s\t%s\n", id, answer)
	}
	return nil
}

// load finds each id in the dispatch log, refusing skill runs, whose brief lives in inputs Dispatch cannot bind.
func load(path string, ids []string) (map[string]subagent.Dispatch, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	found := map[string]subagent.Dispatch{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for sc.Scan() {
		var d subagent.Dispatch
		if json.Unmarshal(sc.Bytes(), &d) == nil && want[d.ID] {
			found[d.ID] = d
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	for _, id := range ids {
		d, ok := found[id]
		switch {
		case !ok:
			return nil, fmt.Errorf("dispatch %s is not in %s", id, path)
		case len(d.Inputs) > 0:
			return nil, fmt.Errorf("dispatch %s is a skill run; routeprobe replays plain briefs only", id)
		}
	}
	return found, nil
}
