package ui

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/egoist/mygo"

	"gode/internal/config"
	"gode/internal/engine"
)

func TestOpenWindowSnapshotOrderAndQuitProtection(t *testing.T) {
	wsA := t.TempDir()
	wsB := t.TempDir()

	engA, err := engine.New(wsA, "gui")
	if err != nil {
		t.Fatalf("engineA: %v", err)
	}
	t.Cleanup(func() { engA.Close() })
	engB, err := engine.New(wsB, "gui")
	if err != nil {
		t.Fatalf("engineB: %v", err)
	}
	t.Cleanup(func() { engB.Close() })

	appA := NewApp(engA, "MCP", filepath.Join(t.TempDir(), "settings.json"))
	cleanupTestApp(t, appA)
	appB := NewApp(engB, "MCP", filepath.Join(t.TempDir(), "settings.json"))
	cleanupTestApp(t, appB)

	// Isolate global window registry state for this test.
	winRegMu.Lock()
	savedApps := windowApps
	savedOrder := windowOrder
	savedFocused := lastFocusedWin
	savedPrimary := primaryApp
	windowApps = map[*mygo.Window]*App{}
	windowOrder = nil
	lastFocusedWin = nil
	primaryApp = nil
	winRegMu.Unlock()
	sessFile := filepath.Join(t.TempDir(), "open_windows.json")
	prevSave := saveOpenWindowsFunc
	saveOpenWindowsFunc = func(ws []string) error {
		return config.SaveOpenWindowsTo(sessFile, ws)
	}
	prevQuitting := appQuitting.Swap(false)
	prevRestoring := restoringWindows.Swap(false)
	t.Cleanup(func() {
		winRegMu.Lock()
		windowApps = savedApps
		windowOrder = savedOrder
		lastFocusedWin = savedFocused
		primaryApp = savedPrimary
		winRegMu.Unlock()
		saveOpenWindowsFunc = prevSave
		appQuitting.Store(prevQuitting)
		restoringWindows.Store(prevRestoring)
		stopGoplsMemLoop()
	})

	winA := &mygo.Window{}
	winB := &mygo.Window{}
	registerWindowApp(winA, appA)
	registerWindowApp(winB, appB)

	// Focus B -> B is saved at index 0 (primary restored window), A follows.
	markWindowFocused(winB)
	wantBA := []string{filepath.Clean(wsB), filepath.Clean(wsA)}
	if got := config.LoadOpenWindowsFrom(sessFile); !slices.Equal(got, wantBA) {
		t.Fatalf("saved open windows after focus B = %v, want %v", got, wantBA)
	}

	// Manually closing B (not quitting) shrinks saved list to [wsA].
	unregisterWindowApp(winB)
	wantA := []string{filepath.Clean(wsA)}
	if got := config.LoadOpenWindowsFrom(sessFile); !slices.Equal(got, wantA) {
		t.Fatalf("saved open windows after closing B manually = %v, want %v", got, wantA)
	}

	// Reopen B, focus A -> saved list is [wsA, wsB].
	registerWindowApp(winB, appB)
	markWindowFocused(winA)
	wantAB := []string{filepath.Clean(wsA), filepath.Clean(wsB)}
	if got := config.LoadOpenWindowsFrom(sessFile); !slices.Equal(got, wantAB) {
		t.Fatalf("saved open windows after focus A = %v, want %v", got, wantAB)
	}

	// Simulate Cmd+Q: MarkAppQuitting preserves BOTH [wsA, wsB] even as windows close sequentially!
	MarkAppQuitting()
	unregisterWindowApp(winB)
	unregisterWindowApp(winA)
	clearAppQuitting()
	if got := config.LoadOpenWindowsFrom(sessFile); !slices.Equal(got, wantAB) {
		t.Fatalf("saved open windows after Cmd+Q = %v, want preserved %v", got, wantAB)
	}
}
