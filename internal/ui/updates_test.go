package ui

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo"
	mygoui "github.com/egoist/mygo/ui"

	"gode/internal/buildinfo"
	"gode/internal/config"
	"gode/internal/engine"
)

func TestAboutSettingsAndUpdateBanner(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	eng, err := engine.New(dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	buildinfo.SetChangelog("# Changelog\n\n## v0.3.0 (2026-12-06)\n\n- Initial release")

	app := NewApp(eng, "MCP: ready", filepath.Join(dir, "settings.json"))
	app.updateChecked = true
	app.updateResult = buildinfo.UpdateResult{
		Current:      "v0.3.0",
		Latest:       "v0.4.0",
		ReleaseURL:   "https://github.com/banmashushu/gode/releases/tag/v0.4.0",
		ReleaseNotes: "- Faster gopls indexing\n- Improved split editor",
		AssetName:    "gode-0.4.0-darwin-arm64.zip",
		AssetURL:     "https://github.com/banmashushu/gode/releases/download/v0.4.0/gode-0.4.0-darwin-arm64.zip",
		ChecksumURL:  "https://github.com/banmashushu/gode/releases/download/v0.4.0/SHA256SUMS.txt",
		HasUpdate:    true,
	}
	app.openSettings("about")

	tester := mygoui.NewTester(app.view, 1280, 820)
	tester.Frame()

	if app.settingsPage != "about" || !app.settingsOpen {
		t.Fatalf("expected settings About page open, got open=%v page=%q", app.settingsOpen, app.settingsPage)
	}
	if !tester.HasText("↑ v0.4.0") {
		t.Fatalf("expected status bar update pill for v0.4.0")
	}
	if !tester.HasText("新版本可用：v0.4.0") {
		t.Fatalf("expected About page new version banner")
	}
	if !tester.HasText("一键下载并更新") {
		t.Fatalf("expected one-click self-update button when AssetURL is present")
	}
}

func isolateRelaunchState(t *testing.T) (sessFile string) {
	t.Helper()
	winRegMu.Lock()
	savedApps := windowApps
	savedOrder := windowOrder
	savedFocused := lastFocusedWin
	savedPrimary := primaryApp
	windowApps = map[*mygo.Window]*App{}
	windowOrder = nil
	lastFocusedWin = nil
	primaryApp = nil
	winRegMu.Unlock()

	sessFile = filepath.Join(t.TempDir(), "open_windows.json")
	prevSave := saveOpenWindowsFunc
	saveOpenWindowsFunc = func(ws []string) error {
		return config.SaveOpenWindowsTo(sessFile, ws)
	}
	prevQuitting := appQuitting.Swap(false)
	prevRestoring := restoringWindows.Swap(false)
	prevRestoringBg := restoringBackgroundWindows.Swap(false)
	prevDisabled := windowSessionDisabled.Swap(false)
	prevRelaunch := relaunchAppFunc
	prevQuit := quitAppFunc
	prevForceExit := forceExitAppFunc
	prevDelay := relaunchWatchdogDelay
	relaunchWatchdogDelay = 0
	stopRelaunchWatchdog()
	relaunchStarted.Store(false)

	t.Cleanup(func() {
		stopRelaunchWatchdog()
		relaunchStarted.Store(false)
		relaunchAppFunc = prevRelaunch
		quitAppFunc = prevQuit
		forceExitAppFunc = prevForceExit
		relaunchWatchdogDelay = prevDelay
		saveOpenWindowsFunc = prevSave
		appQuitting.Store(prevQuitting)
		restoringWindows.Store(prevRestoring)
		restoringBackgroundWindows.Store(prevRestoringBg)
		windowSessionDisabled.Store(prevDisabled)
		winRegMu.Lock()
		windowApps = savedApps
		windowOrder = savedOrder
		lastFocusedWin = savedFocused
		primaryApp = savedPrimary
		winRegMu.Unlock()
		stopGoplsMemLoop()
	})
	return sessFile
}

func TestRelaunchAfterUpdatePreservesMultiWindowRestoreAndDeduplicates(t *testing.T) {
	sessFile := isolateRelaunchState(t)

	wsA := t.TempDir()
	wsB := t.TempDir()
	engA, err := engine.New(wsA, "gui")
	if err != nil {
		t.Fatalf("engineA: %v", err)
	}
	t.Cleanup(func() { engA.Close() })
	engB, err := engine.New(wsB, "gui")
	if err != nil {
		t.Fatalf("engineB: %v", err)
	}
	t.Cleanup(func() { engB.Close() })

	appA := NewApp(engA, "MCP", filepath.Join(t.TempDir(), "settings.json"))
	cleanupTestApp(t, appA)
	appA.cfg.RestoreLastWorkspace = true
	appB := NewApp(engB, "MCP", filepath.Join(t.TempDir(), "settings.json"))
	cleanupTestApp(t, appB)
	appB.cfg.RestoreLastWorkspace = true

	winA := &mygo.Window{}
	winB := &mygo.Window{}
	registerWindowApp(winA, appA)
	registerWindowApp(winB, appB)
	markWindowFocused(winA)

	var relaunchDirs []string
	quitCalls := 0
	relaunchAppFunc = func(dir string) error {
		relaunchDirs = append(relaunchDirs, dir)
		return nil
	}
	quitAppFunc = func() {
		quitCalls++
		// Simulate windows closing sequentially during mygo.App.Quit().
		unregisterWindowApp(winB)
		unregisterWindowApp(winA)
	}

	appA.relaunchAfterUpdate()
	// Duplicate click must be ignored once relaunch is in flight.
	appA.relaunchAfterUpdate()

	if len(relaunchDirs) != 1 {
		t.Fatalf("relaunchAppFunc called %d times, want 1", len(relaunchDirs))
	}
	if relaunchDirs[0] != "" {
		t.Fatalf("relaunchAppFunc dir = %q, want empty string for multi-window restore", relaunchDirs[0])
	}
	if quitCalls != 1 {
		t.Fatalf("quitAppFunc called %d times, want 1", quitCalls)
	}
	if !appQuitting.Load() {
		t.Fatalf("expected appQuitting=true after relaunchAfterUpdate")
	}
	wantSaved := []string{filepath.Clean(wsA), filepath.Clean(wsB)}
	if got := config.LoadOpenWindowsFrom(sessFile); !slices.Equal(got, wantSaved) {
		t.Fatalf("open_windows.json = %v, want preserved %v", got, wantSaved)
	}
}

func TestRelaunchAfterUpdateSingleWorkspaceWhenRestoreDisabled(t *testing.T) {
	_ = isolateRelaunchState(t)

	ws := t.TempDir()
	eng, err := engine.New(ws, "gui")
	if err != nil {
		t.Fatalf("engine: %v", err)
	}
	t.Cleanup(func() { eng.Close() })

	app := NewApp(eng, "MCP", filepath.Join(t.TempDir(), "settings.json"))
	cleanupTestApp(t, app)
	app.cfg.RestoreLastWorkspace = false

	var gotDir string
	quitCalls := 0
	relaunchAppFunc = func(dir string) error {
		gotDir = dir
		return nil
	}
	quitAppFunc = func() { quitCalls++ }

	app.relaunchAfterUpdate()

	if gotDir != eng.RootDir() {
		t.Fatalf("relaunchAppFunc dir = %q, want %q", gotDir, eng.RootDir())
	}
	if quitCalls != 1 {
		t.Fatalf("quitAppFunc calls = %d, want 1", quitCalls)
	}
}

func TestRelaunchAfterUpdateRollbackOnError(t *testing.T) {
	_ = isolateRelaunchState(t)

	ws := t.TempDir()
	eng, err := engine.New(ws, "gui")
	if err != nil {
		t.Fatalf("engine: %v", err)
	}
	t.Cleanup(func() { eng.Close() })

	app := NewApp(eng, "MCP", filepath.Join(t.TempDir(), "settings.json"))
	cleanupTestApp(t, app)

	quitCalls := 0
	relaunchAppFunc = func(string) error {
		return errors.New("helper spawn denied")
	}
	quitAppFunc = func() { quitCalls++ }

	app.relaunchAfterUpdate()

	if quitCalls != 0 {
		t.Fatalf("expected quitAppFunc not to be called on relaunch error, got %d", quitCalls)
	}
	if app.updateRelaunching {
		t.Fatalf("expected updateRelaunching reset to false on error")
	}
	if relaunchStarted.Load() {
		t.Fatalf("expected relaunchStarted reset to false on error")
	}
	if appQuitting.Load() {
		t.Fatalf("expected appQuitting cleared to false on error")
	}
	if !strings.Contains(app.updateActionErr, "helper spawn denied") {
		t.Fatalf("expected updateActionErr to report failure, got %q", app.updateActionErr)
	}
}

func TestDetachAllTerminalsClearsState(t *testing.T) {
	ws := t.TempDir()
	eng, err := engine.New(ws, "gui")
	if err != nil {
		t.Fatalf("engine: %v", err)
	}
	t.Cleanup(func() { eng.Close() })

	app := NewApp(eng, "MCP", filepath.Join(t.TempDir(), "settings.json"))
	cleanupTestApp(t, app)
	app.termSessions = []*termSession{{id: 1, name: "zsh"}}
	app.activeTermID = 1
	app.termSplitOpen = true
	app.termSplitID = 1
	app.termSearchOpen = true
	app.termSearchQuery = "abc"

	detached := app.detachAllTerminals()
	if len(detached) != 1 || detached[0].id != 1 {
		t.Fatalf("detached = %#v, want 1 session", detached)
	}
	if len(app.termSessions) != 0 || app.activeTermID != 0 || app.termSplitOpen || app.termSearchOpen || app.termSearchQuery != "" {
		t.Fatalf("expected terminal UI state cleared after detachAllTerminals")
	}
	closeTerminalSessions(detached)
}
