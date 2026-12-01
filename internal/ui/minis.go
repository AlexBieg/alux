package ui

import (
	"image/color"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/alexbieg/alux/internal/subagent"
)

// A subagent run is drawn as a mini alux two rows tall, his face under a small hat in the run's
// colour. Each art row pairs with a mask row whose letters colour its cells: h hat, b body.

type mini struct {
	art, mask [2]string
	hat       color.Color
}

// miniHats are 3-wide cuts of runHats; none is the alux's own, so his stays unique.
var miniHats = []string{"▃▅▃", "▄▄▄", "▁▅▁", "▅▂▅", "▅▃▁", "▂▄▃"}

const (
	miniFace     = " ▝▙█▟▘ "
	miniFaceShut = " ▝███▘ "
	miniCheer    = "▀▝▙█▟▘▀"
	miniBodyMask = " bbbbb "
	// miniLift is how far the sweep's centre lifts a cell's colour towards white.
	miniLift = 0.65
)

// runMini is the run's hat and colour, picked by its id, standing in its running pose.
func runMini(run subagent.Run) mini {
	h := mix(uint32(run.ID))
	hat := "  " + miniHats[(h>>8)%uint32(len(miniHats))] + "  "
	return mini{
		art:  rows{hat, miniFace},
		mask: rows{"  hhh  ", miniBodyMask},
		hat:  lipgloss.Color(hatColors[h%uint32(len(hatColors))]),
	}
}

type rows = [2]string

func (c mini) hatCells() string { return strings.TrimSpace(c.art[0]) }

// cheering is the mini with his arms up, for a run that finished.
func (c mini) cheering() mini {
	c.art[1], c.mask[1] = miniCheer, "bbbbbbb"
	return c
}

// slumped is the mini with his hat slid left and his eyes shut, for a run that failed.
func (c mini) slumped() mini {
	c.art, c.mask = rows{" " + c.hatCells() + "   ", miniFaceShut}, rows{" hhh   ", miniBodyMask}
	return c
}

// runMiniNow is the run's mini in its current pose and the column its sweep is centred on, false
// when the run shows none.
func (m *Model) runMiniNow(run subagent.Run, dim bool) (mini, int, bool) {
	c := runMini(run)
	switch run.State {
	case subagent.Done:
		if _, ok := m.flourishing(run.ID); !ok {
			return mini{}, 0, false
		}
		c = c.cheering()
	case subagent.Failed:
		c = c.slumped()
	}
	head := -shimmerReach - 1
	if run.State == subagent.Running && !dim {
		head = int(uint32(m.poseTick)+mix(uint32(run.ID))) % (aluxWide + shimmerGap)
	}
	return c, head, true
}

// runMiniRows is a run's mini as its two rows and a one-row stand-in, nil when the run shows none.
func (m *Model) runMiniRows(run subagent.Run, dim bool) []string {
	c, head, ok := m.runMiniNow(run, dim)
	if !ok {
		return nil
	}
	// The lower row trails the upper by a cell, so the sweep slants across him.
	return []string{
		c.paint(0, 0, head, dim),
		c.paint(1, 0, head-1, dim),
		c.paint(1, 1, head-1, dim),
	}
}

// paint draws one row of the mini from column from on, with the sweep centred on column head.
func (c mini) paint(row, from, head int, dim bool) string {
	return strings.Join(c.cells(row, head, dim)[from:], "")
}

// cells is one row of the mini, a styled string per column, with the sweep centred on column head.
func (c mini) cells(row, head int, dim bool) []string {
	art, mask := []rune(c.art[row]), []rune(c.mask[row])
	out := make([]string, len(art))
	for i := range art {
		cell := string(art[i])
		if dim || mask[i] == ' ' {
			out[i] = dimStyle.Render(cell)
			continue
		}
		t := 0.0
		if d := abs(i - head); d <= shimmerReach {
			t = miniLift * float64(shimmerReach+1-d) / float64(shimmerReach+1)
		}
		var ink color.Color = mutedColor
		if mask[i] == 'h' {
			ink = c.hat
		}
		out[i] = lipgloss.NewStyle().Foreground(lift(ink, t)).Render(cell)
	}
	return out
}

// lift moves a colour t of the way towards white.
func lift(c color.Color, t float64) color.Color {
	r, g, b, _ := c.RGBA()
	up := func(v uint32) uint8 {
		x := float64(v >> 8)
		return uint8(x + (255-x)*t)
	}
	return color.RGBA{up(r), up(g), up(b), 0xff}
}
