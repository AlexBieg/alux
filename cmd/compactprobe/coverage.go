package main

import (
	"fmt"
	"os"
	"strings"
)

// coverageCmd prints, per view, how many identifiers reused after the cut appear in the written view; no API calls.
func coverageCmd(c *config) error {
	kept, need := map[string]int{}, 0
	for _, id := range c.sessions {
		s, err := loadSession(c.root, id)
		if err != nil {
			return err
		}
		ws := workspaceOf(s.steps, s.cut)
		ids := reusedAll(s.steps, s.cut)
		need += len(ids)
		fmt.Printf("%-24s %3d ids", s.tag, len(ids))
		for _, v := range c.views {
			raw, err := os.ReadFile(viewPath(c.root, v, s.tag))
			if err != nil {
				return fmt.Errorf("%s %s: %w (run views first)", s.tag, v, err)
			}
			n := 0
			for _, t := range ids {
				if strings.Contains(string(raw), t) || ws != "" && strings.Contains(string(raw), strings.TrimPrefix(t, ws+"/")) {
					n++
				}
			}
			kept[v] += n
			fmt.Printf("  %s %d", v, n)
		}
		fmt.Println()
	}
	for _, v := range c.views {
		fmt.Printf("%-14s %d/%d (%.0f%%)\n", v, kept[v], need, 100*float64(kept[v])/float64(max(1, need)))
	}
	return nil
}
