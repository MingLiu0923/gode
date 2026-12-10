package engine

import (
	"context"
	"errors"
	"testing"
	"time"

	"gode/internal/dap"
)

func TestDebugLaunchWaitsForPriorCloseBeforeStarting(t *testing.T) {
	eng, err := New(t.TempDir(), "gui")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer func() { _ = eng.Close() }()

	// Simulate an in-flight Stop/Close still releasing the previous process & port.
	closingCh := make(chan struct{})
	eng.dapMu.Lock()
	eng.dapCloseDone = closingCh
	eng.dapMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err = eng.DebugLaunch(ctx, dap.LaunchConfig{Mode: "debug", Program: "."})
	elapsed := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded while waiting on in-flight close, got %v", err)
	}
	if elapsed < 100*time.Millisecond {
		t.Fatalf("DebugLaunch returned too early (%v) without waiting for prior Close", elapsed)
	}
	close(closingCh)
}
