// Package diagram converts supported Mermaid syntax to theme-independent
// geometry. All coordinates and text sizes are in logical pixels at 1x.
package diagram

import "fmt"

type Measure func(text string, size float32, bold bool) float32

type Model interface {
	Layout(width float32, measure Measure) (*Scene, error)
}

const (
	MaxNodes     = 1000
	MaxEdges     = 2000
	MaxDepth     = 32
	MaxItems     = 32000
	MaxDimension = 1_000_000
)

type Point struct{ X, Y float32 }
type Rect struct{ X, Y, W, H float32 }

type Tone uint8

const (
	None Tone = iota // transparent
	Background
	Surface
	Subtle
	Border
	Ink
	Muted
	Accent
	AccentSoft
	OnAccent
	Success
	SuccessSoft
	Warning
	WarningSoft
	Danger
	DangerSoft
	Purple
	PurpleSoft
)

type Shape uint8

const (
	Box Shape = iota // rounded rectangle when Radius > 0
	Ellipse
	Diamond
	Polyline
	Polygon
	Label // single line, vertically centered in Bounds, text color = Fill
)

type Align uint8

const (
	Center Align = iota
	Left
	Right
)

type Item struct {
	Shape                     Shape
	Bounds                    Rect
	Points                    []Point // Polyline, Polygon
	Fill, Stroke              Tone
	StrokeWidth, Radius       float32
	Dashed, Arrow, StartArrow bool
	Text                      string
	FontSize                  float32
	Bold                      bool
	Align                     Align
	ID, Tip                   string
	Line                      int // 1-based in the diagram, zero if unknown
}

type Scene struct {
	Width, Height float32
	Items         []Item // back to front
	// The first HeaderItems form an optional frozen band. Clip them at
	// HeaderHeight: Gantt grid lines also extend into the body.
	HeaderItems  int
	HeaderHeight float32
}

func (s *Scene) Add(items ...Item) { s.Items = append(s.Items, items...) }

func (s *Scene) pinHeader(height float32) {
	s.HeaderItems, s.HeaderHeight = len(s.Items), height
}

type ErrorKind string

const (
	Unsupported ErrorKind = "unsupported"
	Invalid     ErrorKind = "invalid"
	Limit       ErrorKind = "limit"
)

type Diagnostic struct {
	Kind    ErrorKind
	Line    int
	Message string
}

func (e *Diagnostic) Error() string { return e.Message }

func problem(kind ErrorKind, line int, format string, args ...any) error {
	return &Diagnostic{Kind: kind, Line: line, Message: fmt.Sprintf(format, args...)}
}
