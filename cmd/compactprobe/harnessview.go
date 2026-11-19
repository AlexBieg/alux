package main

import (
	"path/filepath"

	"github.com/alexbieg/alux/internal/compact"
)

// The harness view is internal/compact's build of the leader; it should match tightcov2_12 below its first line.
// harnesskeep is the same build with the content keep rules on.
func init() {
	for name, build := range map[string]func([]compact.Event, string, string) (string, error){
		"harness": compact.Build, "harnesskeep": compact.BuildKeeping,
	} {
		registry[name] = func(s *session) (string, error) {
			ev := make([]compact.Event, s.cut)
			for i, st := range s.steps[:s.cut] {
				e := st.ev
				ev[i] = compact.Event{Kind: e.Kind, Name: e.Name, Input: e.Input, Output: e.Output, Text: e.Text}
			}
			return build(ev, workspaceOf(s.steps, s.cut), filepath.Join(s.root, "cache", "embed", s.tag+".bin"))
		}
	}
	viewNames = append(viewNames, "harness", "harnesskeep")
}
