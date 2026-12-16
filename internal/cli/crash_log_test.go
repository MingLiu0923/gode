package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
)

func TestSetupCrashLogPathCreatesDirAndRotatesOversized(t *testing.T) {
	t.Cleanup(func() {
		_ = debug.SetCrashOutput(nil, debug.CrashOptions{})
	})

	dir := t.TempDir()
	logPath := filepath.Join(dir, "nested", "logs", "crash.log")

	// 1. Creates missing parent directories and crash log file.
	if err := setupCrashLogPath(logPath); err != nil {
		t.Fatalf("setupCrashLogPath(new): %v", err)
	}
	info, err := os.Stat(logPath)
	if err != nil {
		t.Fatalf("expected crash log file created: %v", err)
	}
	if info.Size() != 0 {
		t.Fatalf("expected empty newly created crash log, got size=%d", info.Size())
	}

	// 2. Preserves existing log under maxCrashLogBytes (append mode).
	small := []byte("previous crash summary\n")
	if err := os.WriteFile(logPath, small, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := setupCrashLogPath(logPath); err != nil {
		t.Fatalf("setupCrashLogPath(small): %v", err)
	}
	gotSmall, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotSmall, small) {
		t.Fatalf("expected small crash log preserved, got %q", gotSmall)
	}

	// 3. Truncates existing log exceeding maxCrashLogBytes (1 MiB).
	oversized := bytes.Repeat([]byte("x"), maxCrashLogBytes+256)
	if err := os.WriteFile(logPath, oversized, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := setupCrashLogPath(logPath); err != nil {
		t.Fatalf("setupCrashLogPath(oversized): %v", err)
	}
	infoAfter, err := os.Stat(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if infoAfter.Size() != 0 {
		t.Fatalf("expected oversized crash log truncated to 0, got %d", infoAfter.Size())
	}

	// 4. Empty path fails cleanly.
	if err := setupCrashLogPath(""); err == nil {
		t.Fatalf("expected empty crash log path to return error")
	}
}

func TestDefaultCrashLogPathAndTestSkip(t *testing.T) {
	p, err := defaultCrashLogPath()
	if err != nil {
		t.Fatalf("defaultCrashLogPath: %v", err)
	}
	slash := filepath.ToSlash(p)
	if !strings.HasSuffix(slash, "/gode/crash.log") {
		t.Fatalf("expected crash log path ending in /gode/crash.log, got %q", p)
	}
	if runtime.GOOS == "darwin" && !strings.Contains(slash, "/Library/Logs/gode/crash.log") {
		t.Fatalf("expected macOS crash log under Library/Logs/gode/crash.log, got %q", p)
	}

	// Calling setupCrashLog during `go test` must be a safe no-op.
	t.Setenv("GODE_NO_CRASH_LOG", "1")
	setupCrashLog()
}
