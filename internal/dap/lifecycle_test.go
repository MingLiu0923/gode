package dap

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func requireDlv(t *testing.T) {
	t.Helper()
	if _, err := findDlv(); err != nil {
		t.Skipf("dlv not installed: %v", err)
	}
}

// writeModule creates a temporary Go module from rel-path -> content pairs.
func writeModule(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for rel, body := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func lastLineHasPrefix(lines []string, prefix string) bool {
	return len(lines) > 0 && strings.HasPrefix(lines[len(lines)-1], prefix)
}

// TestStartReportsStartingWhileBuilding: dlv's "Building ." output arrives while the
// program is still compiling; snapshots emitted then must say "starting", not
// "running", and once Start returns the session must have left "starting".
func TestStartReportsStartingWhileBuilding(t *testing.T) {
	requireDlv(t)
	dir := writeModule(t, map[string]string{
		"go.mod":  "module example.com/startingstate\n\ngo 1.24\n",
		"main.go": "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"hi\")\n}\n",
	})

	var (
		mu          sync.Mutex
		buildStates []string
		returned    atomic.Bool
	)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, err := Start(ctx, dir, LaunchConfig{Mode: "debug", Program: "."}, nil, func(s Snapshot) {
		if returned.Load() || !lastLineHasPrefix(s.Output, "Building") {
			return
		}
		mu.Lock()
		buildStates = append(buildStates, s.State)
		mu.Unlock()
	})
	returned.Store(true)
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer client.Close()

	mu.Lock()
	states := append([]string(nil), buildStates...)
	mu.Unlock()
	if len(states) == 0 {
		t.Fatalf("expected dlv to report \"Building\" output while compiling")
	}
	for _, st := range states {
		if st != "starting" {
			t.Fatalf("snapshot emitted while building has state %q, want \"starting\" (all: %v)", st, states)
		}
	}
	if st := client.Snapshot().State; st == "starting" {
		t.Fatalf("Start returned but the session still reports %q", st)
	}
	waitCtx, waitCancel := context.WithTimeout(ctx, 10*time.Second)
	defer waitCancel()
	if snap := client.WaitUntilStopped(waitCtx); snap.State != "exited" {
		t.Fatalf("expected program to run to exit, got %q", snap.State)
	}
}

// TestWaitUntilStoppedKeepsWaitingWhileStarting: a session that has not started
// running yet has not stopped either, so WaitUntilStopped must keep waiting.
func TestWaitUntilStoppedKeepsWaitingWhileStarting(t *testing.T) {
	c, _ := newFakeClient(t, LaunchConfig{Mode: "debug", Program: "."}, false, nil, nil)
	if st := c.Snapshot().State; st != "starting" {
		t.Fatalf("a freshly connected client must report \"starting\", got %q", st)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	begin := time.Now()
	snap := c.WaitUntilStopped(ctx)
	if elapsed := time.Since(begin); elapsed < 100*time.Millisecond {
		t.Fatalf("WaitUntilStopped returned after %v with state %q; it must wait while starting", elapsed, snap.State)
	}
}
