package diagram

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// Check the painted scene, including hit testing of the text, rather than
// relying on the order in which Dagre happens to place its nodes.
func relationScene(t *testing.T, src string, width float32) *Scene {
	t.Helper()
	m, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	s := graphScene(t, m, width)
	for _, it := range s.Items {
		for _, p := range it.Points {
			if !(p.X >= 0 && p.Y >= 0 && p.X <= s.Width && p.Y <= s.Height) {
				t.Fatalf("point outside scene: %+v", it)
			}
		}
		if it.Shape != Label {
			continue
		}
		b := it.Bounds
		hit := s.Hit(b.X+b.W/2, b.Y+b.H/2)
		if it.ID == "" || it.Tip == "" || hit.ID != it.ID || hit.Line != it.Line {
			t.Fatalf("label %+v hit %+v", it, hit)
		}
	}
	return s
}

func relationLabel(t *testing.T, s *Scene, text string, line int) Item {
	t.Helper()
	for _, it := range s.Items {
		if it.Shape == Label && it.Text == text && it.Line == line {
			return it
		}
	}
	t.Fatalf("missing text %q at line %d", text, line)
	return Item{}
}

func TestRelationClassMembersAndInheritance(t *testing.T) {
	const src = "classDiagram\nclass Repo {\n +String name\n +save()\n}\nStore <|-- Repo"
	for _, width := range []float32{280, 900} {
		s := relationScene(t, src, width)
		parent := relationLabel(t, s, "Store", 6)
		relationLabel(t, s, "Repo", 2)
		field := relationLabel(t, s, "+String name", 3)
		method := relationLabel(t, s, "+save()", 4)
		if field.Bounds.Y >= method.Bounds.Y || field.ID == method.ID {
			t.Fatal("fields and methods need distinct rows")
		}
		var marker, shaft Item
		for _, it := range s.Items {
			if it.Line != 6 {
				continue
			}
			switch it.Shape {
			case Polygon:
				marker = it
			case Polyline:
				shaft = it
			}
		}
		if marker.ID == "" || marker.ID != shaft.ID || marker.Fill != Background || len(marker.Points) != 3 {
			t.Fatalf("missing hollow inheritance triangle: %+v", marker)
		}
		tip, base := marker.Points[0], shaft.Points[0]
		if tip.Y <= parent.Bounds.Y || tip.Y >= base.Y || marker.Points[1].Y != base.Y ||
			s.Hit(tip.X, (tip.Y+base.Y)/2).ID != shaft.ID {
			t.Fatalf("triangle must touch Store and stop at shaft: %+v %+v", marker, shaft)
		}
	}
}

func TestRelationERKeysAndCardinality(t *testing.T) {
	for _, pattern := range []string{"--", ".."} {
		s := relationScene(t, "erDiagram\nUSER ||"+pattern+"o{ TASK : owns\nUSER {\n int id PK\n}", 360)
		relationLabel(t, s, "USER", 3)
		relationLabel(t, s, "TASK", 2)
		text := relationLabel(t, s, "owns", 2)
		typ, name, key := relationLabel(t, s, "int", 4), relationLabel(t, s, "id", 4), relationLabel(t, s, "PK", 4)
		if typ.Bounds.X >= name.Bounds.X || name.Bounds.X >= key.Bounds.X || typ.ID != key.ID || key.ID != name.ID {
			t.Fatal("attributes must share a row and keep type/name/key order")
		}
		var bars int
		var shaft, foot, circle bool
		for _, it := range s.Items {
			if it.ID != text.ID || it.Line != 2 {
				continue
			}
			switch {
			case it.Shape == Ellipse:
				b := it.Bounds
				circle = b.Y > text.Bounds.Y && s.Hit(b.X+b.W/2, b.Y+b.H/2).ID == text.ID
			case it.Shape == Polyline:
				p := it.Points
				if len(p) == 2 && p[0].Y == p[1].Y && p[0].Y < text.Bounds.Y {
					bars++
				}
				if len(p) == 3 && p[0].Y == p[2].Y && p[1].Y > text.Bounds.Y && p[1].Y < p[0].Y {
					foot = true
				}
				if p[0].Y < text.Bounds.Y && p[len(p)-1].Y > text.Bounds.Y {
					shaft = it.Dashed == (pattern == "..")
				}
			}
		}
		if !shaft || bars != 2 || !foot || !circle {
			t.Fatalf("bad %s relationship, shaft=%t bars=%d foot=%t circle=%t", pattern, shaft, bars, foot, circle)
		}
	}
}

func TestRelationStateReverseTransitions(t *testing.T) {
	const src = "stateDiagram-v2\n[*] --> Idle\nIdle --> Busy : start\nBusy --> Idle : done\nIdle --> [*]"
	for _, width := range []float32{270, 940} {
		s := relationScene(t, src, width)
		relationLabel(t, s, "Idle", 2)
		relationLabel(t, s, "Busy", 3)
		start, done := relationLabel(t, s, "start", 3), relationLabel(t, s, "done", 4)
		if start.ID == done.ID || start.Bounds.X == done.Bounds.X {
			t.Fatal("reverse transitions need independent routes")
		}
		ends := map[int]string{}
		arrows := map[int]Item{}
		for _, it := range s.Items {
			switch it.Shape {
			case Ellipse:
				ends[it.Line] = it.ID
			case Polygon:
				arrows[it.Line] = it
			}
		}
		if ends[2] == "" || ends[5] == "" || ends[2] == ends[5] {
			t.Fatalf("[*] endpoints merged: %+v", ends)
		}
		if len(arrows) != 4 || arrows[3].ID != start.ID || arrows[4].ID != done.ID ||
			arrows[3].Points[0].Y <= start.Bounds.Y || arrows[4].Points[0].Y >= done.Bounds.Y {
			t.Fatalf("lost or reversed transition: %+v", arrows)
		}
	}
}

func TestRelationDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		src  string
		kind ErrorKind
		line int
	}{
		{"classDiagram\nnamespace X {\nclass A\n}", Unsupported, 2},
		{"classDiagram\nclass List~T~", Unsupported, 2},
		{"classDiagram\nA <|--|> B", Unsupported, 2},
		{"classDiagram\nclass Foo {\n int x", Invalid, 2},
		{"erDiagram\nsubgraph X\n A\nend", Unsupported, 2},
		{"erDiagram\nUSER[Person]\nUSER[Other]", Unsupported, 3},
		{"erDiagram\nA ||--|{ B : \"unfinished", Invalid, 2},
		{"erDiagram\nUSER {\n int id PK", Invalid, 2},
		{"stateDiagram-v2\nstate A {\nB --> C\n}", Unsupported, 2},
		{"stateDiagram-v2\nA --> A : wait", Unsupported, 2},
		{"stateDiagram-v2\n[*] -->", Invalid, 2},
		{"stateDiagram\nA --> B", Unsupported, 1},
	} {
		_, err := Parse(tc.src)
		var d *Diagnostic
		if !errors.As(err, &d) || d.Kind != tc.kind || d.Line != tc.line {
			t.Errorf("Parse(%q) = %#v, want %s at %d", tc.src, err, tc.kind, tc.line)
		}
	}
}

func TestRelationLimits(t *testing.T) {
	for _, tc := range []struct{ header, node, edge string }{
		{"classDiagram", "class N%d", "A --> B"},
		{"erDiagram", "N%d", "A ||--o{ B : owns"},
		{"stateDiagram-v2", "N%d", "A --> B"},
	} {
		var nodes strings.Builder
		for i := range MaxNodes {
			fmt.Fprintf(&nodes, "\n"+tc.node, i)
		}
		for _, pair := range [][2]string{
			{tc.header + nodes.String(), fmt.Sprintf(tc.node, MaxNodes)},
			{tc.header + strings.Repeat("\n"+tc.edge, MaxEdges), tc.edge},
		} {
			if _, err := Parse(pair[0]); err != nil {
				t.Errorf("%s at limit: %v", tc.header, err)
			}
			_, err := Parse(pair[0] + "\n" + pair[1])
			var d *Diagnostic
			if !errors.As(err, &d) || d.Kind != Limit || d.Line != strings.Count(pair[0], "\n")+2 {
				t.Errorf("%s past limit: %#v", tc.header, err)
			}
		}
	}
}

func TestRelationClassVisibilityAndRepeatedAssociations(t *testing.T) {
	const src = "\ufeff%% comment\r\nCLASSDIAGRAM\r\ndirection LR\r\nclass File {\r\n#open(path string) bool\r\n%% ignored\r\n-String path\r\n}\r\nFile : ~counter\r\nFile --> User : owns\r\nFile ..> User : owns"
	s := relationScene(t, src, 330)
	method := relationLabel(t, s, "#open(path string) : bool", 5)
	relationLabel(t, s, "-String path", 7)
	field := relationLabel(t, s, "~counter", 9)
	first, last := relationLabel(t, s, "owns", 10), relationLabel(t, s, "owns", 11)
	if method.Bounds.Y <= field.Bounds.Y || first.ID == last.ID {
		t.Fatal("lost member order or duplicate association")
	}
	for _, label := range []Item{first, last} {
		var shaft, arrow bool
		for _, it := range s.Items {
			if it.ID != label.ID || it.Shape != Polyline {
				continue
			}
			p := it.Points
			if p[0].X < label.Bounds.X && p[len(p)-1].X > label.Bounds.X+label.Bounds.W {
				shaft = it.Dashed == (it.Line == 11)
			}
			if len(p) == 3 && p[1].X > p[0].X && p[1].X > p[2].X {
				arrow = true
			}
		}
		if !shaft || !arrow {
			t.Fatalf("lost association on line %d, shaft=%t arrow=%t", label.Line, shaft, arrow)
		}
	}
}

func TestRelationERAliasAndOtherCardinalities(t *testing.T) {
	s := relationScene(t, "\n%% comment\nERDIAGRAM\ndirection RL\nITEM[\"工单 项\"] {\n int task PK, FK \"任务编号\"\n string code UK\n}\nITEM }|..o| TASK : \"assigned to\"", 900)
	entity := relationLabel(t, s, "工单 项", 5)
	relationLabel(t, s, "PK, FK", 6)
	relationLabel(t, s, "任务编号", 6)
	relationLabel(t, s, "UK", 7)
	label := relationLabel(t, s, "assigned to", 9)
	if label.Bounds.X >= entity.Bounds.X {
		t.Fatal("lost right-to-left direction")
	}
	var foot, circle bool
	for _, it := range s.Items {
		if it.ID != label.ID {
			continue
		}
		if it.Shape == Ellipse {
			circle = it.Bounds.X < label.Bounds.X
		}
		if it.Shape == Polyline && len(it.Points) == 3 {
			p := it.Points
			if p[0].X == p[2].X && p[0].X > p[1].X && p[1].X > label.Bounds.X {
				foot = true
			}
		}
	}
	if !foot || !circle {
		t.Fatalf("wrong cardinalities on RL route, foot=%t circle=%t", foot, circle)
	}
}

func TestRelationStateThreeStepReturn(t *testing.T) {
	s := relationScene(t, "%% comment\nSTATEDIAGRAM-V2\nstate \"等待中\" as Idle\n[*] --> Idle\nIdle --> Busy\nBusy --> Ready\nReady --> Idle : retry\nReady --> [*]", 240)
	idle := relationLabel(t, s, "等待中", 3)
	busy := relationLabel(t, s, "Busy", 5)
	retry := relationLabel(t, s, "retry", 7)
	for _, it := range s.Items {
		if it.ID == retry.ID && it.Shape == Polygon && it.Points[0].Y > idle.Bounds.Y && it.Points[0].Y < busy.Bounds.Y {
			return
		}
	}
	t.Fatal("missing return arrow to the earlier state")
}

func TestRelationRejectsAmbiguousSemantics(t *testing.T) {
	for _, tc := range []struct {
		src  string
		line int
	}{
		{"erDiagram\nU[Account]\nV[Account]", 3},
		{"erDiagram\nU[Account]\nAccount ||--o{ V : owns", 3},
		{"erDiagram\nU[\"**Account**\"]", 2},
		{"stateDiagram-v2\n[*] --> A\nroot_start --> B", 3},
		{"stateDiagram-v2\nstate A\nA --> B", 2},
		{"stateDiagram-v2\nA --> B\nB --> B : retry", 3},
		{"classDiagram\nA \"1\" -- \"*\" B", 2},
		{"classDiagram\nclass A {\n +List~String~ tags\n}", 3},
		{"classDiagram\nclass A {\n +count$\n}", 3},
	} {
		_, err := Parse(tc.src)
		var d *Diagnostic
		if !errors.As(err, &d) || d.Kind != Unsupported || d.Line != tc.line {
			t.Errorf("Parse(%q) = %#v, want unsupported at %d", tc.src, err, tc.line)
		}
	}
}

func TestRelationDepthAndGeometryLimits(t *testing.T) {
	for _, tc := range []struct{ header, stmt string }{
		{"stateDiagram-v2", "state X {"},
		{"erDiagram", "subgraph X"},
		{"classDiagram", "namespace X {"},
	} {
		_, err := Parse(tc.header + strings.Repeat("\n"+tc.stmt, MaxDepth+1))
		var d *Diagnostic
		if !errors.As(err, &d) || d.Kind != Limit || d.Line != MaxDepth+2 {
			t.Errorf("%s nesting: %#v", tc.header, err)
		}
	}
	m, err := Parse("classDiagram\nclass A")
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.Layout(400, func(string, float32, bool) float32 { return MaxDimension })
	var d *Diagnostic
	if !errors.As(err, &d) || d.Kind != Limit || d.Line != 2 {
		t.Fatalf("oversized geometry: %#v", err)
	}
}

func TestRelationParallelERMarkersStayOutsideEntities(t *testing.T) {
	s := relationScene(t, "erDiagram"+strings.Repeat("\nA ||--o{ B : owns", 3), 300)
	a, b := relationLabel(t, s, "A", 2), relationLabel(t, s, "B", 2)
	labels := map[string]bool{}
	for line := 2; line <= 4; line++ {
		labels[relationLabel(t, s, "owns", line).ID] = true
	}
	if len(labels) != 3 {
		t.Fatal("repeated relationship labels merged")
	}
	for _, it := range s.Items {
		if !labels[it.ID] {
			continue
		}
		for _, p := range it.Points {
			if p.Y < a.Bounds.Y+a.Bounds.H || p.Y > b.Bounds.Y {
				t.Fatalf("marker on line %d clipped by entity at %+v", it.Line, p)
			}
		}
	}
}

func TestRelationCrowdedEndpointsUseCompatibility(t *testing.T) {
	m, err := Parse("erDiagram" + strings.Repeat("\nA ||--o{ B : owns", 10))
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.Layout(400, graphMeasure)
	var d *Diagnostic
	if !errors.As(err, &d) || d.Kind != Unsupported || d.Line <= 1 {
		t.Fatalf("overlapping endpoint markers: %#v", err)
	}
}

func TestRelationRejectsUnmeasurableEdgeAtSource(t *testing.T) {
	m, err := Parse("classDiagram\nclass A\nclass B\nA --> B : x")
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.Layout(360, func(text string, size float32, bold bool) float32 {
		if text == "x" {
			return MaxDimension
		}
		return graphMeasure(text, size, bold)
	})
	var d *Diagnostic
	if !errors.As(err, &d) || d.Kind != Limit || d.Line != 4 {
		t.Fatalf("edge label geometry must fail at line 4, got %#v", err)
	}
}

func TestRelationStateWrappedItemLimit(t *testing.T) {
	var src strings.Builder
	src.WriteString("stateDiagram-v2")
	// One frame plus 127 wrapped lines, repeated 250 times.
	for i := range 250 {
		fmt.Fprintf(&src, "\nS%03d%s", i, strings.Repeat("a", 123))
	}
	measure := func(text string, _ float32, _ bool) float32 { return float32(len(text) * 90) }
	m, err := Parse(src.String())
	if err != nil {
		t.Fatal(err)
	}
	s, err := m.Layout(260, measure)
	if err != nil || len(s.Items) != MaxItems {
		t.Fatalf("at item limit: %v", err)
	}
	m, err = Parse(src.String() + "\nExtra")
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.Layout(260, measure)
	var d *Diagnostic
	if !errors.As(err, &d) || d.Kind != Limit || d.Line != 252 {
		t.Fatalf("past item limit: %#v", err)
	}
}

func TestRelationStateSharedFinal(t *testing.T) {
	s := relationScene(t, "stateDiagram-v2\n[*] --> Open\nOpen --> Closed : close\nOpen --> [*] : abort\nClosed --> [*] : finish", 470)
	first, second := relationLabel(t, s, "abort", 4), relationLabel(t, s, "finish", 5)
	var end Rect
	tips := map[string]Point{}
	for _, it := range s.Items {
		if it.Shape == Ellipse && it.Line == 4 && it.Bounds.W > end.W {
			end = it.Bounds
		}
		if it.Shape == Polygon {
			tips[it.ID] = it.Points[0]
		}
	}
	if tips[first.ID] == tips[second.ID] || end.W == 0 {
		t.Fatal("final transitions collapsed")
	}
	for _, id := range []string{first.ID, second.ID} {
		pt := tips[id]
		dx, dy := pt.X-end.X-end.W/2, pt.Y-end.Y-end.H/2
		if delta := dx*dx + dy*dy - end.W*end.W/4; delta < -0.1 || delta > 0.1 {
			t.Fatalf("transition %s misses end circle", id)
		}
	}
}
