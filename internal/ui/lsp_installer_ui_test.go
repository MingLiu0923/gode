package ui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gode/internal/engine"
	"gode/internal/lsp"
)

func TestSettingsManagedLSPInstallFlow(t *testing.T) {
	managedDir := t.TempDir()
	t.Setenv("GODE_LSP_DIR", managedDir)

	ws := t.TempDir()
	_ = os.WriteFile(filepath.Join(ws, "go.mod"), []byte("module demo\n\ngo 1.24\n"), 0o644)
	_ = os.WriteFile(filepath.Join(ws, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644)

	eng, err := engine.New(ws, "test")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Close()

	cfgPath := filepath.Join(t.TempDir(), "settings.json")
	app := NewApp(eng, "MCP", cfgPath)
	cleanupTestApp(t, app)

	// Pick a built-in preset that is NOT already installed on the host so the
	// "一键安装" button is rendered (preferring java -> typescript -> python).
	targetLang := ""
	targetBin := ""
	for _, cand := range []struct{ lang, bin string }{
		{"java", "jdtls"},
		{"typescript", "vtsls"},
		{"python", "basedpyright-langserver"},
		{"rust", "rust-analyzer"},
	} {
		if lsp.ResolveBinary(cand.bin) == "" {
			targetLang = cand.lang
			targetBin = cand.bin
			break
		}
	}
	if targetLang == "" {
		// All built-in LSPs happen to be installed on this host; verify managed banner & startManagedLSPInstall directly.
		targetLang = "java"
		targetBin = "jdtls"
	}

	installDone := make(chan struct{})
	failOnce := true
	app.lspInstallFunc = func(ctx context.Context, langKey string, onProgress func(lsp.InstallProgress)) (*lsp.InstallResult, error) {
		if onProgress != nil {
			onProgress(lsp.InstallProgress{LanguageID: langKey, Stage: "downloading", Message: "正在下载 " + targetBin + "…", Percent: 0.5})
		}
		if failOnce {
			failOnce = false
			return nil, errors.New("simulated network error")
		}
		binName := targetBin
		if runtime.GOOS == "windows" {
			binName += ".cmd"
		}
		shimPath := filepath.Join(lsp.ManagedBinDir(), binName)
		if err := os.MkdirAll(filepath.Dir(shimPath), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(shimPath, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			return nil, err
		}
		close(installDone)
		return &lsp.InstallResult{
			LanguageID:  langKey,
			BinaryName:  targetBin,
			BinaryPath:  shimPath,
			PackageDir:  filepath.Join(lsp.ManagedRootDir(), "packages", langKey),
			RuntimeInfo: "mock",
		}, nil
	}

	app.openSettings("lsp")
	tt := ui.NewTester(app.view, 1280, 820)
	tt.Frame()

	if !tt.HasText("托管目录：" + managedDir) {
		t.Fatalf("expected managed LSP directory banner in Settings; texts=%v", tt.Texts())
	}

	// 1. Trigger failing install first -> inline error message should appear cleanly.
	app.startManagedLSPInstall(targetLang)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		running, _, _, errStr := app.lspInstallSnapshot(targetLang)
		if !running && errStr != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	tt.Frame()
	if !tt.HasText("安装失败：simulated network error") {
		t.Fatalf("expected inline install error message; texts=%v", tt.Texts())
	}

	// 2. Retry install -> succeeds, creates managed binary, and shows "托管" badge!
	app.startManagedLSPInstall(targetLang)
	select {
	case <-installDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for mock managed LSP install")
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		running, _, _, _ := app.lspInstallSnapshot(targetLang)
		if !running {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	tt.Frame()

	if !lsp.IsManagedBinary(targetBin) {
		t.Fatalf("expected %s to be recognized as Gode-managed binary", targetBin)
	}
	if !tt.HasText("托管") {
		t.Fatalf("expected Managed (托管) badge after installing %s; texts=%v", targetLang, tt.Texts())
	}

	// 3. Uninstall managed binary -> removes shim cleanly.
	app.uninstallManagedLSP(targetLang)
	tt.Frame()
	if lsp.IsManagedBinary(targetBin) {
		t.Fatalf("expected %s removed after uninstallManagedLSP", targetBin)
	}
}
