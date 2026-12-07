package engine

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gode/internal/dap"
)

func TestDiscoverMainPackagesAndPackageHasTests(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/multi\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{
		"cmd/web/main.go",
		"cmd/worker/main.go",
		"cmd/ignored/main.go",
		"app/service/svc.go",
		"app/service/svc_test.go",
		"app/model/model.go",
	} {
		abs := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		var content string
		switch rel {
		case "cmd/web/main.go", "cmd/worker/main.go":
			content = "package main\nfunc main() {}\n"
		case "cmd/ignored/main.go":
			content = "//go:build ignore\n\npackage main\nfunc main() {}\n"
		case "app/service/svc.go":
			content = "package service\n"
		case "app/service/svc_test.go":
			content = "package service\nimport \"testing\"\nfunc TestX(t *testing.T) {}\n"
		case "app/model/model.go":
			content = "package model\n"
		}
		if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	eng, err := New(root, "headless")
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	mains := eng.DiscoverMainPackages()
	if !slices.Equal(mains, []string{"./cmd/web", "./cmd/worker"}) {
		t.Fatalf("DiscoverMainPackages() = %v, want [./cmd/web ./cmd/worker]", mains)
	}
	if !eng.PackageHasTests("./app/service") {
		t.Fatalf("expected ./app/service to have tests")
	}
	if eng.PackageHasTests("./app/model") {
		t.Fatalf("expected ./app/model to have no tests")
	}
}

func TestDebugLaunchErrorSetsErrorSnapshotAndClearResets(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/faildbg\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	eng, err := New(root, "headless")
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	// Launching debug on a directory with no Go files must fail AND transition
	// DebugState to "error" with non-empty Error & Output so the UI displays it!
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, err = eng.DebugLaunch(ctx, dap.LaunchConfig{
		Mode:    "debug",
		Program: ".",
	})
	if err == nil {
		t.Fatalf("expected DebugLaunch to fail on empty workspace")
	}

	// Wait briefly to verify no late readLoop callback clobbers State="error".
	time.Sleep(100 * time.Millisecond)
	snap, err := eng.DebugState(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snap.State != "error" {
		t.Fatalf("expected DebugState.State == 'error', got %q (snap=%+v)", snap.State, snap)
	}
	if strings.TrimSpace(snap.Error) == "" {
		t.Fatalf("expected DebugState.Error to be populated, got empty")
	}
	if len(snap.Output) == 0 {
		t.Fatalf("expected DebugState.Output to include launch/error lines")
	}

	eng.DebugClear()
	snap2, _ := eng.DebugState(context.Background())
	if snap2.State != "idle" {
		t.Fatalf("expected DebugClear to reset state to 'idle', got %q", snap2.State)
	}
}
