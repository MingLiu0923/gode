package diagram

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

const seqRequest = `sequenceDiagram
    participant IDE as 编辑器
    participant API as 工单服务
    participant DOC as 文档库
    IDE->>+API: 获取工单
    API-->>-IDE: 标题与编号
    IDE->>DOC: 查找技术方案
    alt 有匹配文档
        DOC-->>IDE: 方案链接
    else 暂无文档
        Note over IDE,API: 只创建本地草稿
    end`

func measureSequence(s string, size float32, bold bool) float32 {
	return float32(utf8.RuneCountInString(s)) * size
}

func sequenceScene(t *testing.T, src string, width float32) *Scene {
	t.Helper()
	model, err := parseSequence(src)
	if err != nil {
		t.Fatal(err)
	}
	scene, err := model.Layout(width, measureSequence)
	if err != nil {
		t.Fatal(err)
	}
	if scene.Width <= 0 || scene.Height <= 0 || len(scene.Items) == 0 {
		t.Fatal("empty sequence")
	}
	var labels []Rect
	for _, it := range scene.Items {
		r := it.Bounds
		if r.X < 0 || r.Y < 0 || r.W < 0 || r.H < 0 || r.X+r.W > scene.Width+.1 || r.Y+r.H > scene.Height+.1 {
			t.Fatalf("item %q outside scene %gx%g at %+v", it.Text, scene.Width, scene.Height, r)
		}
		for _, p := range it.Points {
			if p.X < 0 || p.Y < 0 || p.X > scene.Width || p.Y > scene.Height {
				t.Fatalf("line outside scene at %+v", p)
			}
		}
		if it.Shape == Label {
			if r.W+.1 < measureSequence(it.Text, it.FontSize, it.Bold) {
				t.Fatalf("clipped label %q in %+v", it.Text, r)
			}
			for _, q := range labels {
				if r.X < q.X+q.W && q.X < r.X+r.W && r.Y < q.Y+q.H && q.Y < r.Y+r.H {
					t.Fatalf("label %q at %+v overlaps %+v", it.Text, r, q)
				}
			}
			labels = append(labels, r)
		}
	}
	return scene
}

func TestSequenceActivationAndSource(t *testing.T) {
	for _, width := range []float32{450, 940} {
		s := sequenceScene(t, seqRequest, width)
		if s.Width > width {
			t.Fatalf("simple three-actor sequence should fit %g DIPs, got %g", width, s.Width)
		}
		labels := map[string]int{"编辑器": 2, "工单服务": 3, "文档库": 4,
			"获取工单": 5, "标题与编号": 6, "查找技术方案": 7,
			"有匹配文档": 8, "方案链接": 9, "暂无文档": 10, "只创建本地草稿": 11}
		var calls []Item
		var activations []Rect
		for _, it := range s.Items {
			if n, ok := labels[it.Text]; ok {
				if it.Line != n || it.Tip == "" || it.ID == "" {
					t.Fatalf("missing source metadata for %q, got %+v", it.Text, it)
				}
				delete(labels, it.Text)
			}
			if it.Arrow {
				calls = append(calls, it)
			}
			if it.Shape == Box && it.Line == 5 && it.Bounds.H > it.Bounds.W {
				activations = append(activations, it.Bounds)
			}
		}
		if len(labels) != 0 || len(calls) != 4 || len(activations) != 1 {
			t.Fatalf("missing labels %v, arrows %d, activations %v", labels, len(calls), activations)
		}
		send, reply := calls[0], calls[1]
		if send.Dashed || !reply.Dashed || send.Points[0].X >= send.Points[1].X || reply.Points[0].X <= reply.Points[1].X {
			t.Fatal("incorrect request or reply arrow")
		}
		if a := activations[0]; a.Y != send.Points[0].Y || a.Y+a.H != reply.Points[0].Y {
			t.Fatalf("activation does not span request to reply: %+v", a)
		}
	}
}

func TestSequenceImplicitParticipantsAndNestedBlocks(t *testing.T) {
	src := `
%% preceding comment
sequenceDiagram
    actor U as 用户
    autonumber
    U->>Service: 读取
    activate Service
    loop 重试
        alt 需再次读取
            Service->>Service: 验证
        else 使用缓存
            Note right of Service: 返回
        end
    end
    Service-->>U: 完成
    deactivate Service`
	s := sequenceScene(t, src, 450)
	if !reflect.DeepEqual(s, sequenceScene(t, src, 450)) {
		t.Fatal("unstable sequence layout")
	}
	want := map[string]int{"用户": 4, "Service": 6, "重试": 8, "验证": 10, "返回": 12}
	for _, it := range s.Items {
		for name, line := range want {
			if strings.HasSuffix(it.Text, name) && it.Line == line {
				delete(want, name)
			}
		}
		if it.Arrow && it.Line == 10 && len(it.Points) < 4 {
			t.Fatal("missing self-call loop")
		}
	}
	if len(want) > 0 {
		t.Fatalf("missing text or source line: %v", want)
	}
}

func TestSequenceRejectsUnsupportedOrIncomplete(t *testing.T) {
	for _, tc := range []struct {
		body string
		kind ErrorKind
	}{
		{"A->>+B: start", Invalid},
		{"deactivate A", Invalid},
		{"loop repeat\nA->B: hi", Invalid},
		{"else wrong", Invalid},
		{"par a\nA->>B: hi\nand b\nB->>A: hi\nend", Unsupported},
		{"participant A@{type: database}", Unsupported},
		{"link A: Visit @ https://example.org", Unsupported},
		{"A()->>B: dots", Unsupported},
		{strings.Repeat("loop x\n", MaxDepth+1) + "A->>B: hi\n" + strings.Repeat("end\n", MaxDepth+1), Limit},
	} {
		_, err := parseSequence("sequenceDiagram\n" + tc.body)
		var diag *Diagnostic
		if !errors.As(err, &diag) || diag.Kind != tc.kind || diag.Line < 2 {
			t.Errorf("%q: got %+v, want %s diagnostic on offending line", tc.body, err, tc.kind)
		}
	}
}

func TestSequenceInvalidLineAndActivationDepth(t *testing.T) {
	for _, tc := range []struct {
		input string
		line  int
	}{
		{"A->>B: request\ndeactivate B\nA->>B: more", 3},
		{"A->>B: request\nB-->>-A: reply\nA->>B: more", 3},
		{"A->>+B: begin\nB-->>-A: end\ndeactivate B\nA->>B: more", 4},
		{"A->>B: wrap: unsupported\nB->>A: done", 2},
	} {
		_, err := parseSequence("sequenceDiagram\n" + tc.input)
		var d *Diagnostic
		if !errors.As(err, &d) || d.Line != tc.line {
			t.Errorf("wrong offending line for %q, got %#v", tc.input, err)
		}
	}
}

func TestSequenceExplicitActivationEdges(t *testing.T) {
	s := sequenceScene(t, "sequenceDiagram\nA->>B: begin\nactivate B\nB-->>A: done\ndeactivate B", 450)
	var start, end, bar float32
	for _, it := range s.Items {
		switch {
		case it.Arrow && it.Line == 2:
			start = it.Points[1].X
		case it.Arrow && it.Line == 4:
			end = it.Points[0].X
		case it.Shape == Box && it.Line == 3:
			bar = it.Bounds.X
		}
	}
	if start == 0 || start != end || end != bar {
		t.Fatalf("incoming %v and outgoing %v arrows should touch the activation edge at %v", start, end, bar)
	}
}

func TestSequenceArrowVariants(t *testing.T) {
	s := sequenceScene(t, `sequenceDiagram
    title 中文消息
    A->B: one
    B--xA: two
    A<<-->>B: three
    B-)A: four
    Note left of A: other
    Note over B,A: 跨列说明
`, 300)
	segments := make(map[int][]Item)
	for _, item := range s.Items {
		if item.Shape == Polyline && item.Line > 0 {
			segments[item.Line] = append(segments[item.Line], item)
		}
	}
	if len(segments[3]) != 1 || segments[3][0].Arrow || segments[3][0].Dashed ||
		len(segments[4]) != 3 || !segments[4][0].Dashed ||
		len(segments[5]) != 1 || !segments[5][0].StartArrow || !segments[5][0].Arrow || !segments[5][0].Dashed ||
		len(segments[6]) != 2 || segments[6][0].Arrow {
		t.Fatalf("lost Mermaid arrow distinctions: %+v", segments)
	}
}

func TestSequenceLongNoteUsesSpaceBetweenActors(t *testing.T) {
	s := sequenceScene(t, "sequenceDiagram\nA->>B: start\nB->>C: status\nNote over A,C: 请先在本地检查所有前置条件再发出请求", 450)
	if s.Width > 450 {
		t.Fatalf("note fits across the three actors, but diagram is %g DIPs wide", s.Width)
	}
}
