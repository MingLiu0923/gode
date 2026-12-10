package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"gode/internal/engine"
)

func TestPreviewTabReplacementClosesOldDocumentNoLeak(t *testing.T) {
	ws := t.TempDir()
	var paths []string
	for i := 1; i <= 4; i++ {
		p := filepath.Join(ws, fmt.Sprintf("preview_%d.go", i))
		if err := os.WriteFile(p, []byte(fmt.Sprintf("package main\nfunc p%d() {}\n", i)), 0o644); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}

	eng, err := engine.New(ws, "gui")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	t.Cleanup(func() { eng.Close() })

	app := NewApp(eng, "MCP", filepath.Join(t.TempDir(), "settings.json"))
	cleanupTestApp(t, app)
	// Start cleanly from zero tabs so we only count provisional preview tabs.
	for _, abs := range slices.Clone(app.openOrder) {
		app.closeTab(abs)
	}

	for _, p := range paths {
		app.openFilePreview(p)
	}

	if len(app.openOrder) != 1 {
		t.Fatalf("expected 1 reusable preview tab in openOrder, got %d (%v)", len(app.openOrder), app.openOrder)
	}
	if len(app.tabs) != 1 {
		t.Fatalf("expected replaced preview tabs removed from app.tabs, got %d", len(app.tabs))
	}
	totalOpen, _, _, _ := eng.ActiveLSPDocStats()
	if totalOpen != 1 {
		t.Fatalf("expected Engine to close replaced provisional preview docs (no leak), got totalOpen=%d", totalOpen)
	}
}

func TestUIGoplsMemorySettingsAndScopeModal(t *testing.T) {
	ws := t.TempDir()
	for _, rel := range []string{"app/a.go", "cmd/serve/main.go", "pkg/util/u.go", "docs/readme.md"} {
		full := filepath.Join(ws, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		content := "package p\n"
		if filepath.Ext(full) == ".md" {
			content = "# docs\n"
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	eng, err := engine.New(ws, "gui")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	t.Cleanup(func() { eng.Close() })

	app := NewApp(eng, "MCP", filepath.Join(t.TempDir(), "settings.json"))
	cleanupTestApp(t, app)
	app.openFileTab(filepath.Join(ws, "cmd", "serve", "main.go"))

	tt := ui.NewTester(app.view, 1360, 860)
	tt.Frame()

	// 1. Settings -> LSP page shows the new gopls memory optimization card.
	app.openSettings("lsp")
	tt.Frame()
	for _, want := range []string{"gopls 内存与大仓库优化", "重启 gopls 释放内存", "选择聚焦目录...", "768M", "1G", "2G"} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q in Settings -> LSP page", want)
		}
	}

	// Switch profile via segmented control and verify config updated.
	if err := tt.Click("768M"); err != nil {
		t.Fatalf("click 768M profile: %v", err)
	}
	tt.Frame()
	if app.cfg.GoplsMemoryProfile != "low" {
		t.Fatalf("expected GoplsMemoryProfile=low after clicking 768M, got %q", app.cfg.GoplsMemoryProfile)
	}

	// 2. Open Scoped Workspace modal and pick `app` and `cmd`.
	app.settingsOpen = false
	app.openLSPScopeModal()
	tt.Frame()
	if !app.lspScopeOpen {
		t.Fatalf("expected lspScopeOpen=true")
	}
	for _, dir := range []string{"app", "cmd", "pkg"} {
		if !tt.HasText(dir) {
			t.Fatalf("expected Go directory %q listed in lspScopeModal", dir)
		}
	}
	if err := tt.Click("app"); err != nil {
		t.Fatalf("click scope dir app: %v", err)
	}
	tt.Frame()
	if err := tt.Click("cmd"); err != nil {
		t.Fatalf("click scope dir cmd: %v", err)
	}
	tt.Frame()
	if err := tt.Click("应用并重启 gopls"); err != nil {
		t.Fatalf("click apply scope: %v", err)
	}
	tt.Frame()
	if app.lspScopeOpen {
		t.Fatalf("expected lspScopeModal to close after applying scope")
	}
	gotScoped := app.cfg.ScopedDirsForWorkspace(ws)
	if !slices.Equal(gotScoped, []string{"app", "cmd"}) {
		t.Fatalf("ScopedDirsForWorkspace = %v, want [app cmd]", gotScoped)
	}
}
