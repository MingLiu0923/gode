package diagram

import (
	"math"
	"strings"
	"testing"
	"time"
)

const ganttDelivery = `gantt
    title 版本交付
    dateFormat YYYY-MM-DD
    axisFormat %m/%d
    excludes weekends
    todayMarker off
    section 研发
    方案评审 :done, design, 2026-12-10, 2d
    接口开发 :active, api, after design, 3d
    客户端开发 :client, after design, 2d
    section 验收
    集成测试 :crit, test, after api client, 2d
    正式上线 :milestone, release, after test, 0d`

const ganttRelease = `gantt
    title 发布窗口
    dateFormat YYYY-MM-DD HH:mm
    axisFormat %H:%M
    todayMarker off
    打包 :a1, 2026-12-15 09:00, 90m
    核验 :a2, after a1, 30m
    上线 :milestone, after a2, 0h`

func TestGanttCalendarAndSource(t *testing.T) {
	for _, tc := range []struct {
		name, src, target string
		line              int
	}{
		{"parallel", ganttDelivery, "2026-12-21 00:00", 13},
		{"minutes", ganttRelease, "2026-12-15 11:00", 8},
		{"weekend", "gantt\nexcludes weekends\n评审 :a, 2026-12-11, 1d\n开发 :b, after a, 2d\n发布 :milestone, after b, 0d", "2026-12-16 00:00", 5},
		{"holiday", "gantt\nexcludes weekends, 2027-01-01\n准备 :a, 2026-12-30, 2d\n测试 :b, after a, 1d\n\n%% launch\n发布 :milestone, after b, 0d", "2027-01-05 00:00", 7},
		{"explicit", "gantt\n测试 :s, 2026-12-02, 2026-12-05\n发布 :milestone, after s, 0d", "2026-12-05 00:00", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := readGantt(tc.src)
			if err != nil {
				t.Fatal(err)
			}
			last := plan.rows[len(plan.rows)-1]
			if !last.milestone || last.line != tc.line || last.start.Format("2006-01-02 15:04") != tc.target {
				t.Fatalf("wrong release date or source: %+v", last)
			}
			if tc.name == "parallel" {
				design, test := plan.rows[0], plan.rows[3]
				if design.barEnd.Format(time.DateOnly) != "2026-12-12" || design.end.Format(time.DateOnly) != "2026-12-14" {
					t.Fatalf("weekend should affect dependencies, not extend the bar: %+v", design)
				}
				if test.start.Format(time.DateOnly) != "2026-12-17" || strings.Join(test.after, ",") != "api,client" {
					t.Fatalf("wrong parallel task dependencies: %+v", test)
				}
			}
		})
	}
}

func TestGanttRejectsAmbiguousOrExcessiveInput(t *testing.T) {
	for _, body := range []string{
		"title empty",
		"bad :a, 2026-02-30, 1d",
		"bad :a, 2026-02-10, 2026-02-01",
		"bad :a, 2026-01-01, unknown",
		"bad :a, after absent, 1d",
		"A :a, after b, 1d\nB :b, after a, 1d",
		"A :a, 2026-01-01, 1d\nB :a, 2026-01-02, 1d",
		"dateFormat YYYY/Q\nA :a, 2026/1, 1d",
		"excludes weekends\nA :a, 2026-01-01, 999999999999d",
		"excludes monday, tuesday, wednesday, thursday, friday, saturday, sunday\nA :a, 2026-01-01, 1d",
		"A :a, 2026-01-01, 1d\nclick a href \"https://example.org\"",
	} {
		if _, err := readGantt("gantt\n" + body); err == nil {
			t.Errorf("unexpected native gantt for %q", body)
		}
	}
}

func TestGanttDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		body string
		kind ErrorKind
		line int
	}{
		{"excludes weekends\ndateFormat YYYY-MM-DD HH:mm\nTask :a, 2026-01-10 10:00, 2026-01-12 11:30", Unsupported, 2},
		{"axisFormat %H:%M\nTask :a, 2026-01-10, 22d", Unsupported, 2},
		{"Task :a, 2026-01-01, 1d\nTask :b, after a missing, 1d", Invalid, 3},
		{"Task :a, 2026-01-01, 1d\nTask :b, after a b, 1d", Invalid, 3},
		{"Task :a, 2026-01-01, 10000000d", Limit, 2},
		{"Task :a, 2026-01-01, 9026-12-31", Limit, 2},
		{"dateFormat HH:mm\nTask :a, 15:00, 30h", Unsupported, 3},
		{"Task :a, 2026-01-01, 1d\nTask :b, after a\u00a0c, 1d\nTask :c, 2026-01-05, 2d", Unsupported, 3},
	} {
		model, err := parseGantt("gantt\n" + tc.body)
		diag, ok := err.(*Diagnostic)
		if model != nil || !ok || diag.Kind != tc.kind || diag.Line != tc.line {
			t.Errorf("got %#v for %q, want %s at %d", err, tc.body, tc.kind, tc.line)
		}
	}
}

func ganttMeasure(s string, size float32, bold bool) float32 {
	var width float32
	for _, ch := range s {
		if ch < 128 {
			width += .6 * size
		} else {
			width += size
		}
	}
	return width
}

func TestGanttScene(t *testing.T) {
	for _, width := range []float32{450, 940} {
		model, err := parseGantt("\n%% timeline\n" + ganttDelivery)
		if err != nil {
			t.Fatal(err)
		}
		scene, err := model.Layout(width, ganttMeasure)
		if err != nil {
			t.Fatal(err)
		}
		labels := map[string]int{}
		var bar, task, release Rect
		for _, it := range scene.Items {
			b := it.Bounds
			if b.X < 0 || b.Y < 0 || b.X+b.W > scene.Width+0.01 || b.Y+b.H > scene.Height+0.01 || b.W < 0 || b.H < 0 {
				t.Fatalf("out of bounds: %+v on %.0fx%.0f", it, scene.Width, scene.Height)
			}
			if it.Shape == Label {
				if ganttMeasure(it.Text, it.FontSize, it.Bold) > b.W+.01 {
					t.Fatalf("label overflows %.0f: %+v", width, it)
				}
				labels[it.Text] = it.Line
			}
			if it.Shape == Box && it.ID == "design" {
				bar = b
			}
			if it.Shape == Box && it.ID == "api" {
				task = b
			}
			if it.Shape == Diamond && it.ID == "release" {
				release = b
				if it.Line != 15 || !strings.Contains(it.Tip, "2026-12-21") {
					t.Fatalf("wrong milestone mapping %+v", it)
				}
			}
		}
		if labels["方案评审"] != 10 || labels["集成测试"] != 14 || labels["版本交付"] != 4 {
			t.Fatalf("source lines %v", labels)
		}
		if bar.W <= 0 || bar.X+bar.W >= task.X || task.X+task.W >= release.X {
			t.Fatalf("wrong bar placement: %v %v %v", bar, task, release)
		}
	}
}

func TestGanttHourlyAxis(t *testing.T) {
	model, err := parseGantt(ganttRelease)
	if err != nil {
		t.Fatal(err)
	}
	scene, err := model.Layout(450, ganttMeasure)
	if err != nil {
		t.Fatal(err)
	}
	var start, mid, finish float32
	for _, item := range scene.Items {
		switch {
		case item.Shape == Box && item.ID == "a1":
			start = item.Bounds.X
		case item.Shape == Box && item.ID == "a2":
			mid = item.Bounds.X
		case item.Shape == Diamond:
			finish = item.Bounds.X + item.Bounds.W/2
			if item.Line != 8 || !strings.Contains(item.Tip, "11:00") {
				t.Errorf("bad marker %+v", item)
			}
		}
	}
	if start <= 0 || finish <= mid || math.Abs(float64((mid-start)/(finish-start)-.75)) > .025 {
		t.Fatalf("90m, 30m and release are misplaced at %v %v %v", start, mid, finish)
	}
}

func TestGanttRepeatingSectionAndTaskNames(t *testing.T) {
	model, err := parseGantt("gantt\nsection 重复\n测试 :a, 2026-12-01, 1d\nsection 重复\n测试 :b, after a, 1d")
	if err != nil {
		t.Fatal(err)
	}
	sc, err := model.Layout(450, ganttMeasure)
	if err != nil {
		t.Fatal(err)
	}
	var got []int
	for _, it := range sc.Items {
		if it.Text == "重复" || it.Text == "测试" {
			got = append(got, it.Line)
		}
	}
	if len(got) != 4 || got[0] != 2 || got[1] != 3 || got[2] != 4 || got[3] != 5 {
		t.Fatalf("incorrect source mapping: %v", got)
	}
}

func TestGanttLongLabelsAndDateTimes(t *testing.T) {
	name := strings.Repeat("跨时段验收", 12)
	model, err := parseGantt("gantt\ntitle 多日排期\ndateFormat YYYY-MM-DD HH:mm\n" + name + " :a, 2026-12-01 09:00, 30h")
	if err != nil {
		t.Fatal(err)
	}
	sc, err := model.Layout(450, ganttMeasure)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range sc.Items {
		if it.Shape == Label && strings.HasPrefix(it.Text, "跨时段") {
			if !strings.HasSuffix(it.Text, "…") || !strings.Contains(it.Tip, name) || !strings.Contains(it.Tip, "2026-12-02 15:00") {
				t.Fatalf("lost full label or precise date at narrow width: %+v", it)
			}
			return
		}
	}
	t.Fatal("missing task label")
}
