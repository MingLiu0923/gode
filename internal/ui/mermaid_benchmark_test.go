package ui

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"gode/internal/diagram"
	"gode/internal/theme"
)

var mermaidSamples = []string{
	"pie showData title Progress\n\"Done\": 3\n\"Queued\": 1",
	"timeline\nsection 发布\n周五 : 打包\n  : 测试\n周一 : 上线",
	"journey\nsection 预览\n打开: 5: 甲, 乙\n调整: 2: 甲",
	"classDiagram\nclass Repo {\n +String name\n +save()\n}\n Store <|-- Repo",
	"erDiagram\nUSER ||--o{ TASK : owns\nUSER {\n int id PK\n}",
	"stateDiagram-v2\n[*] --> Idle\nIdle --> Busy : start\nBusy --> Idle : done\nIdle --> [*]",
	"xychart\nx-axis [a, b, c]\ny-axis 0 --> 10\nbar [2, 3, 4]\nline [3, 5, 8]",
	"flowchart LR\nA --> B",
	"sequenceDiagram\nClient->>Server: ping",
	"mindmap\n  root((Plan))\n    Review",
}

func BenchmarkMermaidRender(b *testing.B) {
	for _, src := range mermaidSamples[:7] {
		b.Run(strings.Fields(src)[0], func(b *testing.B) {
			in := diagramResult{key: diagramKey{source: src, width: 720}}
			first := renderNativeDiagram(in)
			if first.err != nil {
				b.Fatal(first.err)
			}
			b.Run("Parse", func(b *testing.B) {
				for b.Loop() {
					if _, err := diagram.Parse(src); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("Layout", func(b *testing.B) {
				in.model = first.model
				for b.Loop() {
					if out := renderNativeDiagram(in); out.err != nil {
						b.Fatal(out.err)
					}
				}
			})
		})
	}
}

// Run with -benchtime=240x for a complete down-and-back pass. Keep the
// view alive across events and measure real scrolls, not idle frame times.
func BenchmarkMermaidScroll(b *testing.B) {
	for _, count := range []int{0, 1, 10} {
		b.Run(fmt.Sprintf("%d", count), func(b *testing.B) {
			var doc strings.Builder
			for _, src := range mermaidSamples[:count] {
				fmt.Fprintf(&doc, "Section\n\n```mermaid\n%s\n```\n\n", src)
			}
			doc.WriteString(strings.Repeat("Markdown preview and scrolling.\n\n", 230))
			src := doc.String()
			a := &App{}
			var pos ui.ScrollState
			pal := theme.Resolve(theme.Light, false)
			tt := ui.NewTester(func(c *ui.Context) {
				opts := a.ensureMarkdownOptions(c.Services(), pal, "", "bench.md")
				ui.Scroll(c).Fill().TrackScroll(&pos).Children(func() {
					markdown.View(c.Key("doc"), src, opts).FillWidth()
				})
			}, 960, 640)
			for range 50 {
				tt.Scroll(12, 240, 0, 100)
			}
			tt.Scroll(12, 240, 0, -10000)
			tt.Frame()
			cached := slices.Clone(a.mediaState().diagrams.recent)
			if len(cached) != count {
				b.Fatalf("warmed %d of %d scenes", len(cached), count)
			}
			durations := make([]time.Duration, b.N)
			over := 0
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				step := float32(40)
				if i%240 >= 120 {
					step = -step
				}
				y := pos.Y
				start := time.Now()
				tt.Scroll(12, 240, 0, step)
				durations[i] = time.Since(start)
				if durations[i] > time.Second/60 {
					over++
				}
				if math.Abs(float64(pos.Y-y-step)) > .1 {
					b.Fatalf("event %d: document moved %v, expected %v", i, pos.Y-y, step)
				}
			}
			b.StopTimer()
			for _, old := range cached {
				if a.mediaState().diagrams.lookup(old.key).scene != old.scene {
					b.Fatal("warm scroll recreated a scene")
				}
			}
			slices.Sort(durations)
			b.ReportMetric(float64(durations[(len(durations)-1)/2].Microseconds()), "p50-us")
			b.ReportMetric(float64(durations[(len(durations)*95-1)/100].Microseconds()), "p95-us")
			b.ReportMetric(float64(over), "over-16.67ms")
		})
	}
}
