package ui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"gode/internal/theme"
)

func TestMermaidAutoNativeByDefault(t *testing.T) {
	for _, src := range []string{
		"gantt\n    Plan :a, 2026-12-11, 1d",
		"flowchart LR\nA --> B",
		"graph TD\nA --> B",
		"sequenceDiagram\nA->>+B: ping\nB-->>-A: pong",
		"mindmap\n  root((Plan))\n    Tasks",
	} {
		t.Run(strings.Fields(src)[0], func(t *testing.T) {
			a := &App{}
			tt := ui.NewTester(func(c *ui.Context) {
				a.markdownPreviewView(c, theme.Resolve(theme.Light, false), src, "chart.mmd")
			}, 840, 520)
			tt.Frame()
			if !tt.HasText(tr("Mermaid 原生图表", "Native Mermaid diagram")) || len(a.mediaState().diagrams.recent) != 1 {
				t.Fatalf("did not render natively on open: %v", tt.Texts())
			}
			clickDiagramControl(t, tt, tr("兼容预览", "Compatible"))
			if !tt.HasText(tr("恢复自动", "Auto")) || !tt.HasText(strings.Fields(src)[0]) {
				t.Fatalf("missing manual fallback or original source without WebView: %v", tt.Texts())
			}
			clickDiagramControl(t, tt, tr("恢复自动", "Auto"))
			nativeCanvasBounds(t, tt)
		})
	}
}

func TestMermaidAutoFallbackFollowsEdits(t *testing.T) {
	a := &App{}
	source := "flowchart LR\nA --> B"
	tt := ui.NewTester(func(c *ui.Context) {
		a.markdownPreviewView(c, theme.Resolve(theme.Dark, true), source, "chart.mermaid")
	}, 860, 640)
	tt.Frame()
	nativeCanvasBounds(t, tt)
	for _, src := range []string{
		"pie\n    \"A\": 1",
		"flowchart LR\nA --> B\nB --> A",
		"flowchart TD\nsubgraph Group\nA --> B\nend",
		"sequenceDiagram\npar One\nA->>B: ping\nend",
		"gantt\ndateFormat DD-MM-YYYY\nA :a, 14-12-2026, 2d",
		"mindmap\n  root((Plan))\n    child\n    ::icon(fa fa-book)",
	} {
		source = src
		for range 4 {
			tt.Frame()
			if !tt.HasText(tr("自动兼容", "Auto fallback")) || !tt.HasText("WebView") ||
				!tt.HasText(strings.Fields(src)[0]) || tt.HasText(tr("查看大图", "Open viewer")) {
				t.Fatalf("expected stable fallback and source for %q: %v", src, tt.Texts())
			}
		}
		source = "flowchart LR\nA --> C"
		tt.Frame()
		nativeCanvasBounds(t, tt)
	}
	for _, src := range []string{"gantt\nBroken :x, after missing, 1d", strings.Repeat("x", 256*1024+1)} {
		source = src
		tt.Frame()
		if tt.HasText(tr("自动兼容", "Auto fallback")) || tt.HasText("WebView") || tt.HasText(tr("查看大图", "Open viewer")) {
			t.Fatal("invalid or oversized diagram requested WebView or kept stale geometry")
		}
	}
}

func TestMermaidAutoMixedBlocks(t *testing.T) {
	a := &App{}
	const src = "# Mixed\n\n```mermaid\nflowchart LR\nA --> B\n```\n\n```mermaid\npie\n\"A\":1\n```\n\n```go\nvar x = 2\n```"
	tt := ui.NewTester(func(c *ui.Context) {
		a.markdownPreviewView(c, theme.Resolve(theme.Light, false), src, "mixed.md")
	}, 930, 800)
	tt.Frame()
	if !tt.HasText(tr("自动兼容", "Auto fallback")) || !tt.HasText("pie") || !tt.HasText("var x = 2") {
		t.Fatalf("unexpected mixed blocks: %v", tt.Texts())
	}
	nativeCanvasBounds(t, tt)
	clickDiagramControl(t, tt, tr("兼容预览", "Compatible"))
	if !tt.HasText(tr("自动兼容", "Auto fallback")) || !tt.HasText(tr("恢复自动", "Auto")) {
		t.Fatal("overriding one block changed another")
	}
}

func TestMermaidAutoFallbackDoesNotRestartOnResize(t *testing.T) {
	var cache diagramCache
	var req diagramRequest
	key := diagramKey{source: "flowchart LR\nA --> B\nB --> A", width: 790}
	req.start(nil, &cache, key)
	if !diagramAuto.useWebView(req.err) {
		t.Fatal("expected compatibility preview for a cycle")
	}
	generation := req.generation
	key.width = 410
	req.start(nil, &cache, key)
	if req.generation != generation {
		t.Fatal("restarted a syntax fallback on resize")
	}
	key.source = "flowchart LR\nA --> B"
	req.start(nil, &cache, key)
	if req.scene == nil || diagramAuto.useWebView(req.err) {
		t.Fatal("an edit should retry native rendering")
	}
}

func TestMermaidAutoLimitsTakePriority(t *testing.T) {
	a := &App{}
	src := "pie\n" + strings.Repeat("\"a\":1\n", 4100)
	tt := ui.NewTester(func(c *ui.Context) {
		a.markdownPreviewView(c, theme.Resolve(theme.Light, false), src, "large.mmd")
	}, 850, 530)
	tt.Frame()
	if !tt.HasText(tr("图表超过限制", "Diagram limit exceeded")) || tt.HasText(tr("自动兼容", "Auto fallback")) {
		t.Fatal("a syntactically unsupported diagram still needs resource checks before dispatch")
	}
}
