package ui

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"gode/internal/engine"
	"gode/internal/gotools"
)

func TestPowerFeaturesEndToEnd(t *testing.T) {
	ws := t.TempDir()
	mustWrite := func(rel string, data []byte) {
		t.Helper()
		full := filepath.Join(ws, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite("go.mod", []byte("module example.com/pwr\n\ngo 1.24\n"))
	mustWrite("cmd/app/main.go", []byte("package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"hello\")\n}\n"))
	mustWrite("a.go", []byte("package pwr\n\nfunc A() int {\n\treturn 1\n}\n"))
	mustWrite("b.go", []byte("package pwr\n\nfunc B() int {\n\treturn 2\n}\n"))
	mustWrite("README.md", []byte("# Gode Docs\n\n- Bullet item\n\n```go\nfmt.Println(\"hi\")\n```\n"))
	mustWrite("logo.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="64" height="64"><circle cx="32" cy="32" r="24" fill="#78AEF2"/></svg>`))

	// Tiny valid PNG image for GPU media preview test
	img := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	img.SetNRGBA(4, 4, color.NRGBA{R: 120, G: 174, B: 242, A: 255})
	var pngBuf bytes.Buffer
	_ = png.Encode(&pngBuf, img)
	mustWrite("sample.png", pngBuf.Bytes())

	eng, err := engine.New(ws, "gui")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Close()

	app := NewApp(eng, "MCP", filepath.Join(t.TempDir(), "settings.json"))
	tt := ui.NewTester(app.view, 1360, 840)
	tt.Frame()

	aAbs := filepath.Clean(filepath.Join(ws, "a.go"))
	bAbs := filepath.Clean(filepath.Join(ws, "b.go"))
	mdAbs := filepath.Clean(filepath.Join(ws, "README.md"))
	pngAbs := filepath.Clean(filepath.Join(ws, "sample.png"))
	svgAbs := filepath.Clean(filepath.Join(ws, "logo.svg"))

	// 1. Multi-File AI Review Queue + AI-edited line highlights + Accept All
	app.openFileTab(aAbs)
	app.openFileTab(bAbs)
	app.tabs[aAbs].doc.Buffer.EditRemote(editor.Edit{Start: 0, End: 0, Text: "// AI edited A\n"})
	eng.MarkAgentEdited(aAbs)
	eng.MarkAgentEdited(bAbs)
	tt.Frame()

	if spans := eng.AgentEditedLineRanges(aAbs); len(spans) == 0 {
		t.Fatalf("expected non-empty AI edited line spans for a.go")
	}
	if !tt.HasText("AI 改动 (2)") {
		t.Fatalf("expected topbar AI 改动 (2) queue pill")
	}
	if err := tt.Click("AI 改动 (2)"); err != nil {
		t.Fatalf("Click AI queue pill: %v", err)
	}
	tt.Frame()
	if !app.aiReviewOpen || !tt.HasText("全部接受 (Accept All)") {
		t.Fatalf("expected Multi-File AI Review Queue modal open")
	}
	if err := tt.Click("全部接受 (Accept All)"); err != nil {
		t.Fatalf("Click Accept All: %v", err)
	}
	tt.Frame()
	if len(eng.AgentEditedFiles()) != 0 {
		t.Fatalf("expected 0 remaining AI-edited files after Accept All")
	}

	// 2. Bookmarks (F3 toggle + ⌘F3 modal)
	app.openFileTab(aAbs)
	tt.Frame()
	tt.Key(0, ui.KeyF3)
	tt.Frame()
	if len(app.bookmarks) != 1 {
		t.Fatalf("expected 1 bookmark after F3, got %d", len(app.bookmarks))
	}
	tt.Key(ui.Cmd, ui.KeyF3)
	tt.Frame()
	if !app.bookmarksOpen || !tt.HasText("书签列表") {
		t.Fatalf("expected Bookmarks modal open on Cmd+F3")
	}
	app.bookmarksOpen = false
	tt.Frame()

	// 3. Tab Reordering (moveTab)
	origFirst := app.openOrder[0]
	app.moveTab(origFirst, +1)
	if app.openOrder[1] != origFirst {
		t.Fatalf("expected moveTab(+1) to shift tab right")
	}

	// 4. Coverage Profile Parser
	rawCov := "mode: set\nexample.com/pwr/a.go:3.14,5.2 1 1\nexample.com/pwr/b.go:3.14,5.2 1 0\n"
	covMap, pct := gotools.ParseCoverProfile(rawCov)
	if pct < 49.9 || pct > 50.1 {
		t.Fatalf("expected 50.0%% coverage, got %.2f%%", pct)
	}
	if !covMap["example.com/pwr/a.go"][4] || covMap["example.com/pwr/b.go"][4] {
		t.Fatalf("unexpected line coverage flags: %+v", covMap)
	}

	// 5. Markdown Preview & PNG/SVG Media Previews render cleanly without error
	app.openFileTab(mdAbs)
	app.mdPreviewMode = 1
	tt.Frame()
	if !tt.HasText("Gode Docs") {
		t.Fatalf("expected Markdown preview to render heading 'Gode Docs'")
	}
	app.openFileTab(pngAbs)
	tt.Frame()
	if !tt.HasText("16 × 16 px") {
		t.Fatalf("expected PNG media preview header showing 16 × 16 px")
	}
	app.openFileTab(svgAbs)
	tt.Frame()
	if !tt.HasText("切换 SVG 源码") {
		t.Fatalf("expected SVG media preview with source toggle")
	}

	// 6. package main func main() renders GoLand-style emerald ▶ gutter button + anchored Run/Debug popup!
	mainAbs := filepath.Clean(filepath.Join(ws, "cmd", "app", "main.go"))
	app.openFileTab(mainAbs)
	tt.Frame()
	tt.Frame() // second frame uses laid-out TextX() and Rect()
	tab := app.currentTab()
	runnables := app.collectGutterRunnables(tab)
	if len(runnables) != 1 || runnables[0].Kind != "main" {
		t.Fatalf("expected 1 main gutter runnable, got %+v", runnables)
	}
	if err := tt.Click("Run / Debug 'main'"); err != nil {
		t.Fatalf("Click GoLand gutter ▶ button: %v", err)
	}
	tt.Frame()
	if !app.gutterRunMenuOpen || !tt.HasText("Run 'go run ./cmd/app'") || !tt.HasText("Debug './cmd/app'") {
		t.Fatalf("expected GoLand gutter popup with Run and Debug actions")
	}
}
