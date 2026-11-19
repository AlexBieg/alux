package main

import (
	"fmt"
	"path/filepath"

	"github.com/alexbieg/alux/internal/compact"
)

// layersCmd simulates repeated single-layer compaction: whenever the view plus the raw steps since the last
// compaction pass budget characters, it rebuilds the view over the whole raw history and prints its size.
func layersCmd(c *config, budget int) error {
	for _, id := range c.sessions {
		steps, err := load(filepath.Join(sessionsDir, id+".jsonl"))
		if err != nil {
			return err
		}
		ev := make([]compact.Event, len(steps))
		for i, st := range steps {
			e := st.ev
			ev[i] = compact.Event{Kind: e.Kind, Name: e.Name, Input: e.Input, Output: e.Output, Text: e.Text}
		}
		fmt.Printf("%s (%d steps, %d raw chars), budget %d\n", id, len(steps), len(render(steps, 0, len(steps))), budget)
		fmt.Println("  n   step   raw so far   view   view/budget")
		view, last, n := 0, 0, 0
		for i := 1; i <= len(steps); i++ {
			if view+len(render(steps, last, i)) <= budget {
				continue
			}
			v, err := compact.Build(ev[:i], workspaceOf(steps, i), filepath.Join(c.root, "cache", "embed", id+"_layers.bin"))
			if err != nil {
				return fmt.Errorf("%s at %d: %w", id, i, err)
			}
			n++
			view, last = len(v), i
			fmt.Printf("  %-3d %-6d %-12d %-6d %.0f%%\n", n, i, len(render(steps, 0, i)), view, 100*float64(view)/float64(budget))
			if view >= budget {
				fmt.Println("  view alone fills the budget; stopping")
				break
			}
		}
	}
	return nil
}
