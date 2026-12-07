package dap

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestStepOverThenImmediateContinue reproduces the MCP flow `debug_control step_over`
// followed straight away by `continue`: waiting for the step to settle must return a
// paused snapshot at the next line so the follow-up continue is accepted by Delve.
func TestStepOverThenImmediateContinue(t *testing.T) {
	if _, err := findDlv(); err != nil {
		t.Skipf("dlv not installed: %v", err)
	}
	dir := t.TempDir()
	mainGo := `package main

import "fmt"

func main() {
	x := 41
	y := x + 1
	z := y * 2
	fmt.Println("result:", z)
}
`
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/stepdemo\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mainPath := filepath.Join(dir, "main.go")
	if err := os.WriteFile(mainPath, []byte(mainGo), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	client, err := Start(ctx, dir, LaunchConfig{Mode: "debug", Program: "."},
		map[string][]BreakpointSpec{mainPath: {{Line: 7}}}, nil)
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer client.Close()

	waitCtx, waitCancel := context.WithTimeout(ctx, 15*time.Second)
	snap := client.WaitUntilStopped(waitCtx)
	waitCancel()
	if snap.State != "paused" || snap.CurrentLine != 7 {
		t.Fatalf("expected pause at line 7, got state=%s line=%d", snap.State, snap.CurrentLine)
	}

	if err := client.StepOver(ctx); err != nil {
		t.Fatalf("StepOver: %v", err)
	}
	stepCtx, stepCancel := context.WithTimeout(ctx, 10*time.Second)
	snap = client.WaitUntilStopped(stepCtx)
	stepCancel()
	if snap.State != "paused" || snap.CurrentLine != 8 {
		t.Fatalf("expected paused at line 8 after step over, got state=%s line=%d", snap.State, snap.CurrentLine)
	}

	if err := client.Continue(ctx); err != nil {
		t.Fatalf("Continue right after a settled step must succeed: %v", err)
	}
	endCtx, endCancel := context.WithTimeout(ctx, 10*time.Second)
	snap = client.WaitUntilStopped(endCtx)
	endCancel()
	if snap.State != "exited" {
		t.Fatalf("expected program to exit after continue, got state=%s line=%d", snap.State, snap.CurrentLine)
	}
}

// TestRapidDoubleStepSettlesOnFreshLocation mimics pressing F8 twice quickly: the second
// step is sent while the first stop may still be refreshing. The session must settle on
// a fresh paused location (never a stale pre-step one) and accept a follow-up continue.
func TestRapidDoubleStepSettlesOnFreshLocation(t *testing.T) {
	if _, err := findDlv(); err != nil {
		t.Skipf("dlv not installed: %v", err)
	}
	dir := t.TempDir()
	mainGo := `package main

import "fmt"

func main() {
	a := 1
	b := a + 1
	c := b + 1
	d := c + 1
	e := d + 1
	fmt.Println(a, b, c, d, e)
}
`
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/stepdemo2\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mainPath := filepath.Join(dir, "main.go")
	if err := os.WriteFile(mainPath, []byte(mainGo), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	client, err := Start(ctx, dir, LaunchConfig{Mode: "debug", Program: "."},
		map[string][]BreakpointSpec{mainPath: {{Line: 6}}}, nil)
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer client.Close()

	waitCtx, waitCancel := context.WithTimeout(ctx, 15*time.Second)
	snap := client.WaitUntilStopped(waitCtx)
	waitCancel()
	if snap.State != "paused" || snap.CurrentLine != 6 {
		t.Fatalf("expected pause at line 6, got state=%s line=%d", snap.State, snap.CurrentLine)
	}

	if err := client.StepOver(ctx); err != nil {
		t.Fatalf("first StepOver: %v", err)
	}
	// Second step fires without waiting; Delve may reject it while running, which is fine.
	_ = client.StepOver(ctx)

	settleCtx, settleCancel := context.WithTimeout(ctx, 10*time.Second)
	snap = client.WaitUntilStopped(settleCtx)
	settleCancel()
	if snap.State != "paused" || snap.CurrentLine <= 6 || len(snap.Stack) == 0 {
		t.Fatalf("expected a fresh paused location after line 6, got state=%s line=%d frames=%d",
			snap.State, snap.CurrentLine, len(snap.Stack))
	}
	time.Sleep(300 * time.Millisecond) // let any late refresh land before asserting stability
	if again := client.Snapshot(); again.State != "paused" || again.CurrentLine < snap.CurrentLine {
		t.Fatalf("snapshot regressed after settling: state=%s line=%d (was %d)", again.State, again.CurrentLine, snap.CurrentLine)
	}
	if err := client.Continue(ctx); err != nil {
		t.Fatalf("Continue after settled double step: %v", err)
	}
	endCtx, endCancel := context.WithTimeout(ctx, 10*time.Second)
	snap = client.WaitUntilStopped(endCtx)
	endCancel()
	if snap.State != "exited" {
		t.Fatalf("expected exit after continue, got state=%s", snap.State)
	}
}
