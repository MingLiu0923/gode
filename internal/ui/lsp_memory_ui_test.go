package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gode/internal/engine"
	"gode/internal/lsp"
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

	// 3. Background unfocused-window auto-hibernate selector & multi-window RSS display.
	app.goplsRSSBytes = 138 * 1024 * 1024
	app.goplsProcCount = 1
	app.goplsTotalRSSBytes = 778 * 1024 * 1024
	app.goplsActiveWinCount = 2
	app.openSettings("lsp")
	tt.Frame()
	for _, want := range []string{
		"后台失焦窗口自动休眠 gopls",
		"138 MB",
		"全部窗口合计 778 MB（2 窗口）",
		"10 分钟",
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q in Settings -> LSP page", want)
		}
	}
	if err := tt.Click("10 分钟"); err != nil {
		t.Fatalf("click 10 分钟: %v", err)
	}
	tt.Frame()
	if app.cfg.GoplsBgHibernateSec != 600 {
		t.Fatalf("expected GoplsBgHibernateSec=600 after clicking 10 分钟, got %d", app.cfg.GoplsBgHibernateSec)
	}
}

// TestLiveDualWindowGoplsIsolationRSSAndHibernate verifies real gopls processes
// across two independent workspaces in one Gode process:
//  1. Each window gets its own isolated gopls PID (no shared daemon / forwarder)
//  2. computeWindowsGoplsMemory attributes exact per-window PID tree RSS & total
//  3. Background window hibernation reclaims window 1's gopls to 0 MB while window 2 stays running
//  4. Returning focus wakes window 1's gopls seamlessly with a fresh PID
//  5. Switching GOMEMLIMIT profile restarts only window 1 without touching window 2
func TestLiveDualWindowGoplsIsolationRSSAndHibernate(t *testing.T) {
	if os.Getenv("GODE_LIVE_GOPLS_TEST") != "1" {
		t.Skip("set GODE_LIVE_GOPLS_TEST=1 to run live dual-window gopls verification")
	}
	if lsp.ResolveBinary("gopls") == "" {
		t.Skip("gopls not found in PATH")
	}

	mkRepo := func(name, pkg string) (string, string) {
		dir := filepath.Join(t.TempDir(), name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/"+name+"\n\ngo 1.24\n"), 0o644)
		goFile := filepath.Join(dir, "main.go")
		_ = os.WriteFile(goFile, []byte("package "+pkg+"\n\nimport \"fmt\"\n\nfunc Hello() { fmt.Println(\""+name+"\") }\n"), 0o644)
		return dir, goFile
	}
	ws1, file1 := mkRepo("projalpha", "projalpha")
	ws2, file2 := mkRepo("projbeta", "projbeta")

	eng1, err := engine.New(ws1, "gui")
	if err != nil {
		t.Fatalf("engine1: %v", err)
	}
	eng1.SetAutoStartLSP(true)
	t.Cleanup(func() { eng1.Close() })
	eng2, err := engine.New(ws2, "gui")
	if err != nil {
		t.Fatalf("engine2: %v", err)
	}
	eng2.SetAutoStartLSP(true)
	t.Cleanup(func() { eng2.Close() })

	cfgPath := filepath.Join(t.TempDir(), "settings.json")
	app1 := NewApp(eng1, "MCP", cfgPath)
	cleanupTestApp(t, app1)
	app2 := NewApp(eng2, "MCP", cfgPath)
	cleanupTestApp(t, app2)

	app1.openFileTab(file1)
	app2.openFileTab(file2)

	waitPID := func(eng *engine.Engine, wantRunning bool) []int {
		deadline := time.Now().Add(20 * time.Second)
		for time.Now().Before(deadline) {
			pids := eng.LSPPIDs("go")
			_, st := eng.LSPStatusForLanguage("go")
			if wantRunning && len(pids) == 1 && st == "ready" {
				return pids
			}
			if !wantRunning && len(pids) == 0 {
				return pids
			}
			time.Sleep(100 * time.Millisecond)
		}
		_, st := eng.LSPStatusForLanguage("go")
		t.Fatalf("timed out waiting for wantRunning=%v (pids=%v status=%q)", wantRunning, eng.LSPPIDs("go"), st)
		return nil
	}

	pids1 := waitPID(eng1, true)
	pids2 := waitPID(eng2, true)
	if pids1[0] == pids2[0] {
		t.Fatalf("expected isolated gopls PIDs per window, both got %d", pids1[0])
	}

	// Sample real per-window PID tree RSS via ps.
	snaps := computeWindowsGoplsMemory([]*App{app1, app2})
	now := time.Now()
	for _, s := range snaps {
		applyWindowGoplsMemSnapshot(s, now)
	}
	if app1.goplsRSSBytes <= 0 || app2.goplsRSSBytes <= 0 {
		t.Fatalf("expected positive per-window RSS, got win1=%d win2=%d", app1.goplsRSSBytes, app2.goplsRSSBytes)
	}
	if app1.goplsTotalRSSBytes != app1.goplsRSSBytes+app2.goplsRSSBytes || app1.goplsActiveWinCount != 2 {
		t.Fatalf("unexpected total RSS aggregation: win1=%d win2=%d total=%d activeWins=%d",
			app1.goplsRSSBytes, app2.goplsRSSBytes, app1.goplsTotalRSSBytes, app1.goplsActiveWinCount)
	}
	t.Logf("LIVE DUAL-WINDOW: win1 pid=%d rss=%s (%d procs) | win2 pid=%d rss=%s (%d procs) | total=%s (%d wins)",
		pids1[0], lsp.FormatBytesShort(app1.goplsRSSBytes), app1.goplsProcCount,
		pids2[0], lsp.FormatBytesShort(app2.goplsRSSBytes), app2.goplsProcCount,
		lsp.FormatBytesShort(app1.goplsTotalRSSBytes), app1.goplsActiveWinCount)

	// Verify status bar renders per-window RSS on both windows.
	tt1 := ui.NewTester(app1.view, 1360, 860)
	tt1.Frame()
	if !tt1.HasText("· " + lsp.FormatBytesShort(app1.goplsRSSBytes)) {
		t.Fatalf("expected win1 status bar to show its own RSS %s", lsp.FormatBytesShort(app1.goplsRSSBytes))
	}

	// Simulate window 1 losing focus -> background idle hibernation fires!
	app1.onWindowBlur()
	app1.maybeHibernateBackgroundGopls()
	waitPID(eng1, false)
	if _, st := eng1.LSPStatusForLanguage("go"); st != "hibernated" {
		t.Fatalf("expected win1 status=hibernated, got %q", st)
	}
	if got := eng2.LSPPIDs("go"); len(got) != 1 || got[0] != pids2[0] {
		t.Fatalf("hibernating win1 must NOT affect win2 gopls (got %v, want %v)", got, pids2)
	}

	// Resample RSS: win1 drops to 0 MB, win2 stays active, activeWins drops to 1.
	snaps = computeWindowsGoplsMemory([]*App{app1, app2})
	for _, s := range snaps {
		applyWindowGoplsMemSnapshot(s, time.Now())
	}
	if app1.goplsRSSBytes != 0 || app1.goplsActiveWinCount != 1 || app2.goplsRSSBytes <= 0 {
		t.Fatalf("expected win1=0MB activeWins=1 after hibernate, got win1=%d win2=%d activeWins=%d",
			app1.goplsRSSBytes, app2.goplsRSSBytes, app1.goplsActiveWinCount)
	}
	tt1.Frame()
	if !tt1.HasText("· 已休眠") {
		t.Fatalf("expected win1 status bar to show '· 已休眠' after background hibernation")
	}
	t.Logf("AFTER HIBERNATE: win1=0 MB (hibernated) | win2 pid=%d rss=%s | activeWins=%d",
		pids2[0], lsp.FormatBytesShort(app2.goplsRSSBytes), app2.goplsActiveWinCount)

	// Focus returns to window 1 -> wakes seamlessly with a fresh PID!
	app1.onWindowFocus()
	wokenPIDs1 := waitPID(eng1, true)
	if wokenPIDs1[0] == pids1[0] || wokenPIDs1[0] == pids2[0] {
		t.Fatalf("expected fresh woken PID for win1, got %d (old=%d win2=%d)", wokenPIDs1[0], pids1[0], pids2[0])
	}
	t.Logf("AFTER WAKE ON FOCUS: win1 woke with fresh pid=%d (win2 untouched pid=%d)", wokenPIDs1[0], pids2[0])

	// Switching GOMEMLIMIT profile on win1 restarts ONLY win1 (new PID), leaving win2 untouched!
	app1.setGoplsMemoryProfile("low")
	deadline := time.Now().Add(20 * time.Second)
	var newPID1 int
	for time.Now().Before(deadline) {
		if ps := eng1.LSPPIDs("go"); len(ps) == 1 && ps[0] != wokenPIDs1[0] {
			if _, st := eng1.LSPStatusForLanguage("go"); st == "ready" {
				newPID1 = ps[0]
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if newPID1 == 0 {
		t.Fatalf("expected setGoplsMemoryProfile to restart win1 gopls with a new PID")
	}
	if got := eng2.LSPPIDs("go"); len(got) != 1 || got[0] != pids2[0] {
		t.Fatalf("switching win1 memory profile must NOT restart win2 gopls (got %v, want %v)", got, pids2)
	}
	t.Logf("AFTER PROFILE SWITCH (low=768MiB): win1 restarted pid=%d -> %d | win2 still untouched pid=%d",
		wokenPIDs1[0], newPID1, pids2[0])
}
