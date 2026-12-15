package diagram

import (
	"errors"
	"strconv"
	"strings"
	"testing"
)

const xyExample = `xychart
    x-axis [a, b, c]
    y-axis 0 --> 10
    bar [2, 3, 4]
    line [3, 5, 8]`

func TestXYChartPlotsAndHits(t *testing.T) {
	m, err := Parse(xyExample)
	if err != nil {
		t.Fatal(err)
	}
	for _, width := range []float32{150, 820} {
		s := graphScene(t, m, width)
		var bars, points []Item
		var path []Point
		ticks := map[string]float32{}
		for _, it := range s.Items {
			switch {
			case it.Shape == Box && it.Line == 4:
				bars = append(bars, it)
			case it.Shape == Ellipse && it.Line == 5:
				points = append(points, it)
			case it.Shape == Polyline && it.Line == 5:
				path = it.Points
			case it.Shape == Label && it.Line == 3:
				ticks[it.Text] = it.Bounds.Y + it.Bounds.H/2
			}
		}
		if len(bars) != 3 || len(points) != 3 || len(path) != 3 || len(ticks) < 3 || ticks["0"] <= ticks["10"] || ticks["10"] <= 0 {
			t.Fatalf("missing bars, markers, line or y ticks: %d, %d, %v, %v", len(bars), len(points), path, ticks)
		}
		if s.Width <= 150 || bars[0].Fill == points[0].Fill {
			t.Fatalf("categories or series indistinguishable: width=%v", s.Width)
		}
		ids := map[string]bool{}
		for i, cat := range []string{"a", "b", "c"} {
			if i > 0 && path[i].X <= path[i-1].X {
				t.Fatal("category order lost")
			}
			for k, it := range []Item{bars[i], points[i]} {
				b := it.Bounds
				x, y := b.X+b.W/2, b.Y+b.H/2
				hit := s.Hit(x, y)
				value := [2][3]int{{2, 3, 4}, {3, 5, 8}}[k][i]
				if hit.Line != 4+k || hit.ID == "" || ids[hit.ID] || hit.ID != it.ID ||
					!strings.Contains(strings.ToLower(hit.Tip), []string{"bar", "line"}[k]) ||
					!strings.Contains(hit.Tip, cat) || !strings.Contains(hit.Tip, strconv.Itoa(value)) {
					t.Fatalf("wrong data point or source hit: %+v", hit)
				}
				ids[hit.ID] = true
				if k == 0 {
					y = b.Y
				} else if path[i] != (Point{x, y}) {
					t.Fatalf("detached line marker %d", i)
				}
				want := ticks["0"] - float32(value)*(ticks["0"]-ticks["10"])/10
				if x != path[i].X || y < want-.01 || y > want+.01 {
					t.Fatalf("misplaced data at %v,%v, want %v,%v", x, y, path[i].X, want)
				}
			}
		}
		if hit := s.Hit((path[0].X+path[1].X)/2, (path[0].Y+path[1].Y)/2); hit.Line != 5 {
			t.Fatalf("line segment did not hit its own series: %+v", hit)
		}
	}
}

func TestXYChartTitlesAndPhysicalLines(t *testing.T) {
	m, err := Parse("\ufeff%% header\r\nXYChart-Beta\r\n" + `    title "温度记录"
    x-axis "日期" ["第一个工作日", "周六"]
    y-axis "摄氏度" -0.2 --> 0.3
    %% source line
    line "最高温" [-0.1, 0.3]`)
	if err != nil {
		t.Fatal(err)
	}
	for _, width := range []float32{180, 720} {
		s := graphScene(t, m, width)
		labels := map[string]int{}
		var first Item
		for _, it := range s.Items {
			if it.Shape == Label {
				labels[it.Text] = it.Line
				if it.Line == 5 && strings.Contains(it.Text, "00000") {
					t.Fatalf("unreadable tick %s", it.Text)
				}
			}
			if it.Shape == Ellipse && first.Line == 0 {
				first = it
			}
		}
		for name, want := range map[string]int{"温度记录": 3, "日期": 4, "第一个工作日": 4, "周六": 4, "摄氏度": 5, "-0.2": 5, "0.3": 5, "最高温": 7} {
			if labels[name] != want {
				t.Fatalf("missing %q at line %d: %v", name, want, labels)
			}
		}
		if first.Line != 7 || !strings.Contains(first.Tip, "最高温") || !strings.Contains(first.Tip, "第一个工作日") || !strings.Contains(first.Tip, "-0.1") {
			t.Fatalf("named series point: %+v", first)
		}
	}
}

func TestXYChartCompactSeriesAndWrappedLegend(t *testing.T) {
	m, err := Parse(`xychart vertical
	x-axis[A,B]
	line "Temperature" [2,3]
	bar "Estimate" [4,2]
	bar "Estimate" [0,1]`)
	if err != nil {
		t.Fatal(err)
	}
	s := graphScene(t, m, 170)
	legend := map[int]Item{}
	var points, bars int
	for _, it := range s.Items {
		if it.Shape == Label && (it.Text == "Temperature" || it.Text == "Estimate") {
			legend[it.Line] = it
		}
		if it.Shape != Box && it.Shape != Ellipse {
			continue
		}
		b := it.Bounds
		hit := s.Hit(b.X+b.W/2, b.Y+b.H/2)
		if hit.Line != it.Line {
			t.Fatalf("series hidden by another series: got %v want %v", hit, it)
		}
		if it.Shape == Ellipse {
			points++
		} else if hit.Tip != "Estimate" {
			bars++
		}
	}
	if points != 2 || bars != 4 || len(legend) != 3 || legend[4].ID == legend[5].ID || legend[3].Bounds.Y >= legend[5].Bounds.Y {
		t.Fatalf("lost legend, series identity or point: %v, %d bars, %d points", legend, bars, points)
	}
}

func TestXYChartQuotedCategoryBoundaries(t *testing.T) {
	m, err := Parse(`xychart
	title "First quarter"
	x-axis "Month of year" ["Jan, 2026", "Feb, 2026"]
	line "Units sold" [10,20]`)
	if err != nil {
		t.Fatal(err)
	}
	s := graphScene(t, m, 240)
	var names []string
	for _, it := range s.Items {
		if it.Shape == Label && it.Line == 3 {
			names = append(names, it.Text)
		}
	}
	if strings.Join(names, "|") != "Jan, 2026|Feb, 2026|Month of year" {
		t.Fatalf("lost x-axis text or order: %v", names)
	}
}

func TestXYChartDiagnostics(t *testing.T) {
	const axes = "xychart\nx-axis [a,b]\ny-axis 0 --> 10\n"
	for _, tc := range []struct {
		src  string
		kind ErrorKind
		line int
	}{
		{"xychart horizontal\nx-axis [a,b]\nline [1,2]", Unsupported, 1},
		{"xychart\nx-axis 1 --> 3\nline [1,2,3]", Unsupported, 2},
		{"xychart\nx-axis [a,a]\nline [1,2]", Unsupported, 2},
		{"xychart\nx-axis [a,b]\ny-axis 1 --> 1\nline [1,1]", Unsupported, 3},
		{"xychart\nx-axis [a,b]\ny-axis 2 --> 1\nline [1,2]", Unsupported, 3},
		{"xychart\nx-axis [a,b]\ny-axis 0 --> 1 --> 2\nline [1,2]", Unsupported, 3},
		{axes + "bar [1]", Unsupported, 4},
		{axes + "line [1,2,3]", Unsupported, 4},
		{axes + "line [1,]", Unsupported, 4},
		{axes + "bar [1,null]", Unsupported, 4},
		{axes + "line [1 \"first\",2]", Unsupported, 4},
		{axes + "bar [1 \"ignored\",2]", Unsupported, 4},
		{axes + "bar [1,12]", Unsupported, 4},
		{axes + "accTitle: test\nline [1,2]", Unsupported, 4},
		{axes + "title \"Chart:::style\"\nline [1,2]", Unsupported, 4},
		{axes + "title First quarter\nline [1,2]", Unsupported, 4},
		{axes + "bar Units sold [1,2]", Unsupported, 4},
		{"xychart\nx-axis [New York,Seattle]\nline [1,2]", Unsupported, 2},
		{axes + "x-axis [c,d]\nline [1,2]", Unsupported, 4},
		{axes + "y-axis 1 --> 5\nline [1,2]", Unsupported, 4},
		{axes + "bar [1,2]; line [2,1]", Unsupported, 4},
		{axes + "bar [1,NaN]", Invalid, 4},
		{axes + "line [1,+Inf]", Invalid, 4},
		{axes + "line [x,2]", Invalid, 4},
		{axes + "line [1,1e999]", Invalid, 4},
		{axes + "line [1," + strings.Repeat("9", 350) + "]", Invalid, 4},
		{"xychart\n\nx-axis [a]\ny-axis 0 --> Inf\nline [1]", Invalid, 4},
		{"xychart\nx-axis [\"missing]\nline [1]", Invalid, 2},
		{axes + "title\nline [1,2]", Invalid, 4},
		{axes + "title \"" + strings.Repeat("界", 513) + "\"\nline [1,2]", Limit, 4},
		{"xychart\nx-axis [\"" + strings.Repeat("a", 513) + "\"]\nline [1]", Limit, 2},
		{axes + "bar [1]\nline [" + strings.Repeat("3,", 1999) + "3]", Limit, 5},
		{axes, Invalid, 1},
	} {
		_, err := Parse(tc.src)
		var d *Diagnostic
		if !errors.As(err, &d) || d.Kind != tc.kind || d.Line != tc.line {
			t.Errorf("Parse(%.70q) = %#v, want %s at %d", tc.src, err, tc.kind, tc.line)
		}
	}
}

func TestXYChartLayoutDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		src   string
		width float32
		kind  ErrorKind
		line  int
	}{
		{xyExample, MaxDimension, Limit, 2},
		{"xychart\nx-axis [a,b]\ny-axis 10000000000000 --> 10000000000001\nline [10000000000000,10000000000001]", 420, Unsupported, 3},
	} {
		m, err := Parse(tc.src)
		if err != nil {
			t.Fatal(err)
		}
		s, err := m.Layout(tc.width, graphMeasure)
		var d *Diagnostic
		if s != nil || !errors.As(err, &d) || d.Kind != tc.kind || d.Line != tc.line {
			t.Fatalf("expected %s at line %d, got %v, %v", tc.kind, tc.line, s, err)
		}
	}
}

func TestXYChartOriginalPointBudget(t *testing.T) {
	categories := make([]string, 1000)
	for i := range categories {
		categories[i] = strconv.Itoa(i)
	}
	src := "xychart\nx-axis [" + strings.Join(categories, ",") + "]\ny-axis 0 --> 10\nbar [" +
		strings.Repeat("1,", 999) + "1]\nline [" + strings.Repeat("2,", 999) + "2"
	m, err := Parse(src + "]")
	if err != nil {
		t.Fatal(err)
	}
	s, err := m.Layout(420, graphMeasure)
	if err != nil || s.Width <= 420 {
		t.Fatalf("expected wide 2,000-point chart: %v", err)
	}
	var last Rect
	for _, it := range s.Items {
		if it.Shape == Ellipse && it.Line == 5 {
			last = it.Bounds
		}
	}
	if hit := s.Hit(last.X+last.W/2, last.Y+last.H/2); hit.Line != 5 || !strings.Contains(hit.Tip, "999") {
		t.Fatalf("cannot navigate to last point: %+v", hit)
	}
	// The upstream parser silently truncates the 2,001st value.
	_, err = Parse(src + ",3]")
	var d *Diagnostic
	if !errors.As(err, &d) || d.Kind != Limit || d.Line != 5 {
		t.Fatalf("extra point was not counted: %#v", err)
	}
}
