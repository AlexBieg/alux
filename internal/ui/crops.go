package ui

import (
	"image/color"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/alexbieg/alux/internal/subagent"
)

// A subagent run is drawn as a crop two rows tall: it grows from seed to unripe when the run starts,
// a sweep lights it while it runs, and it ripens when the run finishes or wilts if it fails. Each art
// row pairs with a mask row whose letters colour its cells: l leaf, f fruit, s soil, L leaf on
// fruit, F fruit on leaf.

type crop struct {
	name, fruit        string
	art, mask          [2]string
	unripe, unripeMask [2]string
}

var (
	cropLeaf = lipgloss.Color("#5f875f")
	cropSoil = lipgloss.Color("#875f3a")
)

type rows = [2]string

// Each crop is its ripe art and mask, then its unripe art and mask.
var crops = []crop{
	{"carrot", "#d78700", rows{"  ▚┃▞  ", "  ▜█▛  "}, rows{"  lll  ", "  fff  "}, rows{"  ▚┃▞  ", "  ▝█▘  "}, rows{"  lll  ", "  fff  "}},
	{"radish", "#ff5f87", rows{" ▗▞┃▚▖ ", "  ▀█▀  "}, rows{" lllll ", "  fff  "}, rows{"  ▚┃▞  ", "   ▀   "}, rows{"  lll  ", "   f   "}},
	{"beet", "#af005f", rows{" ▝▚┃▞▘ ", "  ▜█▛  "}, rows{" lllll ", "  fff  "}, rows{"  ▝┃▘  ", "   ▀   "}, rows{"  lll  ", "   f   "}},
	{"corn", "#d7af00", rows{" ▝▐█▌▘ ", " ▀▚┃▞▀ "}, rows{" lfffl ", " lllll "}, rows{"  ▗█▖  ", " ▀▚┃▞▀ "}, rows{"  lll  ", " lllll "}},
	{"wheat", "#d7af87", rows{" ▚ █ ▞ ", "  ▚┃▞  "}, rows{" f f f ", "  fff  "}, rows{" ▗ ▄ ▖ ", "  ▚┃▞  "}, rows{" l l l ", "  lll  "}},
	{"tomato", "#ff5f5f", rows{" ▗▄▀▄▖ ", " ▝▀▀▀▘ "}, rows{" ffLff ", " fffff "}, rows{"  ▄▀▄  ", "  ▀▀▀  "}, rows{"  lll  ", "  lll  "}},
	{"pumpkin", "#d75f00", rows{" ▗▄┃▄▖ ", " ▜█▀█▛ "}, rows{" fflff ", " fffff "}, rows{"   ┃   ", "  ▐█▌  "}, rows{"   l   ", "  fff  "}},
	{"eggplant", "#af87ff", rows{"   ▄▛  ", "  ▝██▘ "}, rows{"   fl  ", "  ffff "}, rows{"    ▛  ", "   ▜▘  "}, rows{"    l  ", "   ff  "}},
	{"strawberry", "#ff0087", rows{"  ▄▀▄  ", "  ▝█▘  "}, rows{"  fLf  ", "  fff  "}, rows{"   ┃   ", "  ▝█▘  "}, rows{"   l   ", "  lll  "}},
	{"blueberry", "#5f87d7", rows{" ▗▚█▞▖ ", "  ▀┃▀  "}, rows{" lFlFl ", "  lll  "}, rows{" ▗▚┃▞▖ ", "  ▘┃▝  "}, rows{" lllll ", "  flf  "}},
	{"grapes", "#875fd7", rows{" ▀▜█▛  ", "  ▝█▘  "}, rows{" lfff  ", "  fff  "}, rows{" ▀▜▄▖  ", "   ▀   "}, rows{" llll  ", "   l   "}},
	{"sunflower", "#ffd700", rows{" ▗▟▀▙▖ ", "  ▚┃▞  "}, rows{" ffLff ", "  lll  "}, rows{"  ▗▄▖  ", "  ▚┃▞  "}, rows{"  lfl  ", "  lll  "}},
	{"cabbage", "#87d787", rows{" ▗▄█▄▖ ", " ▝▀▀▀▘ "}, rows{" ffFff ", " fffff "}, rows{"  ▗█▖  ", "  ▝▀▘  "}, rows{"  fFf  ", "  fff  "}},
	{"pea pod", "#87d700", rows{"  ╻    ", " ▝▀▀▀▘ "}, rows{"  l    ", " fffff "}, rows{"  ╻    ", "  ▝▀▘  "}, rows{"  l    ", "  fff  "}},
	{"chili", "#d70000", rows{"  ▖┃   ", "   ▜▄▖ "}, rows{"  ll   ", "   fff "}, rows{"   ┃   ", "   ▜▖  "}, rows{"   l   ", "   ll  "}},
	{"onion", "#d7af5f", rows{"   ┃┃  ", "  ▐█▌  "}, rows{"   ll  ", "  fff  "}, rows{"   ┃┃  ", "   ▐▌  "}, rows{"   ll  ", "   ff  "}},
	{"watermelon", "#ff5f87", rows{" ▗▄▄▄▖ ", " ▝▀▀▀▘ "}, rows{" LLLLL ", " lllll "}, rows{"  ▗▄▖  ", "  ▝▀▘  "}, rows{"  LLL  ", "  lll  "}},
}

var (
	cropSeed   = crop{art: [2]string{aluxBlank, "  ▂▄▂  "}, mask: [2]string{aluxBlank, "  sss  "}}
	cropSprout = crop{art: [2]string{aluxBlank, "  ▚┃▞  "}, mask: [2]string{aluxBlank, "  lll  "}}
	cropWilted = crop{art: [2]string{"   ┃▀▚ ", "  ▁┃▁  "}, mask: [2]string{"   sss ", "  sss  "}}
)

const (
	// Each growth stage shows this long before the next, so a new run is grown in ten seconds.
	cropStage = 5 * time.Second
	// cropLift is how far the sweep's centre lifts a cell's colour towards white.
	cropLift = 0.65
)

func runCrop(run subagent.Run) crop {
	return crops[mix(uint32(run.ID))%uint32(len(crops))]
}

// unripened is the crop drawn in its unripe art.
func (c crop) unripened() crop {
	c.art, c.mask = c.unripe, c.unripeMask
	return c
}

// runCropNow is the run's crop at its current stage and the column its sweep is centred on, false
// when the run shows none.
func (m *Model) runCropNow(run subagent.Run, dim bool) (crop, int, bool) {
	c := runCrop(run)
	switch run.State {
	case subagent.Done:
		if _, ok := m.flourishing(run.ID); !ok {
			return crop{}, 0, false
		}
	case subagent.Failed:
		c = cropWilted
	default:
		switch age := m.now().Sub(run.Started); {
		case age < cropStage:
			c = cropSeed
		case age < 2*cropStage:
			c = cropSprout
		default:
			c = c.unripened()
		}
	}
	head := -shimmerReach - 1
	if run.State == subagent.Running && !dim {
		head = int(uint32(m.poseTick)+mix(uint32(run.ID))) % (aluxWide + shimmerGap)
	}
	return c, head, true
}

// runCropRows is a run's crop as its two rows and a one-row stand-in, nil when the run shows none.
func (m *Model) runCropRows(run subagent.Run, dim bool) []string {
	c, head, ok := m.runCropNow(run, dim)
	if !ok {
		return nil
	}
	// The lower row trails the upper by a cell, so the sweep slants across the crop.
	return []string{
		c.paint(0, 0, head, dim),
		c.paint(1, 0, head-1, dim),
		c.paint(1, 1, head-1, dim),
	}
}

// paint draws one row of the crop from column from on, with the sweep centred on column head.
func (c crop) paint(row, from, head int, dim bool) string {
	return strings.Join(c.cells(row, head, dim)[from:], "")
}

// cells is one row of the crop, a styled string per column, with the sweep centred on column head.
func (c crop) cells(row, head int, dim bool) []string {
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
			t = cropLift * float64(shimmerReach+1-d) / float64(shimmerReach+1)
		}
		leaf, fruit, soil := lift(cropLeaf, t), lift(lipgloss.Color(c.fruit), t), lift(cropSoil, t)
		style := lipgloss.NewStyle()
		switch mask[i] {
		case 'l':
			style = style.Foreground(leaf)
		case 'f':
			style = style.Foreground(fruit)
		case 's':
			style = style.Foreground(soil)
		case 'L':
			style = style.Foreground(leaf).Background(fruit)
		case 'F':
			style = style.Foreground(fruit).Background(leaf)
		}
		out[i] = style.Render(cell)
	}
	return out
}

// cropSlot is the slot a run's crop prefers along the foot, picked by its id.
func cropSlot(run subagent.Run) int {
	// The high bits, since mix's low bits barely spread over a handful of slots.
	return int((mix(uint32(run.ID)) >> 16) % uint32(sidebarWide/aluxWide))
}

// fieldLayers are the crops of the running box's runs along the foot from column x, each in the
// first free slot from the one its id picks, their face and feet rows at y: one layer a filled
// cell, so he shows through the gaps.
func (m *Model) fieldLayers(x, y int) []*lipgloss.Layer {
	var layers []*lipgloss.Layer
	taken := make([]bool, sidebarWide/aluxWide)
	free := len(taken)
	for _, run := range m.tileRuns() {
		if free == 0 {
			break
		}
		dim := m.runView != nil && !m.viewing(run)
		c, head, ok := m.runCropNow(run, dim)
		if !ok {
			continue
		}
		slot := cropSlot(run)
		for taken[slot] {
			slot = (slot + 1) % len(taken)
		}
		taken[slot] = true
		free--
		for row := range 2 {
			art := []rune(c.art[row])
			for i, cell := range c.cells(row, head-row, dim) {
				if art[i] != ' ' {
					layers = append(layers, lipgloss.NewLayer(cell).X(x+slot*aluxWide+i).Y(y+row).Z(2))
				}
			}
		}
	}
	return layers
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
