package ui

import (
	"os"
	"path/filepath"
	"testing"

	mygoui "github.com/egoist/mygo/ui"

	"gode/internal/buildinfo"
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
