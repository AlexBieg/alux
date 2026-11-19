package graphview

import (
	"context"
	"io/fs"

	"github.com/goccy/go-graphviz"
)

type noFiles struct{}

func (noFiles) Open(string) (fs.File, error) { return nil, fs.ErrNotExist }

// Graphviz otherwise reads the host disk for images and shape files; no layout here needs a file.
func init() { graphviz.SetFileSystem(noFiles{}) }

// FitPicture draws d within width as cells, each mapped to the node it belongs to: clean dot then routed TD in each direction, a merged LR drawing as the last resort.
// When nothing fits it reports false with the narrowest drawing that was laid out, clean before merged, or an empty Picture.
func FitPicture(ctx context.Context, d Diagram, width int) (Picture, bool) {
	var merged []Placed
	var narrow, narrowMerged *Placed
	narrower := func(best *Placed, p Placed) *Placed {
		if best == nil || p.W < best.W {
			return &p
		}
		return best
	}
	for _, flow := range []Flow{d.Flow, 1 - d.Flow} {
		d.Flow = flow
		for _, routed := range []bool{false, true} {
			if routed && flow != TD {
				continue
			}
			p, err := layout(ctx, d, routed)
			if err != nil {
				continue
			}
			clean, mergeable := p.Clean(), flow == LR && p.clearOfBoxes()
			switch {
			case p.W <= width && clean:
				return Draw(p), true
			case p.W <= width && mergeable:
				merged = append(merged, p)
			case clean:
				narrow = narrower(narrow, p)
			case mergeable:
				narrowMerged = narrower(narrowMerged, p)
			}
		}
	}
	switch {
	case len(merged) > 0:
		return Draw(merged[0]), true
	case narrow != nil:
		return Draw(*narrow), false
	case narrowMerged != nil:
		return Draw(*narrowMerged), false
	}
	return Picture{}, false
}
