package diagram

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

const reviewFlow = `flowchart LR
    A[收到工单] --> B{有技术方案吗}
    B -->|有| C[读取文档]
    B -->|没有| D[本地草稿]
    C --> E[确认后执行]
    D --> E`

func graphMeasure(s string, size float32, bold bool) float32 {
	return float32(utf8.RuneCountInString(s)) * size
}

func graphScene(t *testing.T, m Model, width float32) *Scene {
	t.Helper()
	s, err := m.Layout(width, graphMeasure)
	if err != nil {
		t.Fatal(err)
	}
	again, err := m.Layout(width, graphMeasure)
	if err != nil || !reflect.DeepEqual(s, again) {
		t.Fatalf("layout drift after repaint or resize: %v", err)
	}
	for i, it := range s.Items {
		b := it.Bounds
		if b.X < -0.01 || b.Y < -0.01 || b.X+b.W > s.Width+0.01 || b.Y+b.H > s.Height+0.01 {
			t.Fatalf("%q clipped by %.0fx%.0f: %+v", it.Text, s.Width, s.Height, b)
		}
		if it.Shape != Label {
			continue
		}
		if graphMeasure(it.Text, it.FontSize, it.Bold) > b.W+0.01 || it.Line <= 0 {
			t.Fatalf("clipped label or missing source mapping: %+v", it)
		}
		for _, prev := range s.Items[:i] {
			r := prev.Bounds
			if prev.Shape == Label && b.X < r.X+r.W && r.X < b.X+b.W && b.Y < r.Y+r.H && r.Y < b.Y+b.H {
				t.Fatalf("overlapping labels %q, %q", prev.Text, it.Text)
			}
		}
	}
	return s
}

func TestFlowchartBranchAndMerge(t *testing.T) {
	m, err := parseFlowchart(reviewFlow)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []float32{450, 940} {
		scene := graphScene(t, m, w)
		var arrows, diamonds int
		lines := map[string]int{}
		positions := map[string]Rect{}
		for _, it := range scene.Items {
			switch it.Shape {
			case Diamond:
				diamonds++
			case Polyline:
				if it.Arrow && len(it.Points) > 1 {
					arrows++
				}
			case Label:
				lines[it.Text], positions[it.Text] = it.Line, it.Bounds
			}
		}
		want := map[string]int{"收到工单": 2, "有技术方案吗": 2, "有": 3, "没有": 4, "读取文档": 3, "本地草稿": 4, "确认后执行": 5}
		if arrows != 5 || diamonds != 1 || !reflect.DeepEqual(lines, want) {
			t.Fatalf("branch lost edges or labels: %d arrows, %d diamonds, %v", arrows, diamonds, lines)
		}
		if positions["读取文档"].Y >= positions["本地草稿"].Y || positions["收到工单"].X >= positions["确认后执行"].X {
			t.Fatal("lost branch order or LR direction")
		}
	}
}

func TestFlowchartDirectionsAndSourceLines(t *testing.T) {
	for _, d := range []string{"LR", "RL", "BT", "TD", "TB"} {
		m, err := parseFlowchart("\n%% comment\ngraph " + d + "; A((同名)) -.-> B;\n B([同名])\nB ==> C(最后)")
		if err != nil {
			t.Fatal(err)
		}
		scene := graphScene(t, m, 450)
		places := map[int]Rect{}
		var dashed bool
		for _, it := range scene.Items {
			if it.Shape == Label {
				places[it.Line] = it.Bounds
			}
			if it.Shape == Polyline && it.Dashed && it.Arrow {
				dashed = true
			}
		}
		a, c := places[3], places[5]
		if len(places) != 3 || !dashed || (d == "LR" && a.X >= c.X) || (d == "RL" && a.X <= c.X) || (d == "BT" && a.Y <= c.Y) || (strings.HasPrefix(d, "T") && a.Y >= c.Y) {
			t.Fatalf("wrong direction, line mapping or stroke in %s: %v", d, places)
		}
	}
}

func TestFlowchartRetainsDeclarationAndMultipleEdges(t *testing.T) {
	m, err := parseFlowchart("flowchart TD\n A[First]\n A --> BA[Second]\n BA <--> C[Third]\n C --- D")
	if err != nil {
		t.Fatal(err)
	}
	scene := graphScene(t, m, 450)
	var back, bare, first bool
	for _, it := range scene.Items {
		if it.Shape == Label && it.Text == "First" && it.Line == 2 {
			first = true
		}
		if it.Shape == Polyline && it.StartArrow && it.Arrow {
			back = true
		}
		if it.Shape == Polyline && !it.StartArrow && !it.Arrow {
			bare = true
		}
	}
	if !first || !back || !bare {
		t.Fatalf("wrong repeated node declaration or edge style: first=%v double=%v undirected=%v", first, back, bare)
	}
}

func TestFlowchartProcessShapesAndLongLabels(t *testing.T) {
	long := "这里的中文说明必须完整显示，不能裁掉任何一个字"
	m, err := parseFlowchart("graph TD\n A[[" + long + "]] --> B[(数据库)] --> C{{准备}} --> D(((完成)))")
	if err != nil {
		t.Fatal(err)
	}
	scene := graphScene(t, m, 450)
	var cylinders, polygons, rings int
	var wrapped string
	for _, it := range scene.Items {
		switch {
		case it.Line == 2 && it.Shape == Label && it.Tip == long:
			wrapped += it.Text
		case it.Shape == Polygon:
			polygons++
		case it.Shape == Ellipse && it.Bounds.W > it.Bounds.H:
			cylinders++
		case it.Shape == Ellipse && it.Bounds.W == it.Bounds.H:
			rings++
		}
	}
	if wrapped != long || cylinders == 0 || polygons < 2 || rings != 2 {
		t.Fatalf("lost label or shape: %q, caps=%d polygons=%d rings=%d", wrapped, cylinders, polygons, rings)
	}
}

func TestFlowchartUnsupportedSyntax(t *testing.T) {
	for _, body := range []string{
		"A -->", "A --> B\nB --> A", "A --> A",
		"subgraph local\nA --> B\nend",
		"A --> B\nclick A callback", "A --> B\nclassDef c fill:red",
		"A[<script>alert</script>]", "A@{ img: \"https://example.org/image.png\" }",
		"A --> B\nlinkStyle 0 stroke:blue", "A --> B\nstyle A fill:red",
		strings.Repeat("A & ", 500) + "A --> " + strings.Repeat("B & ", 500) + "B",
	} {
		if _, err := parseFlowchart("graph TD\n" + body); err == nil {
			t.Errorf("rendered malformed or unsupported input %.60q", body)
		}
	}
}

func TestFlowchartBoundsDagreExpansion(t *testing.T) {
	// Longest-path puts all sinks on the final rank. Every additional
	// short leaf therefore creates a long chain of dummy vertices.
	var b strings.Builder
	b.WriteString("flowchart TB\n")
	for i := range 80 {
		fmt.Fprintf(&b, "N%d --> N%d\nN0 --> leaf%d\n", i, i+1, i)
	}
	if _, err := parseFlowchart(b.String()); err == nil {
		t.Fatal("unbounded number of intermediate ranks handed to layout")
	}
}

func TestFlowchartWrapsLongEdgeLabels(t *testing.T) {
	label := strings.Repeat("校验字段", 6)
	m, err := parseFlowchart("flowchart LR\nA -->|" + label + "| B")
	if err != nil {
		t.Fatal(err)
	}
	s := graphScene(t, m, 450)
	var got string
	for _, item := range s.Items {
		if item.Shape == Label && item.Tip == label {
			got += item.Text
		}
	}
	if got != label || s.Width > 450 {
		t.Fatalf("edge label %q, total width %v", got, s.Width)
	}
}
