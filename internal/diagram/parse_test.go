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
		{"\n%% comment\r\nunknownDiagram\n    \"A\": 1", Unsupported, 3},
		{"\ufeff%% comment\r\ngitGraph\ncommit", Unsupported, 2},
		{"unknownDiagram\n" + strings.Repeat("line\n", 4100), Limit, 4097},
		{"pie\n" + strings.Repeat(" ", 8193), Limit, 2},
		{"pie\n" + strings.Repeat(";", 4096), Limit, 2},
		{"pie\n\x00", Invalid, 0},
		{"pie\n\xff", Invalid, 0},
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

func TestParseDispatchPreservesLineNumbers(t *testing.T) {
	for _, tc := range []struct{ src, label string }{
		{"graph TD\n%% description\nA[Graph] --> B", "Graph"},
		{"flowchart LR\n%% description\nA[Flow] --> B", "Flow"},
		{"sequenceDiagram\n%% description\nA->>B: Test", "Test"},
		{"mindmap\n%% description\n  root((Root))", "Root"},
		{"gantt\n%% description\nPlan :a, 2026-01-01, 1d", "Plan"},
		{"pie\n%% description\n\"Done\": 1", "Done"},
	} {
		src := "\ufeff%% before\r\n\r\n" + strings.ReplaceAll(tc.src, "\n", "\r\n")
		t.Run(strings.Fields(tc.src)[0], func(t *testing.T) {
			m, err := Parse(src)
			if err != nil {
				t.Fatal(err)
			}
			s, err := m.Layout(820, graphMeasure)
			if err != nil {
				t.Fatal(err)
			}
			for _, it := range s.Items {
				if it.Shape == Label && it.Text == tc.label && it.Line == 5 {
					return
				}
			}
			t.Errorf("missing label %q on physical line 5", tc.label)
		})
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
