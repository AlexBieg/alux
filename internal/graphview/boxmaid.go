package graphview

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
	"github.com/rickthegreatest/boxmaid"
)

var mermaidEscapes = strings.NewReplacer("#", "#35;", `"`, "#quot;", "<", "#lt;", ">", "#gt;", "\n", " ")

// BoxmaidPicture draws g with boxmaid, reading each node's box back from the cells' roles.
// It is false when the boxes cannot be paired one-to-one with the nodes.
func BoxmaidPicture(g Diagram) (pic Picture, ok bool) {
	defer func() {
		if recover() != nil {
			pic, ok = Picture{}, false
		}
	}()
	if len(g.Nodes) == 0 {
		return Picture{}, false
	}
	for _, e := range g.Edges {
		if e.From < 0 || e.From >= len(g.Nodes) || e.To < 0 || e.To >= len(g.Nodes) {
			return Picture{}, false
		}
	}
	labels := make([]string, len(g.Nodes))
	for i, n := range g.Nodes {
		labels[i] = nodeText(n)
	}
	drawn, err := boxmaid.Render(mermaidOf(g, labels), boxmaid.Options{})
	if err != nil {
		return Picture{}, false
	}
	groups := borderGroups(drawn)
	if len(groups) != len(g.Nodes) {
		return Picture{}, false
	}
	owners, ok := pairBoxes(drawn, groups, labels, func() (*boxmaid.Picture, error) {
		return boxmaid.Render(mermaidOf(g, probeLabels(labels)), boxmaid.Options{})
	})
	if !ok {
		return Picture{}, false
	}

	boxes := make([]Rect, len(g.Nodes))
	for k, r := range groups {
		boxes[owners[k]] = r
	}
	cells := make([][]Cell, len(drawn.Cells))
	for y, row := range drawn.Cells {
		cells[y] = make([]Cell, len(row))
		for x, c := range row {
			cells[y][x] = Cell{S: c.S, Node: -1}
			for i, b := range boxes {
				if b.contains(x, y) {
					cells[y][x].Node = i
				}
			}
		}
	}
	return Picture{Cells: cells, Boxes: boxes, Diagram: g}, true
}

func mermaidOf(g Diagram, labels []string) string {
	var b strings.Builder
	b.WriteString("flowchart TD\n")
	for i, l := range labels {
		fmt.Fprintf(&b, "  n%d[\"%s\"]\n", i, mermaidEscapes.Replace(l))
	}
	for _, e := range g.Edges {
		arrow := "-->"
		if e.Dashed {
			arrow = "-.->"
		}
		fmt.Fprintf(&b, "  n%d %s n%d\n", e.From, arrow, e.To)
	}
	return b.String()
}

func nodeText(n Node) string { return strings.Join(n.Lines, " ") }

// probeLabels gives each node a label of the same cell widths and spaces as its own, ending in its
// index in upper-case base 36 after lower-case x padding; nil when a label is too short to hold it.
func probeLabels(labels []string) []string {
	out := make([]string, len(labels))
	for i, l := range labels {
		var cells []byte
		for _, r := range l {
			if unicode.IsSpace(r) {
				cells = append(cells, ' ')
				continue
			}
			for range max(ansi.StringWidth(string(r)), 1) {
				cells = append(cells, 'x')
			}
		}
		id := []byte(strings.ToUpper(strconv.FormatInt(int64(i), 36)))
		for p := len(cells) - 1; p >= 0 && len(id) > 0; p-- {
			if cells[p] != ' ' {
				cells[p], id = id[len(id)-1], id[:len(id)-1]
			}
		}
		if len(id) > 0 {
			return nil
		}
		out[i] = string(cells)
	}
	return out
}

func isBorder(p *boxmaid.Picture, x, y int) bool {
	if y < 0 || y >= len(p.Cells) || x < 0 || x >= len(p.Cells[y]) {
		return false
	}
	c := p.Cells[y][x]
	return strings.TrimSpace(c.S) != "" && (c.Role == boxmaid.RoleNode || c.Role == boxmaid.RoleDecision)
}

// borderGroups is the bounding rect of each 4-connected run of border cells, in reading order.
func borderGroups(p *boxmaid.Picture) []Rect {
	seen := map[[2]int]bool{}
	var out []Rect
	for y := range p.Cells {
		for x := range p.Cells[y] {
			if !isBorder(p, x, y) || seen[[2]int{x, y}] {
				continue
			}
			x0, y0, x1, y1 := x, y, x, y
			stack := [][2]int{{x, y}}
			seen[[2]int{x, y}] = true
			for len(stack) > 0 {
				q := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				x0, y0, x1, y1 = min(x0, q[0]), min(y0, q[1]), max(x1, q[0]), max(y1, q[1])
				for _, d := range [][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
					n := [2]int{q[0] + d[0], q[1] + d[1]}
					if isBorder(p, n[0], n[1]) && !seen[n] {
						seen[n] = true
						stack = append(stack, n)
					}
				}
			}
			out = append(out, Rect{X: x0, Y: y0, W: x1 - x0 + 1, H: y1 - y0 + 1})
		}
	}
	return out
}

func inside(p *boxmaid.Picture, r Rect) string {
	var b strings.Builder
	for y := r.Y + 1; y < r.Y+r.H-1; y++ {
		for x := r.X + 1; x < r.X+r.W-1 && x < len(p.Cells[y]); x++ {
			b.WriteString(p.Cells[y][x].S)
		}
		b.WriteByte(' ')
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// pairBoxes gives each group its node by label. Nodes sharing a label are told apart by
// probe, a drawing with unique labels of the same widths, which must place every box alike.
func pairBoxes(p *boxmaid.Picture, groups []Rect, labels []string, probe func() (*boxmaid.Picture, error)) ([]int, bool) {
	byLabel := map[string][]int{}
	for i, l := range labels {
		l = strings.Join(strings.Fields(l), " ")
		byLabel[l] = append(byLabel[l], i)
	}
	owners := make([]int, len(groups))
	shared := false
	for k, r := range groups {
		nodes := byLabel[inside(p, r)]
		switch len(nodes) {
		case 0:
			return nil, false
		case 1:
			owners[k] = nodes[0]
		default:
			shared = true
		}
	}
	if !shared {
		return owners, distinct(owners)
	}
	if probeLabels(labels) == nil {
		return nil, false
	}
	pp, err := probe()
	if err != nil {
		return nil, false
	}
	probed := borderGroups(pp)
	if len(probed) != len(groups) {
		return nil, false
	}
	for k, r := range probed {
		if r != groups[k] {
			return nil, false
		}
		id := inside(pp, r)
		i, err := strconv.ParseInt(id[strings.LastIndexAny(id, " x")+1:], 36, 64)
		if err != nil || int(i) >= len(labels) {
			return nil, false
		}
		owners[k] = int(i)
	}
	return owners, distinct(owners)
}

func distinct(owners []int) bool {
	seen := map[int]bool{}
	for _, o := range owners {
		if seen[o] {
			return false
		}
		seen[o] = true
	}
	return true
}
