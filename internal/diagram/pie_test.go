package diagram

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestPieHitAndLegend(t *testing.T) {
	m, err := Parse("pie showData title 进度\n    \"完成\" : 3\n    \"待办\" : 1")
	if err != nil {
		t.Fatal(err)
	}
	for _, width := range []float32{260, 850} {
		s := graphScene(t, m, width)
		if s.Width > width {
			t.Fatalf("layout %.1f exceeds available %.1f", s.Width, width)
		}
		var sectors []Item
		labels := map[string]Item{}
		for _, it := range s.Items {
			switch it.Shape {
			case Polygon:
				sectors = append(sectors, it)
			case Label:
				labels[it.Text] = it
			}
		}
		if len(sectors) != 2 || sectors[0].Fill == sectors[1].Fill || labels["进度"].Line != 1 {
			t.Fatalf("missing sectors or title: %d, %v", len(sectors), labels)
		}
		if sectors[0].Points[1] != sectors[1].Points[len(sectors[1].Points)-1] || sectors[0].Points[len(sectors[0].Points)-1] != sectors[1].Points[1] {
			t.Fatal("slices do not share endpoints")
		}
		center := sectors[0].Points[0]
		r := center.Y - sectors[0].Points[1].Y
		if r < 65 || s.Hit(center.X+r, center.Y+r).Line != 0 {
			t.Fatal("pie bounds do not follow the circle")
		}
		for _, q := range []struct {
			dx, dy float32
			line   int
		}{{.3, -.3, 2}, {.3, .3, 2}, {-.3, .3, 2}, {-.3, -.3, 3}, {-.25, .01, 2}, {-.25, -.01, 3}} {
			if got := s.Hit(center.X+q.dx*r, center.Y+q.dy*r); got.Line != q.line || got.ID != sectors[q.line-2].ID || got.Tip == "" {
				t.Errorf("hit (%v,%v) at %d, expected %d", q.dx, q.dy, got.Line, q.line)
			}
		}
		for name, line := range map[string]int{"完成 [3]": 2, "待办 [1]": 3, "75%": 2, "25%": 3} {
			it := labels[name]
			b := it.Bounds
			if it.Line != line || it.ID == "" || s.Hit(b.X+b.W/2, b.Y+b.H/2).ID != sectors[line-2].ID {
				t.Errorf("missing or mismatched %q: %+v", name, it)
			}
		}
		legend := labels["完成 [3]"].Bounds
		if width < 300 && legend.Y < center.Y+r || width > 700 && legend.X < center.X+r {
			t.Fatalf("bad legend placement: %v", legend)
		}
	}
}

func TestPieSizeAndOrder(t *testing.T) {
	for _, tc := range []struct {
		src   string
		shape Shape
		lines []int
	}{
		{"pie\ntitle Unique\n\"only\":1", Ellipse, []int{3}},
		{"pie\n\"First\":2\n\"Second\":5\n\"Third\":2", Polygon, []int{2, 3, 4}},
		{"pie\n\"Tiny\":1\n\"Large\":999", Ellipse, []int{3}},
	} {
		m, err := Parse(tc.src)
		if err != nil {
			t.Fatal(err)
		}
		s := graphScene(t, m, 560)
		i := 0
		tiny := false
		for _, it := range s.Items {
			if it.Shape == tc.shape {
				if i >= len(tc.lines) || it.Line != tc.lines[i] {
					t.Fatalf("slice order changed at %d: line %d", i, it.Line)
				}
				i++
			}
			if it.Shape == Label && it.Text == "Tiny" && it.Line == 2 && strings.Contains(it.Tip, "0.1%") {
				tiny = true
			}
		}
		if i != len(tc.lines) || strings.Contains(tc.src, "Tiny") && !tiny {
			t.Fatalf("missing slices or small legend item for %q", tc.src)
		}
	}
}

func TestPieSmallSharesRemainReadable(t *testing.T) {
	m, err := Parse("pie\n\"small\": 0.1\n\"large\": 79.9\n\"other\": 20")
	if err != nil {
		t.Fatal(err)
	}
	s := graphScene(t, m, 280)
	var small, large bool
	for _, it := range s.Items {
		if it.Shape == Label && it.Align == Right {
			small = small || it.Line == 2 && it.Text == "0.1%"
			large = large || it.Line == 3 && it.Text == "79.9%"
		}
	}
	if !small || !large {
		t.Fatal("missing exact percentage in pie legend")
	}
}

func TestPieMixedCaseHeaderDoesNotChangeLabels(t *testing.T) {
	m, err := Parse("\ufeff%% note\r\nPIE title My Chart\r\n\"GoLang\": 2")
	if err != nil {
		t.Fatal(err)
	}
	s := graphScene(t, m, 380)
	for _, it := range s.Items {
		if it.Shape == Label && it.Text == "GoLang" && it.Line == 3 {
			return
		}
	}
	t.Fatal("header normalization changed the case or line of the data")
}

func TestPiePrecisionDoesNotAddAZeroAngleSector(t *testing.T) {
	m, err := Parse("pie\n\"main\": 1e30\n\"tiny\": 1")
	if err != nil {
		t.Fatal(err)
	}
	s := graphScene(t, m, 450)
	for _, it := range s.Items {
		if it.Shape == Polygon {
			t.Fatal("a rounded total created a degenerate slice")
		}
	}
}

func TestPieDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		src  string
		kind ErrorKind
		line int
	}{
		{"pie\n\"A\":1\n\"A\":2", Unsupported, 3},
		{"pie\n\"zero\":0", Unsupported, 2},
		{"pie\n\"bad\\\"label\":2", Unsupported, 2},
		{"pie\naccTitle: more", Unsupported, 2},
		{"pie\n\"missing: 3", Invalid, 2},
		{"pie\n\"A\": -1", Invalid, 2},
		{"pie\n\"A\": NaN", Invalid, 2},
		{"pie\n\"A\": +Inf", Invalid, 2},
		{"pie\n\"A\": 1e309", Invalid, 2},
		{"pie\n\"A\": 1e308\n\"B\": 1e308", Invalid, 3},
		{"pie title Empty", Invalid, 1},
	} {
		_, err := Parse(tc.src)
		var d *Diagnostic
		if !errors.As(err, &d) || d.Kind != tc.kind || d.Line != tc.line {
			t.Errorf("Parse(%q) = %#v, want %s at %d", tc.src, err, tc.kind, tc.line)
		}
	}
	var b strings.Builder
	b.WriteString("pie")
	for i := range 129 {
		fmt.Fprintf(&b, "\n\"item %d\":1", i)
		if i == 127 {
			m, err := Parse(b.String())
			if err != nil {
				t.Fatal(err)
			}
			s := graphScene(t, m, 270)
			n := 0
			for _, it := range s.Items {
				n += len(it.Points)
			}
			if n == 0 || n > 32768 {
				t.Fatalf("unexpected vertex count %d", n)
			}
		}
	}
	_, err := Parse(b.String())
	var d *Diagnostic
	if !errors.As(err, &d) || d.Kind != Limit || d.Line != 130 {
		t.Fatalf("129th slice: %#v", err)
	}
}
