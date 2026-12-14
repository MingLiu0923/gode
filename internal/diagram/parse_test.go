package diagram

import (
	"errors"
	"strings"
	"testing"
)

func TestInputLimitsAndDirectives(t *testing.T) {
	for _, tc := range []struct {
		src  string
		kind ErrorKind
		line int
	}{
		{"\n%% no diagram\n", Invalid, 0},
		{"\n%% comment\r\npie\n    \"A\": 1", Unsupported, 3},
		{"%%{init: {theme:'dark'}}%%\nflowchart LR\nA --> B", Unsupported, 1},
		{"flowchart LR\nA --> B\nclick A callback", Unsupported, 3},
		{"flowchart LR\nA[<img src='https://example.org'>]", Unsupported, 2},
		{"sequenceDiagram\n" + strings.Repeat("A->>B: message\n", 5000), Limit, 4097},
		{strings.Repeat("x", 256*1024+1), Limit, 0},
	} {
		_, err := Parse(tc.src)
		var d *Diagnostic
		if !errors.As(err, &d) || d.Kind != tc.kind || d.Line != tc.line {
			t.Errorf("Parse(%.36q) = %#v, want %s at %d", tc.src, err, tc.kind, tc.line)
		}
	}
}

func TestSceneHitUsesGeometryAndPaintOrder(t *testing.T) {
	s := &Scene{Items: []Item{
		{Shape: Box, Bounds: Rect{0, 0, 100, 100}, Line: 1},
		{Shape: Diamond, Bounds: Rect{10, 10, 80, 80}, Line: 2},
		{Shape: Polyline, Points: []Point{{50, 0}, {50, 100}}, Line: 3},
		{Shape: Box, Bounds: Rect{0, 0, 100, 100}},
	}}
	for _, tc := range []struct {
		x, y float32
		line int
	}{{12, 12, 1}, {30, 50, 2}, {51, 45, 3}, {-20, 70, 0}} {
		if hit := s.Hit(tc.x, tc.y); hit.Line != tc.line {
			t.Errorf("hit(%v,%v) = %v, want %v", tc.x, tc.y, hit.Line, tc.line)
		}
	}
}
