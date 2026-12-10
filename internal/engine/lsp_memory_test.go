package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui/editor"

	"gode/internal/lsp"
)

func waitForActiveLSPDocs(t *testing.T, eng *Engine, wantActive int) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		_, active, _, _ := eng.ActiveLSPDocStats()
		if active == wantActive {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	total, active, hib, tagged := eng.ActiveLSPDocStats()
	t.Fatalf("timed out waiting for activeInLSP=%d (got total=%d active=%d hib=%d tagged=%d)", wantActive, total, active, hib, tagged)
}

func waitForTaggedViews(t *testing.T, eng *Engine, want int) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		_, _, _, tagged := eng.ActiveLSPDocStats()
		if tagged == want {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	total, active, hib, tagged := eng.ActiveLSPDocStats()
	t.Fatalf("timed out waiting for taggedViews=%d (got total=%d active=%d hib=%d tagged=%d)", want, total, active, hib, tagged)
}

func TestLSPColdTabHibernationAndDirtyPinning(t *testing.T) {
	eng, mainFile := newFakeGoLSPEngine(t)
	eng.SetLSPIdleTimeout(10 * time.Second)
	ws := eng.RootDir()

	files := []string{mainFile}
	for i := 1; i <= 4; i++ {
		p := filepath.Join(ws, fmt.Sprintf("f%d.go", i))
		if err := os.WriteFile(p, []byte(fmt.Sprintf("package main\nfunc f%d() {}\n", i)), 0o644); err != nil {
			t.Fatal(err)
		}
		files = append(files, p)
	}

	var docs []*Document
	for _, p := range files {
		d, err := eng.GetOrOpenDocument(p)
		if err != nil {
			t.Fatal(err)
		}
		docs = append(docs, d)
	}
	waitForGoLSP(t, eng, true)
	waitForActiveLSPDocs(t, eng, 5)

	// Mark the 5th doc dirty so hibernation must keep it hot even beyond maxHotClean.
	dirtyDoc := docs[4]
	dirtyDoc.Buffer.Edit(editor.Edit{Start: 0, End: 0, Text: "// dirty\n"})

	// Keep pinned=files[0], MRU=[f0, f1, f2, f3, dirty], maxHotClean=2 -> f0, f1 + dirty stay hot; f2, f3 hibernate.
	hibCount := eng.HibernateColdLSPDocs([]string{files[0]}, files, 2)
	if hibCount != 2 {
		t.Fatalf("HibernateColdLSPDocs hibernated %d docs, want 2", hibCount)
	}
	total, active, hib, _ := eng.ActiveLSPDocStats()
	if total != 5 || active != 3 || hib != 2 {
		t.Fatalf("ActiveLSPDocStats = (%d,%d,%d), want (5,3,2)", total, active, hib)
	}

	// Focusing a previously hibernated doc wakes it seamlessly and hibernates the coldest clean doc.
	mru2 := []string{files[3], files[0], files[1], files[2], files[4]}
	hibCount2 := eng.HibernateColdLSPDocs([]string{files[3]}, mru2, 2)
	if hibCount2 != 1 {
		t.Fatalf("second HibernateColdLSPDocs hibernated %d docs, want 1", hibCount2)
	}
	total, active, hib, _ = eng.ActiveLSPDocStats()
	if total != 5 || active != 3 || hib != 2 {
		t.Fatalf("after wake ActiveLSPDocStats = (%d,%d,%d), want (5,3,2)", total, active, hib)
	}
	docs[3].mu.Lock()
	woke := docs[3].lspClient != nil
	docs[3].mu.Unlock()
	if !woke {
		t.Fatalf("expected focused hibernated doc %s to wake back into LSP", files[3])
	}
}

func TestLSPDeferredOpenAndBuildTagShortTTLReap(t *testing.T) {
	ws := t.TempDir()
	mainFile := filepath.Join(ws, "main.go")
	wireFile := filepath.Join(ws, "wire.go")
	if err := os.WriteFile(mainFile, []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wireFile, []byte("//go:build wireinject\n\npackage main\nfunc initWire() {}\n"), 0o644); err != nil {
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
	eng.SetLSPIdleTimeout(10 * time.Second)
	eng.SetLSPTaggedIdleTimeout(80 * time.Millisecond)
	eng.ConfigureLSPs([]lsp.ServerConfig{{
		Name:       "fake-go",
		Command:    exe,
		Args:       []string{"-test.run=^TestHelperLifecycleFakeLSPServer$"},
		LanguageID: "go",
	}})
	eng.SetAutoStartLSP(true)

	// Deferred open (e.g. background session restore) must NOT eagerly launch LSP.
	if _, err := eng.GetOrOpenDocumentDeferredLSP(mainFile); err != nil {
		t.Fatal(err)
	}
	time.Sleep(120 * time.Millisecond)
	if eng.getLSPForLang("go") != nil {
		t.Fatalf("GetOrOpenDocumentDeferredLSP unexpectedly started Go LSP eagerly")
	}

	// Opening wire.go starts the -tags=wireinject LSP view.
	wireDoc, err := eng.GetOrOpenDocument(wireFile)
	if err != nil {
		t.Fatal(err)
	}
	waitForTaggedViews(t, eng, 1)
	// Wait until the tagged LSP client is actually initialized and attached to wireDoc.
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		wireDoc.mu.Lock()
		attached := wireDoc.lspClient != nil
		wireDoc.mu.Unlock()
		if attached {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	wireDoc.mu.Lock()
	attached := wireDoc.lspClient != nil
	wireDoc.mu.Unlock()
	if !attached {
		t.Fatalf("timed out waiting for wire.go to attach to tagged LSP client")
	}

	// Verify the tagged view config got LightweightTagView enabled.
	eng.lspMu.RLock()
	var taggedLight bool
	for _, ent := range eng.lspEntries {
		if ent != nil && ent.buildTags == "wireinject" {
			taggedLight = ent.cfg.LightweightTagView
		}
	}
	eng.lspMu.RUnlock()
	if !taggedLight {
		t.Fatalf("expected wireinject LSP entry to set LightweightTagView=true")
	}

	// Switching focus away from clean wire.go to main.go must wake main.go's default
	// LSP and immediately hibernate wire.go so the tagged view reaps after 80ms—even
	// though total open tabs (2) is well below maxHotClean (8).
	hib := eng.HibernateColdLSPDocs([]string{mainFile}, []string{mainFile, wireFile}, 8)
	if hib != 1 {
		t.Fatalf("expected clean unfocused wire.go to hibernate immediately, got hibernated=%d", hib)
	}
	waitForGoLSP(t, eng, true)
	waitForTaggedViews(t, eng, 0)
	if eng.getLSPForLang("go") == nil {
		t.Fatalf("expected default Go LSP to remain alive after tagged view reaped")
	}
}

func TestLSPRestartReleasesOldViewAndWakesHot(t *testing.T) {
	eng, mainFile := newFakeGoLSPEngine(t)
	eng.SetLSPIdleTimeout(10 * time.Second)

	if _, err := eng.GetOrOpenDocument(mainFile); err != nil {
		t.Fatal(err)
	}
	waitForGoLSP(t, eng, true)

	eng.lspMu.RLock()
	oldGen := eng.lspEntries["go"].gen
	eng.lspMu.RUnlock()

	eng.HibernateColdLSPDocs([]string{mainFile}, []string{mainFile}, 8)
	eng.RestartLSP("go")

	waitForGoLSP(t, eng, true)
	eng.lspMu.RLock()
	newGen := eng.lspEntries["go"].gen
	eng.lspMu.RUnlock()
	if newGen <= oldGen {
		t.Fatalf("expected RestartLSP to advance generation (old=%d new=%d)", oldGen, newGen)
	}
}

func TestLSPHibernateAndWakeOnFocus(t *testing.T) {
	eng, mainFile := newFakeGoLSPEngine(t)
	eng.SetLSPIdleTimeout(10 * time.Second)

	doc, err := eng.GetOrOpenDocument(mainFile)
	if err != nil {
		t.Fatal(err)
	}
	waitForGoLSP(t, eng, true)
	if !eng.HasActiveLSP("go") {
		t.Fatalf("expected HasActiveLSP(go)=true while running")
	}
	if pids := eng.LSPPIDs("go"); len(pids) != 1 || pids[0] <= 0 {
		t.Fatalf("expected 1 running gopls PID, got %v", pids)
	}

	// Hibernating stops gopls cleanly without eagerly restarting and reports "hibernated".
	closed := eng.HibernateLSP("go")
	if closed != 1 {
		t.Fatalf("HibernateLSP(go) closed=%d, want 1", closed)
	}
	if eng.HasActiveLSP("go") {
		t.Fatalf("expected HasActiveLSP(go)=false after HibernateLSP")
	}
	if pids := eng.LSPPIDs("go"); len(pids) != 0 {
		t.Fatalf("expected 0 PIDs after HibernateLSP, got %v", pids)
	}
	if _, status := eng.LSPStatusForLanguage("go"); status != "hibernated" {
		t.Fatalf("expected LSPStatusForLanguage(go)=hibernated, got %q", status)
	}

	// Waking via EnsureLSPForDoc restarts gopls seamlessly.
	eng.EnsureLSPForDoc(doc)
	waitForGoLSP(t, eng, true)
	if !eng.HasActiveLSP("go") || len(eng.LSPPIDs("go")) != 1 {
		t.Fatalf("expected gopls to wake cleanly after EnsureLSPForDoc")
	}
}
