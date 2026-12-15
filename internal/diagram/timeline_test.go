package diagram

import (
	"strconv"
	"strings"
	"testing"
)

func columnScene(t *testing.T, src string, width float32) *Scene {
	t.Helper()
	m, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	s := graphScene(t, m, width)
	for _, it := range s.Items {
		if it.Line == 0 || it.Shape == Polyline {
			continue
		}
		b := it.Bounds
		hit := s.Hit(b.X+b.W/2, b.Y+b.H/2)
		if it.ID == "" || it.Tip == "" || hit.ID != it.ID || hit.Line != it.Line {
			t.Fatalf("item %+v hit %+v", it, hit)
		}
	}
	return s
}

func requireColumnDiagnostic(t *testing.T, src string, kind ErrorKind, line int) {
	t.Helper()
	m, err := Parse(src)
	if d, ok := err.(*Diagnostic); !ok || d.Kind != kind || d.Line != line || m != nil {
		t.Errorf("Parse(%.60q) = %T, %#v, want %s at line %d", src, m, err, kind, line)
	}
}

func requireColumnLimit(t *testing.T, src string) {
	t.Helper()
	m, err := Parse(src)
	if err == nil {
		_, err = m.Layout(450, graphMeasure)
	}
	if d, ok := err.(*Diagnostic); !ok || d.Kind != Limit || d.Line < 1 {
		t.Fatalf("expected a drawing limit on a source line, got %#v", err)
	}
}

func TestTimelinePeriodAndEventLocations(t *testing.T) {
	const src = `timeline
    title 发布
    section 验收
    周五 : 打包
         : 测试
    周一 : 上线`
	for _, w := range []float32{450, 940} {
		s := columnScene(t, src, w)
		labels := map[string]Item{}
		for _, it := range s.Items {
			if it.Shape == Label {
				labels[it.Text] = it
			}
		}
		want := map[string]int{"发布": 2, "验收": 3, "周五": 4, "打包": 4, "测试": 5, "周一": 6, "上线": 6}
		for name, line := range want {
			if labels[name].Line != line {
				t.Errorf("%q on line %d, want %d", name, labels[name].Line, line)
			}
		}
		friday, monday := labels["周五"].Bounds, labels["周一"].Bounds
		group, test := labels["验收"].Bounds, labels["测试"].Bounds
		if friday.X+friday.W > monday.X || group.X > friday.X || group.X+group.W < monday.X+monday.W ||
			test.X != friday.X || test.Y <= labels["打包"].Bounds.Y || labels["上线"].Bounds.X != monday.X {
			t.Fatal("periods must follow source order with events under their own period and a spanning section")
		}
	}
}

func TestTimelineRepeatedPeriodsAndInlineEvents(t *testing.T) {
	s := columnScene(t, "\ufeff%% example\r\nTiMeLiNe\r\n周五 : 检查 : 检查\r\n\r\n%% note\r\n: 检查\r\n周五 : 检查", 180)
	var periods, events []Item
	ids := map[string]bool{}
	for _, it := range s.Items {
		if it.Shape != Label {
			continue
		}
		if ids[it.ID] {
			t.Fatalf("distinct declarations share %q", it.ID)
		}
		ids[it.ID] = true
		switch it.Text {
		case "周五":
			periods = append(periods, it)
		case "检查":
			events = append(events, it)
		}
	}
	if len(periods) != 2 || periods[0].Line != 3 || periods[1].Line != 7 || s.Width <= 180 ||
		len(events) != 4 || events[0].Line != 3 || events[1].Line != 3 || events[2].Line != 6 || events[3].Line != 7 ||
		events[0].Bounds.Y >= events[1].Bounds.Y || events[1].Bounds.Y >= events[2].Bounds.Y || events[2].Bounds.X >= events[3].Bounds.X {
		t.Fatalf("lost source order or continuation: periods=%+v events=%+v", periods, events)
	}
}

func TestTimelineWrapsWithoutLosingEvents(t *testing.T) {
	long := strings.Repeat("打包验收", 15)
	s := columnScene(t, "timeline\nsection "+long+"\n时期\n: "+long+"\n: 完成\nsection 二\n时期 : 复查", 340)
	var text string
	var end, last float32
	for _, it := range s.Items {
		if it.Shape == Label && it.Line == 4 {
			text += it.Text
			end = it.Bounds.Y + it.Bounds.H
		}
		if it.Text == "完成" {
			last = it.Bounds.Y
		}
	}
	if text != long || last <= end || s.HeaderItems == 0 || s.HeaderHeight >= last {
		t.Fatal("wrapped content or final event is missing or covered by the frozen periods")
	}
}

func TestTimelineDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		src  string
		kind ErrorKind
		line int
	}{
		{"timeline TD\nA : one", Unsupported, 1},
		{"timeline\ntitle One\ntitle Two\nA", Unsupported, 3},
		{"timeline\naccTitle: hidden\nA", Unsupported, 2},
		{"timeline\nA : check at 10:30", Unsupported, 2},
		{"timeline\nA : one<br/>two", Unsupported, 2},
		{"timeline\nA : one %% hidden", Unsupported, 2},
		{"timeline\nA : one\nsection B\n: two", Unsupported, 3},
		{"timeline\nsection A\nA : one\nsection B\n: two", Unsupported, 5},
		{"timeline\nsection A\nsection B\nB", Unsupported, 2},
		{"timeline\nsection A\nA\nsection B", Unsupported, 4},
		{"timeline\nsection A\nFirst\nsection A\nSecond", Unsupported, 4},
		{"timeline\nA : **formatted**", Unsupported, 2},
		{"timeline\nA : one\rB : two", Unsupported, 2},
		{"timeline\n: orphan", Invalid, 2},
		{"timeline\nA :", Invalid, 2},
		{"timeline\ntitle Empty", Invalid, 1},
	} {
		requireColumnDiagnostic(t, tc.src, tc.kind, tc.line)
	}
}

func TestTimelineSectionDrawingLimit(t *testing.T) {
	var src strings.Builder
	src.WriteString("timeline\n")
	for i := range 800 {
		src.WriteString("section " + strings.Repeat("S", 240) + strconv.Itoa(i) + "\nA\n")
	}
	requireColumnLimit(t, src.String())
}

func TestTimelineLimitsAndLastEventHit(t *testing.T) {
	src := "timeline\nFriday\n" + strings.Repeat(": event\n", 999) + ": last"
	m, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	s, err := m.Layout(450, graphMeasure)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, it := range s.Items {
		if it.Text == "last" {
			b := it.Bounds
			found = b.Y > 30000 && b.Y+b.H <= s.Height && s.Hit(b.X+b.W/2, b.Y+b.H/2).Line == 1002
		}
	}
	if !found {
		t.Fatalf("last event missing or unreachable, height %v", s.Height)
	}
	requireColumnDiagnostic(t, src+"\n: overflow", Limit, 1003)
	requireColumnDiagnostic(t, "timeline\nA "+strings.Repeat(": e ", 1001), Limit, 2)
	requireColumnDiagnostic(t, "timeline\n"+strings.Repeat("A\n", 1001), Limit, 1002)
}
