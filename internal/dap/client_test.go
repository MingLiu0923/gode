package dap

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestNormalizeProgram(t *testing.T) {
	root := t.TempDir()
	cmdWeb := filepath.Join(root, "cmd", "web")
	if err := os.MkdirAll(cmdWeb, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cmdWeb, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cmdWeb, "wire_gen.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		in   string
		want string
	}{
		{"", "."},
		{".", "."},
		{"cmd/web", "./cmd/web"},
		{"./cmd/web", "./cmd/web"},
		{"cmd/web/main.go", "./cmd/web"},
		{"./cmd/web/main.go", "./cmd/web"},
		{filepath.Join(cmdWeb, "main.go"), cmdWeb},
	}
	for _, tc := range tests {
		if got := normalizeProgram(root, tc.in); got != tc.want {
			t.Errorf("normalizeProgram(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestEnsurePathInEnv(t *testing.T) {
	sep := string(filepath.ListSeparator)
	env := []string{"HOME=/tmp", "PATH=/usr/bin" + sep + "/bin"}
	out := ensurePathInEnv(env, "/opt/go/bin", "/usr/bin", "/opt/dlv/bin")
	var gotPath string
	for _, kv := range out {
		if strings.HasPrefix(kv, "PATH=") {
			gotPath = kv[len("PATH="):]
		}
	}
	parts := filepath.SplitList(gotPath)
	if len(parts) != 4 || parts[0] != "/opt/go/bin" || parts[1] != "/opt/dlv/bin" {
		t.Fatalf("unexpected PATH: %v", parts)
	}
}

func TestBuildErrorSummarySkipsNoise(t *testing.T) {
	c := &Client{
		snap: Snapshot{
			Output: []string{
				"WARNING: undefined behavior - version of Delve is too old",
				"Type 'dlv help' for list of commands.",
				"Build Error: go build ./cmd/web",
				"./cmd/web/main.go:12:5: undefined: foo",
			},
		},
	}
	got := c.buildErrorSummary()
	if strings.Contains(got, "WARNING: undefined behavior") || strings.Contains(got, "Type 'dlv help'") {
		t.Fatalf("expected noise filtered out, got %q", got)
	}
	if !strings.Contains(got, "undefined: foo") {
		t.Fatalf("expected compiler error retained, got %q", got)
	}
}

func TestStartDebugMainBreakpointStepEvalOutputAndCleanup(t *testing.T) {
	if _, err := findDlv(); err != nil {
		t.Skipf("dlv not installed: %v", err)
	}
	dir := t.TempDir()
	goMod := "module example.com/dbgdemo\n\ngo 1.24\n"
	mainGo := `package main

import "fmt"

func main() {
	x := 41
	y := x + 1
	fmt.Println("result:", y)
}
`
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatal(err)
	}
	mainPath := filepath.Join(dir, "main.go")
	if err := os.WriteFile(mainPath, []byte(mainGo), 0o644); err != nil {
		t.Fatal(err)
	}

	pausedCh := make(chan Snapshot, 8)
	exitedCh := make(chan Snapshot, 8)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	client, err := Start(ctx, dir, LaunchConfig{
		Mode:    "debug",
		Program: ".",
	}, map[string][]BreakpointSpec{
		mainPath: {{Line: 7}},
	}, func(s Snapshot) {
		switch s.State {
		case "paused":
			select {
			case pausedCh <- s:
			default:
			}
		case "exited":
			select {
			case exitedCh <- s:
			default:
			}
		}
	})
	if err != nil {
		if strings.Contains(err.Error(), "operation not permitted") {
			t.Skipf("sandbox blocks loopback dlv dap TCP: %v", err)
		}
		t.Fatalf("Start failed: %v", err)
	}
	tempBin := client.tempBin
	defer client.Close()

	// Wait for breakpoint at line 7
	select {
	case snap := <-pausedCh:
		if snap.CurrentLine != 7 {
			t.Fatalf("expected pause at line 7, got %d", snap.CurrentLine)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for breakpoint; snap=%+v", client.Snapshot())
	}

	// Step over line 7 -> line 8 and evaluate y == 42
	if err := client.StepOver(ctx); err != nil {
		t.Fatalf("StepOver failed: %v", err)
	}
	select {
	case snap := <-pausedCh:
		if snap.CurrentLine != 8 {
			t.Fatalf("expected pause at line 8 after StepOver, got %d", snap.CurrentLine)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for StepOver pause")
	}

	val, typ, err := client.Evaluate(ctx, "y", 0)
	if err != nil {
		t.Fatalf("Evaluate(y) failed: %v", err)
	}
	if val != "42" || typ != "int" {
		t.Fatalf("Evaluate(y) = (%q, %q), want (\"42\", \"int\")", val, typ)
	}

	// Continue to exit and verify target stdout ("result: 42") was captured!
	if err := client.Continue(ctx); err != nil {
		t.Fatalf("Continue failed: %v", err)
	}
	select {
	case <-exitedCh:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for exit")
	}
	time.Sleep(150 * time.Millisecond)
	snap := client.Snapshot()
	if !slices.Contains(snap.Output, "result: 42") {
		t.Fatalf("expected target stdout 'result: 42' in Output, got %q", snap.Output)
	}

	// Ensure workspace was NOT littered with __debug_bin* files
	entries, _ := os.ReadDir(dir)
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), "__debug_bin") {
			t.Fatalf("dlv littered workspace with %s", ent.Name())
		}
	}

	// Close cleans up tempBin
	_ = client.Close()
	if tempBin != "" {
		if _, err := os.Stat(tempBin); !os.IsNotExist(err) {
			t.Fatalf("expected tempBin %s to be removed on Close", tempBin)
		}
	}
}

func TestStartDebugTestModeAndBuildErrorDetail(t *testing.T) {
	if _, err := findDlv(); err != nil {
		t.Skipf("dlv not installed: %v", err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/testdbg\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pkgDir := filepath.Join(dir, "pkg", "mathx")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	testPath := filepath.Join(pkgDir, "add_test.go")
	testSrc := `package mathx

import "testing"

func TestAdd(t *testing.T) {
	a := 10
	b := 32
	if a+b != 42 {
		t.Fatalf("got %d", a+b)
	}
}
`
	if err := os.WriteFile(testPath, []byte(testSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Test mode with relative path without "./" (should normalize cleanly to ./pkg/mathx)
	pausedCh := make(chan Snapshot, 4)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c, err := Start(ctx, dir, LaunchConfig{
		Mode:    "test",
		Program: "pkg/mathx",
		Args:    []string{"-test.run", "^TestAdd$"},
	}, map[string][]BreakpointSpec{
		testPath: {{Line: 8}},
	}, func(s Snapshot) {
		if s.State == "paused" {
			select {
			case pausedCh <- s:
			default:
			}
		}
	})
	if err != nil {
		if strings.Contains(err.Error(), "operation not permitted") {
			t.Skipf("sandbox blocks loopback dlv dap TCP: %v", err)
		}
		t.Fatalf("test mode Start failed: %v", err)
	}
	select {
	case snap := <-pausedCh:
		if snap.CurrentLine != 8 {
			t.Fatalf("expected pause at line 8, got %d", snap.CurrentLine)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for test breakpoint")
	}
	_ = c.Close()

	// 2. Build error on root "." (no Go files) must include real build detail in error
	ctx2, cancel2 := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel2()
	_, err = Start(ctx2, dir, LaunchConfig{
		Mode:    "debug",
		Program: ".",
	}, nil, nil)
	if err == nil {
		t.Fatalf("expected build error when debugging empty root dir")
	}
	if !strings.Contains(err.Error(), "no Go files") {
		t.Fatalf("expected enriched error containing 'no Go files', got: %v", err)
	}
}
