package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gode/internal/dap"
)

// newDebugWorkspace writes rel-path -> content files into a temp module and opens a
// headless engine on it.
func newDebugWorkspace(t *testing.T, files map[string]string) (*Engine, string) {
	t.Helper()
	root := t.TempDir()
	for rel, body := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	eng, err := New(root, "headless")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	return eng, root
}

// launchInBackground starts a debug session and returns a channel that receives
// DebugLaunch's error once it returns.
func launchInBackground(eng *Engine, cfg dap.LaunchConfig) <-chan error {
	done := make(chan error, 1)
	go func() {
		_, err := eng.DebugLaunch(context.Background(), cfg)
		done <- err
	}()
	return done
}

// waitDebugState polls DebugState until pred holds or the timeout elapses.
func waitDebugState(t *testing.T, eng *Engine, timeout time.Duration, pred func(*dap.Snapshot) bool) *dap.Snapshot {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		snap, _ := eng.DebugState(context.Background())
		if snap != nil && pred(snap) {
			return snap
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for debug state; last=%+v", snap)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func isBuildingOutput(snap *dap.Snapshot) bool {
	return snap != nil && len(snap.Output) > 0 && strings.HasPrefix(snap.Output[len(snap.Output)-1], "Building")
}

// TestDebugStateStaysStartingWhileBuilding: while Delve compiles the program the
// shared debug state must remain "starting" (so the UI keeps its cancel button and MCP
// does not report a running debuggee), even though dlv already emits build output.
func TestDebugStateStaysStartingWhileBuilding(t *testing.T) {
	eng, _ := newDebugWorkspace(t, map[string]string{
		"go.mod":  "module example.com/starting\n\ngo 1.24\n",
		"main.go": "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"hi\")\n}\n",
	})
	var (
		mu       sync.Mutex
		states   []string
		returned atomic.Bool
	)
	eng.SetHooks(func() {
		if returned.Load() {
			return
		}
		snap, _ := eng.DebugState(context.Background())
		if isBuildingOutput(snap) {
			mu.Lock()
			states = append(states, snap.State)
			mu.Unlock()
		}
	}, nil)
	err := <-launchInBackground(eng, dap.LaunchConfig{Mode: "debug", Program: "."})
	returned.Store(true)
	if err != nil {
		t.Skipf("Delve unavailable: %v", err)
	}
	defer func() { _, _ = eng.DebugControl(context.Background(), "stop") }()

	mu.Lock()
	defer mu.Unlock()
	if len(states) == 0 {
		t.Fatalf("expected DebugState to expose dlv build output while compiling")
	}
	for _, st := range states {
		if st != "starting" {
			t.Fatalf("DebugState while building = %q, want \"starting\" (all: %v)", st, states)
		}
	}
}
