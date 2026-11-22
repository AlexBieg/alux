package markdown

import (
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/rickthegreatest/boxmaid"
)

// glamour draws a fenced block two columns in, so a diagram has that much less room than prose.
const fenceIndent = 2

// diagramMark wraps a drawing's index in the fence glamour renders; chroma would mangle the drawing's own colours.
const diagramMark = "\uE001"

// drawDiagrams swaps each closed mermaid fence for a marked placeholder and returns the coloured drawings
// it stands for, keeping the source when a fence cannot be drawn within width.
func drawDiagrams(md string, width int) (string, []string) {
	if !strings.Contains(md, "mermaid") {
		return md, nil
	}
	var drawings []string
	lines := strings.Split(md, "\n")
	out := make([]string, 0, len(lines))
	for i := 0; i < len(lines); i++ {
		fence, info, ok := openFence(lines[i])
		if !ok {
			out = append(out, lines[i])
			continue
		}
		end := closeFence(lines, i+1, fence)
		if end < 0 {
			// A fence still streaming: everything after it is inside it.
			return strings.Join(append(out, lines[i:]...), "\n"), drawings
		}
		if !strings.EqualFold(info, "mermaid") {
			out = append(out, lines[i:end+1]...)
			i = end
			continue
		}
		if drawing, ok := drawMermaid(strings.Join(lines[i+1:end], "\n"), width-fenceIndent); ok {
			out = append(out, "```text", diagramMark+strconv.Itoa(len(drawings))+diagramMark, "```")
			drawings = append(drawings, drawing)
		} else {
			out = append(out, lines[i:end+1]...)
		}
		i = end
	}
	return strings.Join(out, "\n"), drawings
}

// placeDiagrams replaces each rendered placeholder line with its drawing, every row behind the
// placeholder's own styled prefix so a diagram inside a list or quote keeps its indent.
func placeDiagrams(rendered string, drawings []string) string {
	if len(drawings) == 0 {
		return rendered
	}
	lines := strings.Split(rendered, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		plain := ansi.Strip(line)
		start := strings.Index(plain, diagramMark)
		if start < 0 {
			out = append(out, line)
			continue
		}
		id, _, _ := strings.Cut(plain[start+len(diagramMark):], diagramMark)
		k, err := strconv.Atoi(id)
		if err != nil || k < 0 || k >= len(drawings) {
			out = append(out, line)
			continue
		}
		prefix := ansi.Truncate(line, ansi.StringWidth(plain[:start]), "")
		for _, row := range strings.Split(drawings[k], "\n") {
			out = append(out, prefix+row)
		}
	}
	return strings.Join(out, "\n")
}

func openFence(line string) (fence, info string, ok bool) {
	trimmed := strings.TrimLeft(line, " ")
	if len(line)-len(trimmed) > 3 || len(trimmed) < 3 || (trimmed[0] != '`' && trimmed[0] != '~') {
		return "", "", false
	}
	n := len(trimmed) - len(strings.TrimLeft(trimmed, trimmed[:1]))
	if n < 3 {
		return "", "", false
	}
	info = strings.TrimSpace(trimmed[n:])
	if trimmed[0] == '`' && strings.Contains(info, "`") {
		return "", "", false
	}
	if fields := strings.Fields(info); len(fields) > 0 {
		info = fields[0]
	}
	return trimmed[:n], info, true
}

func closeFence(lines []string, start int, fence string) int {
	for i := start; i < len(lines); i++ {
		trimmed := strings.TrimLeft(lines[i], " ")
		if len(lines[i])-len(trimmed) > 3 || !strings.HasPrefix(trimmed, fence) {
			continue
		}
		if strings.TrimSpace(strings.TrimLeft(trimmed, fence[:1])) == "" {
			return i
		}
	}
	return -1
}

func drawMermaid(src string, width int) (string, bool) {
	return cached("mermaid", src, width, func() (drawing string, ok bool) {
		// A panic in the renderer would take the pane down.
		defer func() {
			if recover() != nil {
				drawing, ok = "", false
			}
		}()
		pic, err := boxmaid.Render(src, boxmaid.Options{Width: max(width, 1)})
		if err != nil {
			return "", false
		}
		drawing = pic.ANSI(boxmaid.DefaultTheme)
		for _, row := range strings.Split(drawing, "\n") {
			if ansi.StringWidth(row) > width {
				return "", false
			}
		}
		drawing = strings.Trim(drawing, "\n")
		if strings.TrimSpace(ansi.Strip(drawing)) == "" {
			return "", false
		}
		return drawing, true
	})
}
