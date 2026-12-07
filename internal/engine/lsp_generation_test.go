package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gode/internal/lsp"
)

// newFakeGoLSPEngine configures the lifecycle fake LSP helper as the Go server
// with lazy auto-start enabled and a short idle-reap timeout.
func newFakeGoLSPEngine(t *testing.T) (*Engine, string) {
	t.Helper()
	ws := t.TempDir()
	goFile := filepath.Join(ws, "main.go")
	if err := os.WriteFile(goFile, []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GODE_LIFECYCLE_LSP_LOG", filepath.Join(ws, "fake-lsp.log"))

	eng, err := New(ws, "headless")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	eng.SetLSPIdleTimeout(80 * time.Millisecond)
	eng.ConfigureLSPs([]lsp.ServerConfig{{
		Name:       "fake-go",
		Command:    exe,
		Args:       []string{"-test.run=^TestHelperLifecycleFakeLSPServer$"},
		LanguageID: "go",
	}})
	eng.SetAutoStartLSP(true)
	return eng, goFile
}

func waitForGoLSP(t *testing.T, eng *Engine, want bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if (eng.getLSPForLang("go") != nil) == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for go LSP active=%v", want)
}

// TestIdleReapedLSPIgnoresLateDisconnectAndRestarts reproduces the "gopls never
// restarts after idle reap" bug: the reaped client's readLoop reports
// "disconnected" after reapIdleLSP already set "idle"; that stale callback used to
// overwrite the status so ensureLSPForLang refused to start the server again.
func TestIdleReapedLSPIgnoresLateDisconnectAndRestarts(t *testing.T) {
	eng, goFile := newFakeGoLSPEngine(t)

	if _, err := eng.GetOrOpenDocument(goFile); err != nil {
		t.Fatal(err)
	}
	waitForGoLSP(t, eng, true)

	eng.CloseDocument(goFile)
	waitForGoLSP(t, eng, false)

	// The reaped server process exits asynchronously; its late "disconnected"
	// callback must not clobber the idle state.
	stableUntil := time.Now().Add(600 * time.Millisecond)
	for time.Now().Before(stableUntil) {
		if _, status := eng.LSPStatusForLanguage("go"); status != "idle" {
			t.Fatalf("idle-reaped LSP status changed to %q; stale client callback leaked through", status)
		}
		time.Sleep(10 * time.Millisecond)
	}

	if _, err := eng.GetOrOpenDocument(goFile); err != nil {
		t.Fatal(err)
	}
	waitForGoLSP(t, eng, true)
}

// TestStaleLSPStatusCallbackCannotClobberNewerClient verifies status callbacks are
// bound to the start generation that created them: once a newer client replaced
// the old one, the old client's callbacks must not nil the new client or rewrite
// its status.
func TestStaleLSPStatusCallbackCannotClobberNewerClient(t *testing.T) {
	eng, goFile := newFakeGoLSPEngine(t)
	if _, err := eng.GetOrOpenDocument(goFile); err != nil {
		t.Fatal(err)
	}
	waitForGoLSP(t, eng, true)

	eng.lspMu.RLock()
	ent := eng.lspEntries["go"]
	staleGen := ent.gen
	eng.lspMu.RUnlock()
	stale := eng.lspClientStatusHandler(ent, staleGen)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := eng.StartLSPByKey(ctx, "go"); err != nil {
		t.Fatalf("restart: %v", err)
	}
	fresh := eng.getLSPForLang("go")
	if fresh == nil {
		t.Fatalf("expected restarted client")
	}

	stale("disconnected")
	stale("error: workspace load failed")
	// Also give the replaced client's real readLoop time to report its exit.
	time.Sleep(400 * time.Millisecond)

	if got := eng.getLSPForLang("go"); got != fresh {
		t.Fatalf("stale callback replaced/cleared the newer client: got %p want %p", got, fresh)
	}
	if _, status := eng.LSPStatusForLanguage("go"); status != fresh.ReadyStatus() {
		t.Fatalf("stale callback rewrote newer client's status to %q", status)
	}
	eng.lspMu.RLock()
	starting := eng.lspEntries["go"].starting
	eng.lspMu.RUnlock()
	if starting {
		t.Fatalf("entry must not be stuck in starting")
	}

	// A callback from the current generation is still honored (crash detection).
	eng.lspMu.RLock()
	curEnt := eng.lspEntries["go"]
	curGen := curEnt.gen
	eng.lspMu.RUnlock()
	eng.lspClientStatusHandler(curEnt, curGen)("disconnected")
	if eng.getLSPForLang("go") != nil {
		t.Fatalf("current-generation disconnect should clear the client")
	}
	if _, status := eng.LSPStatusForLanguage("go"); status != "disconnected" {
		t.Fatalf("current-generation disconnect should set status, got %q", status)
	}
}
