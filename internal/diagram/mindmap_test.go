package diagram

import (
	"strings"
	"testing"
)

const projectTree = `mindmap
    root((版本计划))
        本地预览
            源码
            分栏
        工单
            估时
            变更历史`

func TestMindmapUnsupportedSyntax(t *testing.T) {
	var deep strings.Builder
	for i := range 35 {
		deep.WriteString(strings.Repeat("  ", i+1) + "x\n")
	}
	for _, body := range []string{
		"  root\n  another", "  root\n    ::icon(fa fa-car)",
		"  root\n    child:::css", "  root\n    [bad", "  <script>",
		deep.String(),
	} {
		if _, err := parseMindmap("mindmap\n" + body); err == nil {
			t.Errorf("rendered malformed or unsupported input %.60q", body)
		}
	}
}

func TestMindmapOrderAndLines(t *testing.T) {
	m, err := parseMindmap("\n%% comment\n" + projectTree)
	if err != nil {
		t.Fatal(err)
	}
	for _, width := range []float32{450, 940} {
		scene := graphScene(t, m, width)
		nodes := map[string]Item{}
		links := 0
		for _, it := range scene.Items {
			switch it.Shape {
			case Label:
				nodes[it.Text] = it
			case Polyline:
				links++
			}
		}
		if len(nodes) != 7 || links != 6 || nodes["版本计划"].Line != 4 || nodes["变更历史"].Line != 10 {
			t.Fatalf("missing nodes, source lines or connections: %d,%v", links, nodes)
		}
		x := nodes["版本计划"].Bounds.X
		if (nodes["本地预览"].Bounds.X < x) == (nodes["工单"].Bounds.X < x) || nodes["源码"].Bounds.Y >= nodes["分栏"].Bounds.Y || nodes["估时"].Bounds.Y >= nodes["变更历史"].Bounds.Y {
			t.Fatal("sibling ordering or root split lost")
		}
	}
}

func TestMindmapKeepsTallSubtreeCentered(t *testing.T) {
	m, err := parseMindmap("mindmap\n  root((Project))\n    x((负责人和上线时间必须核实))\n      确认\n    y{{复查}}\n      确认")
	if err != nil {
		t.Fatal(err)
	}
	s := graphScene(t, m, 450)
	var parent, leaf float32
	ids := map[string]bool{}
	for _, it := range s.Items {
		if it.Shape == Ellipse && it.Line == 3 {
			parent = it.Bounds.Y + it.Bounds.H/2
		}
		if it.Shape == Label && it.Line == 4 {
			leaf = it.Bounds.Y + it.Bounds.H/2
		}
		if it.Shape == Label && it.Text == "确认" {
			ids[it.ID] = true
		}
	}
	if parent == 0 || parent != leaf || len(ids) != 2 {
		t.Fatalf("children of tall nodes must align and retain unique IDs: parent=%f child=%f ids=%v", parent, leaf, ids)
	}
}
