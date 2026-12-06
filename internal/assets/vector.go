package assets

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"

	"github.com/rynvaro/loreframe/internal/work"
)

const (
	MaxVectorSide   = 1600
	MaxVectorShapes = 80
	MaxVectorGroups = 20
	MaxVectorArgs   = 24 << 10
)

type VectorDrawing struct {
	Groups []VectorGroup `json:"groups"`
}

type VectorGroup struct {
	Name   string        `json:"name"`
	Shapes []VectorShape `json:"shapes"`
}

type VectorShape struct {
	Kind   string    `json:"kind"`
	Color  string    `json:"color"`
	Values []float64 `json:"values"`
}

type vectorBounds struct{ x, y, right, bottom float64 }

var vectorColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// CompileVector accepts drawing primitives, never SVG or arbitrary
// attributes. Every output element and attribute name is host syntax.
func CompileVector(spec GenerationConstraints, drawing VectorDrawing) ([]byte, map[string]work.Rect, error) {
	bad := libraryError("invalid_input")
	if spec.Width < 1 || spec.Width > MaxVectorSide || spec.Height < 1 || spec.Height > MaxVectorSide ||
		len(drawing.Groups) < 1 || len(drawing.Groups) > MaxVectorGroups || len(spec.AnchorNames) > 16 {
		return nil, nil, bad
	}
	var out bytes.Buffer
	fmt.Fprintf(&out, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d">`, spec.Width, spec.Height, spec.Width, spec.Height)
	all := make(map[string]vectorBounds)
	count := 0
	for _, group := range drawing.Groups {
		if !validAnchorName(group.Name) || len(group.Shapes) == 0 {
			return nil, nil, bad
		}
		if _, duplicate := all[group.Name]; duplicate {
			return nil, nil, bad
		}
		var bounds vectorBounds
		out.WriteString("<g>")
		for i, shape := range group.Shapes {
			count++
			if count > MaxVectorShapes || !vectorColor.MatchString(shape.Color) {
				return nil, nil, bad
			}
			rect, ok := encodeShape(&out, shape, float64(spec.Width), float64(spec.Height))
			if !ok {
				return nil, nil, bad
			}
			if i == 0 {
				bounds = rect
			} else {
				bounds = vectorBounds{min(bounds.x, rect.x), min(bounds.y, rect.y), max(bounds.right, rect.right), max(bounds.bottom, rect.bottom)}
			}
		}
		out.WriteString("</g>")
		all[group.Name] = bounds
	}
	out.WriteString("</svg>")
	anchors := make(map[string]work.Rect, len(spec.AnchorNames))
	for _, name := range spec.AnchorNames {
		b, exists := all[name]
		if !exists {
			return nil, nil, bad
		}
		x, y := b.x/float64(spec.Width), b.y/float64(spec.Height)
		rect := work.Rect{X: x, Y: y, Width: b.right/float64(spec.Width) - x, Height: b.bottom/float64(spec.Height) - y}
		if !rect.Valid() {
			return nil, nil, bad
		}
		anchors[name] = rect
	}
	return out.Bytes(), anchors, nil
}

func encodeShape(out *bytes.Buffer, s VectorShape, w, h float64) (vectorBounds, bool) {
	v := s.Values
	for _, n := range v {
		if math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || n > MaxVectorSide {
			return vectorBounds{}, false
		}
	}
	b := vectorBounds{}
	switch s.Kind {
	case "rect":
		if len(v) != 4 || v[2] <= 0 || v[3] <= 0 {
			return b, false
		}
		b = vectorBounds{v[0], v[1], v[0] + v[2], v[1] + v[3]}
		fmt.Fprintf(out, `<rect x="%g" y="%g" width="%g" height="%g" fill="%s"/>`, v[0], v[1], v[2], v[3], s.Color)
	case "ellipse":
		if len(v) != 4 || v[2] <= 0 || v[3] <= 0 {
			return b, false
		}
		b = vectorBounds{v[0] - v[2], v[1] - v[3], v[0] + v[2], v[1] + v[3]}
		fmt.Fprintf(out, `<ellipse cx="%g" cy="%g" rx="%g" ry="%g" fill="%s"/>`, v[0], v[1], v[2], v[3], s.Color)
	case "line":
		if len(v) != 4 || (v[0] == v[2] && v[1] == v[3]) {
			return b, false
		}
		b = vectorBounds{min(v[0], v[2]) - .5, min(v[1], v[3]) - .5, max(v[0], v[2]) + .5, max(v[1], v[3]) + .5}
		fmt.Fprintf(out, `<line x1="%g" y1="%g" x2="%g" y2="%g" stroke="%s" stroke-width="1"/>`, v[0], v[1], v[2], v[3], s.Color)
	case "polygon":
		if len(v) < 6 || len(v) > 32 || len(v)%2 != 0 {
			return b, false
		}
		b = vectorBounds{v[0], v[1], v[0], v[1]}
		var area float64
		out.WriteString(`<polygon points="`)
		for i := 0; i < len(v); i += 2 {
			x, y := v[i], v[i+1]
			next := (i + 2) % len(v)
			area += x*v[next+1] - y*v[next]
			b = vectorBounds{min(b.x, x), min(b.y, y), max(b.right, x), max(b.bottom, y)}
			fmt.Fprintf(out, "%g,%g ", x, y)
		}
		if area == 0 {
			return b, false
		}
		fmt.Fprintf(out, `" fill="%s"/>`, s.Color)
	default:
		return b, false
	}
	return b, b.x >= 0 && b.y >= 0 && b.right <= w && b.bottom <= h
}

func DecodeVector(data []byte) (VectorDrawing, error) {
	var drawing VectorDrawing
	if len(data) > MaxVectorArgs || work.CheckDuplicateKeys(data) != nil {
		return drawing, libraryError("invalid_input")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	// Pointer coordinates distinguish null from an actual zero.
	var wire struct {
		Groups []struct {
			Name   string `json:"name"`
			Shapes []struct {
				Kind   string     `json:"kind"`
				Color  string     `json:"color"`
				Values []*float64 `json:"values"`
			} `json:"shapes"`
		} `json:"groups"`
	}
	if err := dec.Decode(&wire); err != nil || !json.Valid(data) {
		return drawing, libraryError("invalid_input")
	}
	for _, group := range wire.Groups {
		g := VectorGroup{Name: group.Name}
		for _, shape := range group.Shapes {
			s := VectorShape{Kind: shape.Kind, Color: shape.Color}
			for _, n := range shape.Values {
				if n == nil {
					return drawing, libraryError("invalid_input")
				}
				s.Values = append(s.Values, *n)
			}
			g.Shapes = append(g.Shapes, s)
		}
		drawing.Groups = append(drawing.Groups, g)
	}
	return drawing, nil
}
