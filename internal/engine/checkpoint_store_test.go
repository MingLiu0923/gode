package engine

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui/editor"
)

func decodePersistedCheckpointFile(t *testing.T, path string) persistedCheckpointState {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	gr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	defer gr.Close()
	body, err := io.ReadAll(gr)
	if err != nil {
		t.Fatalf("gzip read: %v", err)
	}
	var st persistedCheckpointState
	if err := json.Unmarshal(body, &st); err != nil {
		t.Fatalf("json unmarshal: %v", err)
	}
	return st
}

func TestCheckpointStoreRoundTripAndRestoreAcrossRestart(t *testing.T) {
	ws := t.TempDir()
	storePath := filepath.Join(t.TempDir(), "ws-ai-checkpoints.json.gz")

	appPath := filepath.Join(ws, "app.go")
	origApp := "package main\n\nfunc main() {\n\tprintln(\"v0\")\n}\n"
	if err := os.WriteFile(appPath, []byte(origApp), 0o644); err != nil {
		t.Fatal(err)
	}

	// Session 1: Turn 1 edits app.go; Turn 2 edits app.go again + creates helper.go.
	eng1, err := New(ws, "gui")
	if err != nil {
		t.Fatalf("engine.New #1: %v", err)
	}
	eng1.SetCheckpointStorePath(storePath)

	cp1 := eng1.BeginCheckpointTurn("sess-1", "cp-turn-1", "edit app v1")
	if _, err := eng1.EditFile(context.Background(), EditRequest{
		Path:    "app.go",
		OldText: `println("v0")`,
		NewText: `println("v1")`,
	}); err != nil {
		t.Fatalf("EditFile turn 1: %v", err)
	}
	if err := eng1.SaveFile(context.Background(), "app.go"); err != nil {
		t.Fatalf("SaveFile turn 1: %v", err)
	}
	eng1.EndCheckpointTurn(cp1)

	cp2 := eng1.BeginCheckpointTurn("sess-1", "cp-turn-2", "edit app v2 + helper")
	if _, err := eng1.EditFile(context.Background(), EditRequest{
		Path:    "app.go",
		OldText: `println("v1")`,
		NewText: `println("v2")`,
	}); err != nil {
		t.Fatalf("EditFile turn 2: %v", err)
	}
	if err := eng1.SaveFile(context.Background(), "app.go"); err != nil {
		t.Fatalf("SaveFile turn 2: %v", err)
	}
	helperPath := filepath.Join(ws, "helper.go")
	if _, err := eng1.CreateWorkspaceFile(context.Background(), "helper.go", "package main\n\nfunc helper() {}\n"); err != nil {
		t.Fatalf("CreateWorkspaceFile helper.go: %v", err)
	}
	eng1.EndCheckpointTurn(cp2)

	if err := eng1.FlushCheckpointState(); err != nil {
		t.Fatalf("FlushCheckpointState: %v", err)
	}
	_ = eng1.Close()

	// Session 2 (simulated restart/update): fresh Engine loads persisted store.
	eng2, err := New(ws, "gui")
	if err != nil {
		t.Fatalf("engine.New #2: %v", err)
	}
	defer eng2.Close()
	eng2.SetCheckpointStorePath(storePath)
	if err := eng2.LoadCheckpointState(); err != nil {
		t.Fatalf("LoadCheckpointState: %v", err)
	}

	reviews := eng2.AgentEditedReviews()
	if len(reviews) != 2 {
		t.Fatalf("restored AgentEditedReviews = %d, want 2: %+v", len(reviews), reviews)
	}
	byRel := make(map[string]AgentFileReview, len(reviews))
	for _, r := range reviews {
		byRel[r.RelPath] = r
	}
	if r, ok := byRel["app.go"]; !ok || r.Added != 1 || r.Deleted != 1 || r.Created {
		t.Fatalf("unexpected restored review for app.go: %+v", r)
	}
	if r, ok := byRel["helper.go"]; !ok || !r.Created || r.Added == 0 {
		t.Fatalf("unexpected restored review for helper.go: %+v", r)
	}
	if !eng2.HasCheckpoint(cp1) || !eng2.HasCheckpoint(cp2) {
		t.Fatalf("expected both checkpoints restored: cp1=%v cp2=%v", eng2.HasCheckpoint(cp1), eng2.HasCheckpoint(cp2))
	}

	// Rewinding to cp2 should restore app.go to v1 (keeping Turn 1 review pending!)
	// and remove AI-created helper.go.
	restored2, err := eng2.RestoreToCheckpoint(cp2)
	if err != nil {
		t.Fatalf("RestoreToCheckpoint(cp2): %v", err)
	}
	if len(restored2) != 2 {
		t.Fatalf("RestoreToCheckpoint(cp2) restored = %v, want 2 files", restored2)
	}
	appBytes, err := os.ReadFile(appPath)
	if err != nil {
		t.Fatalf("read app.go after cp2 restore: %v", err)
	}
	if !strings.Contains(string(appBytes), `println("v1")`) {
		t.Fatalf("app.go after cp2 restore = %q, want v1", string(appBytes))
	}
	if _, err := os.Stat(helperPath); !os.IsNotExist(err) {
		t.Fatalf("helper.go should be removed after cp2 restore, stat err = %v", err)
	}
	if !eng2.IsAgentEdited(appPath) {
		t.Fatalf("app.go should remain under review from Turn 1 after rewinding only Turn 2")
	}
	if eng2.HasCheckpoint(cp2) || !eng2.HasCheckpoint(cp1) {
		t.Fatalf("after cp2 restore: cp2=%v (want false), cp1=%v (want true)", eng2.HasCheckpoint(cp2), eng2.HasCheckpoint(cp1))
	}

	// Rewinding to cp1 should restore app.go back to v0 and clear all pending reviews.
	if _, err := eng2.RestoreToCheckpoint(cp1); err != nil {
		t.Fatalf("RestoreToCheckpoint(cp1): %v", err)
	}
	appBytes, err = os.ReadFile(appPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(appBytes) != origApp {
		t.Fatalf("app.go after cp1 restore = %q, want %q", string(appBytes), origApp)
	}
	if revs := eng2.AgentEditedReviews(); len(revs) != 0 {
		t.Fatalf("expected 0 pending reviews after cp1 restore, got %+v", revs)
	}
}

func TestCheckpointStoreReconcilesExternalRevertAndHotExit(t *testing.T) {
	ws := t.TempDir()
	storePath := filepath.Join(t.TempDir(), "reconcile-ai-checkpoints.json.gz")

	revertedPath := filepath.Join(ws, "reverted.go")
	keptPath := filepath.Join(ws, "kept.go")
	unsavedPath := filepath.Join(ws, "unsaved.go")
	origReverted := "package main\nconst R = 1\n"
	origKept := "package main\nconst K = 1\n"
	origUnsaved := "package main\nconst U = 1\n"
	for p, body := range map[string]string{
		revertedPath: origReverted,
		keptPath:     origKept,
		unsavedPath:  origUnsaved,
	} {
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	eng1, err := New(ws, "gui")
	if err != nil {
		t.Fatal(err)
	}
	eng1.SetCheckpointStorePath(storePath)

	cp := eng1.BeginCheckpointTurn("sess-r", "cp-r", "edits")
	if _, err := eng1.EditFile(context.Background(), EditRequest{Path: "reverted.go", OldText: "R = 1", NewText: "R = 2"}); err != nil {
		t.Fatal(err)
	}
	_ = eng1.SaveFile(context.Background(), "reverted.go")
	if _, err := eng1.EditFile(context.Background(), EditRequest{Path: "kept.go", OldText: "K = 1", NewText: "K = 2"}); err != nil {
		t.Fatal(err)
	}
	_ = eng1.SaveFile(context.Background(), "kept.go")
	// unsaved.go is edited in buffer only (simulating Hot Exit unsaved AI edit).
	if _, err := eng1.EditFile(context.Background(), EditRequest{Path: "unsaved.go", OldText: "U = 1", NewText: "U = 99"}); err != nil {
		t.Fatal(err)
	}
	deletedNewPath := filepath.Join(ws, "deleted_new.go")
	if _, err := eng1.CreateWorkspaceFile(context.Background(), "deleted_new.go", "package main\n"); err != nil {
		t.Fatal(err)
	}
	eng1.EndCheckpointTurn(cp)

	if err := eng1.FlushCheckpointState(); err != nil {
		t.Fatal(err)
	}
	_ = eng1.Close()

	// Simulate external changes before restart: revert reverted.go & delete deleted_new.go.
	if err := os.WriteFile(revertedPath, []byte(origReverted), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(deletedNewPath); err != nil {
		t.Fatal(err)
	}

	// Simulate restart with Hot Exit restoring unsaved.go buffer BEFORE LoadCheckpointState.
	eng2, err := New(ws, "gui")
	if err != nil {
		t.Fatal(err)
	}
	defer eng2.Close()
	doc, err := eng2.GetOrOpenDocument(unsavedPath)
	if err != nil {
		t.Fatal(err)
	}
	doc.Buffer.EditRemote(editor.Edit{Start: 0, End: doc.Buffer.Len(), Text: "package main\nconst U = 99\n"})

	eng2.SetCheckpointStorePath(storePath)
	if err := eng2.LoadCheckpointState(); err != nil {
		t.Fatal(err)
	}

	if eng2.IsAgentEdited(revertedPath) {
		t.Fatalf("externally reverted file should be dropped during reconciliation")
	}
	if eng2.IsAgentEdited(deletedNewPath) {
		t.Fatalf("externally deleted AI-created file should be dropped during reconciliation")
	}
	if !eng2.IsAgentEdited(keptPath) {
		t.Fatalf("kept.go should remain pending review")
	}
	if !eng2.IsAgentEdited(unsavedPath) {
		t.Fatalf("unsaved.go with Hot Exit buffer should remain pending review")
	}
	if hunks := eng2.AgentFileHunks(unsavedPath); len(hunks) != 1 {
		t.Fatalf("unsaved.go hunks = %d, want 1", len(hunks))
	}
}

func TestCheckpointStoreDeduplicationGzipAndEvictionBounds(t *testing.T) {
	ws := t.TempDir()
	storePath := filepath.Join(t.TempDir(), "bounds-ai-checkpoints.json.gz")

	eng, err := New(ws, "gui")
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	// 1. Content-addressed deduplication: identical content across active baseline
	// and two checkpoints must be stored once in Blobs.
	sharedBody := strings.Repeat("package main // deduplicated content line\n", 10)
	f1 := filepath.Join(ws, "a.go")
	f2 := filepath.Join(ws, "b.go")
	if err := os.WriteFile(f1, []byte(sharedBody), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte(sharedBody), 0o644); err != nil {
		t.Fatal(err)
	}
	// Oversized file (> MaxFileBytes) and binary file with NUL bytes.
	hugePath := filepath.Join(ws, "huge.txt")
	if err := os.WriteFile(hugePath, bytes.Repeat([]byte("A"), 4096), 0o644); err != nil {
		t.Fatal(err)
	}
	binPath := filepath.Join(ws, "bin.dat")
	if err := os.WriteFile(binPath, []byte("abc\x00def"), 0o644); err != nil {
		t.Fatal(err)
	}

	eng.SetCheckpointStorePath(storePath)
	eng.SetCheckpointStoreLimits(CheckpointStoreLimits{
		MaxCheckpoints: 3,
		MaxFileBytes:   1024,
		MaxTotalBytes:  16 * 1024,
		MaxAge:         24 * time.Hour,
	})

	// Empty read-only turn (should be omitted on disk).
	cpEmpty := eng.BeginCheckpointTurn("s", "cp-empty", "read only")
	eng.EndCheckpointTurn(cpEmpty)

	// Turn 1 edits a.go + b.go (identical PreContent) + captures huge & binary files.
	cp1 := eng.BeginCheckpointTurn("s", "cp-1", "turn 1")
	_ = eng.CapturePreEditSnapshot(f1)
	eng.MarkAgentEdited(f1)
	_ = eng.CapturePreEditSnapshot(f2)
	eng.MarkAgentEdited(f2)
	_ = eng.CapturePreEditSnapshot(hugePath)
	eng.MarkAgentEdited(hugePath)
	_ = eng.CapturePreEditSnapshot(binPath)
	eng.MarkAgentEdited(binPath)
	eng.EndCheckpointTurn(cp1)

	if err := eng.FlushCheckpointState(); err != nil {
		t.Fatalf("FlushCheckpointState: %v", err)
	}
	st := decodePersistedCheckpointFile(t, storePath)
	if len(st.Blobs) != 1 {
		t.Fatalf("expected SHA-256 dedup to store 1 blob for sharedBody, got %d blobs", len(st.Blobs))
	}
	if len(st.Checkpoints) != 1 || st.Checkpoints[0].ID != cp1 {
		t.Fatalf("expected only non-empty cp-1 persisted, got %+v", st.Checkpoints)
	}
	if _, hasHuge := st.AIBaselines[hugePath]; hasHuge {
		t.Fatalf("oversized file should be skipped from persisted baselines")
	}
	if _, hasBin := st.AIBaselines[binPath]; hasBin {
		t.Fatalf("binary file with NUL bytes should be skipped from persisted baselines")
	}

	// 2. Count cap (MaxCheckpoints=3), TTL (MaxAge=24h), and TotalBytes eviction
	// while always prioritizing active baselines and newest checkpoints.
	now := time.Now()
	eng.mu.Lock()
	eng.checkpoints = []*TurnCheckpoint{
		{
			ID:        "cp-expired",
			SessionID: "s",
			CreatedAt: now.Add(-48 * time.Hour),
			Files: map[string]*FileSnapshot{
				f1: {AbsPath: f1, RelPath: "a.go", ExistedOnDisk: true, PreContent: strings.Repeat("E", 200), CapturedAt: now.Add(-48 * time.Hour)},
			},
		},
		{
			ID:        "cp-old",
			SessionID: "s",
			CreatedAt: now.Add(-3 * time.Hour),
			Files: map[string]*FileSnapshot{
				f1: {AbsPath: f1, RelPath: "a.go", ExistedOnDisk: true, PreContent: strings.Repeat("O", 450), CapturedAt: now.Add(-3 * time.Hour)},
			},
		},
		{
			ID:        "cp-mid",
			SessionID: "s",
			CreatedAt: now.Add(-2 * time.Hour),
			Files: map[string]*FileSnapshot{
				f1: {AbsPath: f1, RelPath: "a.go", ExistedOnDisk: true, PreContent: strings.Repeat("M", 450), CapturedAt: now.Add(-2 * time.Hour)},
			},
		},
		{
			ID:        "cp-new",
			SessionID: "s",
			CreatedAt: now.Add(-1 * time.Hour),
			Files: map[string]*FileSnapshot{
				f1: {AbsPath: f1, RelPath: "a.go", ExistedOnDisk: true, PreContent: strings.Repeat("N", 450), CapturedAt: now.Add(-1 * time.Hour)},
			},
		},
	}
	eng.mu.Unlock()

	// TotalBytes = len(sharedBody) (~420) + 500 = ~920: enough for active baseline + cp-new (450),
	// NOT enough for cp-mid or cp-old!
	eng.SetCheckpointStoreLimits(CheckpointStoreLimits{
		MaxCheckpoints: 3,
		MaxFileBytes:   1024,
		MaxTotalBytes:  len(sharedBody) + 500,
		MaxAge:         24 * time.Hour,
	})
	if err := eng.FlushCheckpointState(); err != nil {
		t.Fatal(err)
	}
	st = decodePersistedCheckpointFile(t, storePath)
	if len(st.AIBaselines) != 2 {
		t.Fatalf("active baselines must be prioritized over checkpoints, got %d", len(st.AIBaselines))
	}
	if len(st.Checkpoints) != 1 || st.Checkpoints[0].ID != "cp-new" {
		t.Fatalf("expected only newest checkpoint cp-new within byte/age budget, got %+v", st.Checkpoints)
	}

	// 3. Self-delete when state becomes empty (0 pending reviews & 0 checkpoints).
	eng.AcceptAllAgentEdits()
	eng.mu.Lock()
	eng.checkpoints = nil
	eng.mu.Unlock()
	if err := eng.FlushCheckpointState(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(storePath); !os.IsNotExist(err) {
		t.Fatalf("expected checkpoint store file to self-delete when empty, stat err = %v", err)
	}
}

func TestCheckpointStoreDebounceAndCloseFlush(t *testing.T) {
	ws := t.TempDir()
	storePath := filepath.Join(t.TempDir(), "debounce-ai-checkpoints.json.gz")
	f := filepath.Join(ws, "main.go")
	if err := os.WriteFile(f, []byte("package main\nvar x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	eng, err := New(ws, "gui")
	if err != nil {
		t.Fatal(err)
	}
	eng.SetCheckpointStorePath(storePath)
	eng.SetCheckpointStoreLimits(CheckpointStoreLimits{
		Debounce: 25 * time.Millisecond,
	})

	cp := eng.BeginCheckpointTurn("s", "cp-deb", "debounced")
	if _, err := eng.EditFile(context.Background(), EditRequest{Path: "main.go", OldText: "x = 1", NewText: "x = 2"}); err != nil {
		t.Fatal(err)
	}
	eng.EndCheckpointTurn(cp)

	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := os.Stat(storePath); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for debounced checkpoint save to write %s", storePath)
		}
		time.Sleep(15 * time.Millisecond)
	}

	// Mutate with a long debounce and immediately Close(): Close() must flush synchronously.
	eng.SetCheckpointStoreLimits(CheckpointStoreLimits{
		Debounce: 10 * time.Second,
	})
	eng.AcceptAllAgentEdits()
	if err := eng.Close(); err != nil {
		t.Fatalf("eng.Close: %v", err)
	}

	st := decodePersistedCheckpointFile(t, storePath)
	if len(st.AIEdited) != 0 {
		t.Fatalf("expected AcceptAllAgentEdits flushed synchronously on Close(), still have %v", st.AIEdited)
	}
	if len(st.Checkpoints) != 1 || st.Checkpoints[0].ID != cp {
		t.Fatalf("expected checkpoint %q retained on Close(), got %+v", cp, st.Checkpoints)
	}
}

func TestReconcileAgentEditsOnDiskClearsExternallyRevertedAndDeletedFiles(t *testing.T) {
	ws := t.TempDir()
	editedPath := filepath.Join(ws, "edited.go")
	keptPath := filepath.Join(ws, "kept.go")
	origEdited := "package main\nvar a = 1\n"
	origKept := "package main\nvar b = 1\n"
	if err := os.WriteFile(editedPath, []byte(origEdited), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keptPath, []byte(origKept), 0o644); err != nil {
		t.Fatal(err)
	}

	eng, err := New(ws, "gui")
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	cp := eng.BeginCheckpointTurn("s-watch", "cp-watch", "edits")
	if _, err := eng.EditFile(context.Background(), EditRequest{Path: "edited.go", OldText: "a = 1", NewText: "a = 2"}); err != nil {
		t.Fatal(err)
	}
	_ = eng.SaveFile(context.Background(), "edited.go")
	if _, err := eng.EditFile(context.Background(), EditRequest{Path: "kept.go", OldText: "b = 1", NewText: "b = 2"}); err != nil {
		t.Fatal(err)
	}
	_ = eng.SaveFile(context.Background(), "kept.go")
	createdPath := filepath.Join(ws, "created.go")
	if _, err := eng.CreateWorkspaceFile(context.Background(), "created.go", "package main\n"); err != nil {
		t.Fatal(err)
	}
	eng.EndCheckpointTurn(cp)
	eng.CloseDocument(editedPath)

	// Simulate external git checkout reverting edited.go and external rm deleting created.go.
	if err := os.WriteFile(editedPath, []byte(origEdited), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(createdPath); err != nil {
		t.Fatal(err)
	}

	if !eng.ReconcileAgentEditsOnDisk(editedPath, createdPath, keptPath) {
		t.Fatalf("expected ReconcileAgentEditsOnDisk to report stale entries cleared")
	}
	if eng.IsAgentEdited(editedPath) {
		t.Fatalf("externally reverted edited.go should be cleared immediately")
	}
	if eng.IsAgentEdited(createdPath) {
		t.Fatalf("externally deleted AI-created created.go should be cleared immediately")
	}
	if !eng.IsAgentEdited(keptPath) {
		t.Fatalf("still-modified kept.go must remain pending review")
	}
}
