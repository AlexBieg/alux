package main

import (
	"fmt"
	"strings"
)

// ladderLevels run finest first; the ladder view is the first whose whole text fits the budget.
var ladderLevels = []string{"ledger2tightrefusals", "tightcov2_12", "turnids", "turnline"}

func init() {
	registry["turnids"] = uniformLevel(turnIDs, "Every turn is shortened to its request, last reply and identifiers; expand a turn's steps for its full text.\n")
	registry["turnline"] = uniformLevel(turnLine, "Every turn is shortened to one line; expand a turn's steps for its full text.\n")
	registry["ladder"] = func(s *session) (string, error) {
		text, _, err := ladderPick(s, lodBudget)
		return text, err
	}
	viewNames = append(viewNames, "turnids", "turnline", "ladder")
}

// uniformLevel applies one turn shortener to every turn of the leader, the newest included.
func uniformLevel(f func(string) string, note string) viewFunc {
	return func(s *session) (string, error) {
		text, err := registry["tightcov2_12"](s)
		if err != nil {
			return "", err
		}
		pre, turns := splitTurns(text)
		var b strings.Builder
		b.WriteString(pre)
		b.WriteString(note)
		for _, t := range turns {
			b.WriteString(f(t))
		}
		return b.String(), nil
	}
}

// ladderPick returns the finest level that fits budget, or the coarsest level when none does.
func ladderPick(s *session, budget int) (string, string, error) {
	var text string
	for _, l := range ladderLevels {
		t, err := registry[l](s)
		if err != nil {
			return "", "", err
		}
		text = t
		if len(t) <= budget {
			return t, l, nil
		}
	}
	return text, ladderLevels[len(ladderLevels)-1] + " (over)", nil
}

// ladderCmd prints each level's size per session and the level the ladder picks at each budget; no API calls.
func ladderCmd(c *config, budgets []int) error {
	fmt.Printf("%-24s", "chars")
	for _, l := range ladderLevels {
		fmt.Printf(" %20s", l)
	}
	for _, b := range budgets {
		fmt.Printf(" %20s", fmt.Sprintf("pick@%d", b))
	}
	fmt.Println()
	for _, id := range c.sessions {
		s, err := loadSession(c.root, id)
		if err != nil {
			return err
		}
		sizes := make([]int, len(ladderLevels))
		for k, l := range ladderLevels {
			t, err := registry[l](s)
			if err != nil {
				return err
			}
			sizes[k] = len(t)
		}
		fmt.Printf("%-24s", s.tag)
		for _, n := range sizes {
			fmt.Printf(" %20d", n)
		}
		for _, b := range budgets {
			pick := ladderLevels[len(ladderLevels)-1] + " (over)"
			for k, n := range sizes {
				if n <= b {
					pick = ladderLevels[k]
					break
				}
			}
			fmt.Printf(" %20s", pick)
		}
		fmt.Println()
	}
	return nil
}
