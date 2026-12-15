package diagram

import (
	"strings"
	"testing"
)

func TestJourneyScoreLocationsAndPeople(t *testing.T) {
	const src = `journey
    title 试用
    section 预览
      打开: 5: 甲, 乙
      调整: 2: 甲`
	for _, w := range []float32{450, 940} {
		s := columnScene(t, src, w)
		labels := map[string]Item{}
		for _, it := range s.Items {
			if it.Shape == Label {
				labels[it.Text] = it
			}
		}
		for text, line := range map[string]int{"试用": 2, "预览": 3, "打开": 4, "5": 4, "调整": 5, "2": 5} {
			if labels[text].Line != line {
				t.Errorf("%q on line %d, want %d", text, labels[text].Line, line)
			}
		}
		first, second := labels["打开"], labels["调整"]
		if first.Bounds.X >= second.Bounds.X || labels["5"].Bounds.Y >= labels["2"].Bounds.Y ||
			labels["5"].ID != first.ID || labels["2"].ID != second.ID || !strings.Contains(first.Tip, "乙") {
			t.Fatal("task, score and actor mapping lost")
		}
		var a, b []Tone
		for _, it := range s.Items {
			if it.Shape != Ellipse || it.Bounds.Y >= labels["5"].Bounds.Y {
				continue
			}
			switch it.ID {
			case first.ID:
				a = append(a, it.Fill)
			case second.ID:
				b = append(b, it.Fill)
			}
		}
		if len(a) != 2 || len(b) != 1 || a[0] == a[1] || a[0] != b[0] {
			t.Fatalf("actor assignment %v, %v", a, b)
		}
	}
}

func TestJourneyGroupedTasksAndLegend(t *testing.T) {
	s := columnScene(t, "\ufeff%% user journey\r\nJouRney\r\nsection One\r\nSame: 1: Zoe, Ann, Bob, Eve, Joe, Sue, Tim\r\nsection Two\r\n%% note\r\nSame: 3: Ann\r\nDone: 4", 320)
	var tasks, ann []Item
	for _, it := range s.Items {
		switch it.Text {
		case "Same", "Done":
			tasks = append(tasks, it)
		case "Ann":
			ann = append(ann, it)
		}
	}
	if len(tasks) != 3 || tasks[0].ID == tasks[1].ID || tasks[0].Line != 4 || tasks[1].Line != 7 || tasks[2].Line != 8 ||
		tasks[0].Bounds.W <= tasks[1].Bounds.W || tasks[1].Bounds.X >= tasks[2].Bounds.X || s.Width <= 320 {
		t.Fatalf("incorrect task order or insufficient width for actors: %+v", tasks)
	}
	if len(ann) == 0 || ann[0].Line != 4 || ann[0].ID == tasks[0].ID || ann[0].Bounds.Y >= tasks[0].Bounds.Y {
		t.Fatal("missing shared actor legend with first source line")
	}
}

func TestJourneyMeasuresScoreLabels(t *testing.T) {
	m, err := Parse("journey\nA: 1\nB: 2\nC: 3\nD: 4\nE: 5")
	if err != nil {
		t.Fatal(err)
	}
	measure := func(s string, size float32, bold bool) float32 {
		if s == "5" {
			return 44
		}
		return graphMeasure(s, size, bold)
	}
	s, err := m.Layout(340, measure)
	if err != nil {
		t.Fatal(err)
	}
	var scores [5]Rect
	for _, it := range s.Items {
		if it.Shape == Label && len(it.Text) == 1 && it.Text[0] >= '1' && it.Text[0] <= '5' {
			scores[it.Text[0]-'1'] = it.Bounds
		}
	}
	if scores[4].W < 44 || scores[0].Y+scores[0].H > s.Height {
		t.Fatalf("score clipped by its marker or scene: %+v", scores)
	}
	for i := 1; i < len(scores); i++ {
		if scores[i].Y >= scores[i-1].Y || scores[i].X <= scores[i-1].X {
			t.Fatalf("score order lost: %+v", scores)
		}
	}
}

func TestJourneyDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		src  string
		kind ErrorKind
		line int
	}{
		{"journey\ntitle 试用\nsection 预览\n打开: x: 甲, 乙", Invalid, 4},
		{"journey\nA: NaN", Invalid, 2},
		{"journey\nA: +Inf", Invalid, 2},
		{"journey\nA: 2.5: Me", Unsupported, 2},
		{"journey\nA: 5.0", Unsupported, 2},
		{"journey\nA: 0", Unsupported, 2},
		{"journey\nA: 6", Unsupported, 2},
		{"journey\nA: 2: Me: You", Unsupported, 2},
		{"journey\nA: 2: Me; B: 1", Unsupported, 2},
		{"journey\nA: 2: Me # hidden", Unsupported, 2},
		{"journey\nA: 2: Me, ,You", Unsupported, 2},
		{"journey\nsection A: more\nA: 2", Unsupported, 2},
		{"journey\naccDescr {hidden}\nA: 3", Unsupported, 2},
		{"journey\nA<br/>Step: 2", Unsupported, 2},
		{"journey\nA: 2: [User](https://example.org)", Unsupported, 2},
		{"journey\nA: 2: **User**", Unsupported, 2},
		{"journey\nsection A\nsection B\nA: 1", Unsupported, 2},
		{"journey\nA:: Me", Invalid, 2},
		{"journey\n: 4", Invalid, 2},
		{"journey", Invalid, 1},
	} {
		requireColumnDiagnostic(t, tc.src, tc.kind, tc.line)
	}
}

func TestJourneyDrawingLimits(t *testing.T) {
	t.Run("width", func(t *testing.T) {
		requireColumnLimit(t, "journey\n"+strings.Repeat("Go: 5: "+strings.Repeat("A", 100)+"\n", 900))
	})
	t.Run("items", func(t *testing.T) {
		requireColumnLimit(t, "journey\n"+strings.Repeat("Go: 5: a,b,c,d,e,f,g,h,i,j,k,l,m,n\n", 1000))
	})
}

func TestJourneyTaskLimitAndRightmostHit(t *testing.T) {
	src := "journey\n" + strings.Repeat("Check: 3: User\n", 999) + "Finish: 5: User"
	m, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	s, err := m.Layout(450, graphMeasure)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range s.Items {
		if it.Text == "Finish" {
			b := it.Bounds
			if b.X > 90000 && b.X+b.W <= s.Width && s.Hit(b.X+b.W/2, b.Y+b.H/2).Line == 1001 {
				requireColumnDiagnostic(t, src+"\nOverflow: 3", Limit, 1002)
				return
			}
		}
	}
	t.Fatal("the last task is missing or unreachable")
}
