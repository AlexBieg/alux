package ui

import (
	"image/color"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/alexbieg/alux/internal/subagent"
)

// A subagent run is drawn as a crop two rows tall: it grows from seed when the run starts, a sweep
// lights it while it runs, and it wilts if the run fails. Each art row pairs with a mask row whose
// letters colour its cells: l leaf, f fruit, s soil, L leaf on fruit, F fruit on leaf.

type crop struct {
	name, fruit string
	art, mask   [2]string
}

var (
	cropLeaf = lipgloss.Color("#5f875f")
	cropSoil = lipgloss.Color("#875f3a")
)

var crops = []crop{
	{"carrot", "#d78700", [2]string{"  ▚┃▞  ", "  ▜█▛  "}, [2]string{"  lll  ", "  fff  "}},
	{"radish", "#ff5f87", [2]string{" ▗▞┃▚▖ ", "  ▀█▀  "}, [2]string{" lllll ", "  fff  "}},
	{"beet", "#af005f", [2]string{" ▝▚┃▞▘ ", "  ▜█▛  "}, [2]string{" lllll ", "  fff  "}},
	{"corn", "#d7af00", [2]string{" ▝▐█▌▘ ", " ▀▚┃▞▀ "}, [2]string{" lfffl ", " lllll "}},
	{"wheat", "#d7af87", [2]string{" ▚ █ ▞ ", "  ▚┃▞  "}, [2]string{" f f f ", "  fff  "}},
	{"tomato", "#ff5f5f", [2]string{" ▗▄▀▄▖ ", " ▝▀▀▀▘ "}, [2]string{" ffLff ", " fffff "}},
	{"pumpkin", "#d75f00", [2]string{" ▗▄┃▄▖ ", " ▜█▀█▛ "}, [2]string{" fflff ", " fffff "}},
	{"eggplant", "#af87ff", [2]string{"   ▄▛  ", "  ▝██▘ "}, [2]string{"   fl  ", "  ffff "}},
	{"strawberry", "#ff0087", [2]string{"  ▄▀▄  ", "  ▝█▘  "}, [2]string{"  fLf  ", "  fff  "}},
	{"blueberry", "#5f87d7", [2]string{" ▗▚█▞▖ ", "  ▀┃▀  "}, [2]string{" lFlFl ", "  lll  "}},
	{"grapes", "#875fd7", [2]string{" ▀▜█▛  ", "  ▝█▘  "}, [2]string{" lfff  ", "  fff  "}},
	{"sunflower", "#ffd700", [2]string{" ▗▟▀▙▖ ", "  ▚┃▞  "}, [2]string{" ffLff ", "  lll  "}},
	{"cabbage", "#87d787", [2]string{" ▗▄█▄▖ ", " ▝▀▀▀▘ "}, [2]string{" ffFff ", " fffff "}},
	{"pea pod", "#87d700", [2]string{"  ╻    ", " ▝▀▀▀▘ "}, [2]string{"  l    ", " fffff "}},
	{"chili", "#d70000", [2]string{"  ▖┃   ", "   ▜▄▖ "}, [2]string{"  ll   ", "   fff "}},
	{"onion", "#d7af5f", [2]string{"   ┃┃  ", "  ▐█▌  "}, [2]string{"   ll  ", "  fff  "}},
	{"watermelon", "#ff5f87", [2]string{" ▗▄▄▄▖ ", " ▝▀▀▀▘ "}, [2]string{" LLLLL ", " lllll "}},
}

var (
	cropSeed   = crop{art: [2]string{aluxBlank, "  ▂▄▂  "}, mask: [2]string{aluxBlank, "  sss  "}}
	cropSprout = crop{art: [2]string{aluxBlank, "  ▚┃▞  "}, mask: [2]string{aluxBlank, "  lll  "}}
	cropWilted = crop{art: [2]string{"   ┃▀▚ ", "  ▁┃▁  "}, mask: [2]string{"   sss ", "  sss  "}}
)

const (
	// Each growth stage shows this long before the next, so a new run is ripe in half a second.
	cropStage = 250 * time.Millisecond
	// cropLift is how far the sweep's centre lifts a cell's colour towards white.
	cropLift = 0.65
)

func runCrop(run subagent.Run) crop {
	return crops[mix(uint32(run.ID))%uint32(len(crops))]
}

// runCropRows is a run's crop as its two rows and a one-row stand-in, nil when the run shows none.
func (m *Model) runCropRows(run subagent.Run, dim bool) []string {
	c := runCrop(run)
	switch run.State {
	case subagent.Done:
		if _, ok := m.flourishing(run.ID); !ok {
			return nil
		}
	case subagent.Failed:
		c = cropWilted
	default:
		switch age := m.now().Sub(run.Started); {
		case age < cropStage:
			c = cropSeed
		case age < 2*cropStage:
			c = cropSprout
		}
	}
	head := -shimmerReach - 1
	if run.State == subagent.Running && !dim {
		head = int(uint32(m.poseTick)+mix(uint32(run.ID))) % (aluxWide + shimmerGap)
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
	art, mask := []rune(c.art[row]), []rune(c.mask[row])
	var b strings.Builder
	for i := from; i < len(art); i++ {
		cell := string(art[i])
		if dim || mask[i] == ' ' {
			b.WriteString(dimStyle.Render(cell))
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
		b.WriteString(style.Render(cell))
	}
	return b.String()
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
