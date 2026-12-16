package engine

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"gode/internal/lsp"
)

func reviewTestEngine(t *testing.T, root string) *Engine {
	t.Helper()
	e, err := New(root, "test")
	if err != nil {
		t.Fatal(err)
	}
	e.SetAutoStartLSP(false)
	t.Cleanup(func() { e.Close() })
	return e
}

func reviewEdit(t *testing.T, e *Engine, ctx context.Context, path, content string) {
	t.Helper()
	if _, err := e.EditFile(ctx, EditRequest{Path: path, FullFile: true, NewText: content, Save: true}); err != nil {
		t.Fatal(err)
	}
}

func reviewPaths(e *Engine, id string) []string {
	var paths []string
	for _, r := range e.AgentEditedReviewsForSession(id) {
		paths = append(paths, r.RelPath)
	}
	return paths
}

func TestReviewSessionOwnershipAndSharedFiles(t *testing.T) {
	root := t.TempDir()
	e := reviewTestEngine(t, root)
	for _, f := range []string{"a", "b", "common", "external"} {
		if err := os.WriteFile(filepath.Join(root, f), []byte("old"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	a := e.BeginCheckpointTurn("A", "", "first")
	b := e.BeginCheckpointTurn("B", "", "second")
	ca, cb := WithCheckpointTurn(t.Context(), a), WithCheckpointTurn(t.Context(), b)
	reviewEdit(t, e, ca, "a", "from A")
	reviewEdit(t, e, cb, "b", "from B")
	reviewEdit(t, e, ca, "common", "first")
	e.EndCheckpointTurn(a)
	ra := e.AgentEditedReviewsForSession("A")
	if !slices.Equal(reviewPaths(e, "A"), []string{"a", "common"}) || !slices.Equal(reviewPaths(e, "B"), []string{"b"}) {
		t.Fatalf("wrong owners: %+v", e.AgentEditedReviews())
	}
	reviewEdit(t, e, cb, "common", "first and second")
	e.EndCheckpointTurn(b)
	reviewEdit(t, e, t.Context(), "external", "not a conversation")
	if e.AgentEditedReviewsForSession("") != nil || len(e.AgentEditedReviews()) != 4 {
		t.Fatal("unattributed reviews belong only in the workspace")
	}
	if err := e.ResolveSessionReview("A", ra[1], true); err == nil {
		t.Fatal("a stale review reverted the other conversation")
	}
	shared := e.AgentEditedReviewsForSession("B")[1]
	if !shared.Shared() || !slices.Equal(shared.SessionIDs, []string{"A", "B"}) {
		t.Fatalf("missing shared review: %+v", shared)
	}
	for _, id := range []string{"", "A", "B", "C"} {
		if e.ResolveSessionReview(id, shared, false) == nil || e.ResolveSessionReview(id, shared, true) == nil {
			t.Fatalf("per-conversation action allowed on shared review (%s)", id)
		}
	}
	if e.ResolveSessionReview("B", ra[0], true) == nil {
		t.Fatal("foreign review reverted")
	}
	if err := e.ResolveSessionReview("A", ra[0], false); err != nil {
		t.Fatal(err)
	}
	if got := reviewPaths(e, "A"); !slices.Equal(got, []string{"common"}) {
		t.Fatal(got)
	}
	if got := reviewPaths(e, "B"); !slices.Equal(got, []string{"b", "common"}) {
		t.Fatal(got)
	}
	if e.AcceptAgentHunk(shared.AbsPath, 0) == nil || e.RejectAgentHunk(shared.AbsPath, 0) == nil {
		t.Fatal("inline controls resolved shared changes")
	}
	if data, _ := os.ReadFile(filepath.Join(root, "common")); string(data) != "first and second" {
		t.Fatal("file overwritten")
	}
	if _, err := e.RestoreToCheckpoint(b); err != nil {
		t.Fatal(err)
	}
	if len(reviewPaths(e, "B")) != 0 || len(reviewPaths(e, "A")) != 1 || e.AgentEditedReviewsForSession("A")[0].Shared() {
		t.Fatalf("did not restore prior ownership: %v", e.AgentEditedReviews())
	}
}

func TestReviewSessionPendingOwnersOutliveTurnHistory(t *testing.T) {
	root := t.TempDir()
	store := filepath.Join(t.TempDir(), "reviews.gz")
	e := reviewTestEngine(t, root)
	e.SetCheckpointStorePath(store)
	for _, id := range []string{"A", "B"} {
		turn := e.BeginCheckpointTurn(id, "", id)
		if _, err := e.CreateWorkspaceFile(WithCheckpointTurn(t.Context(), turn), id+".txt", id); err != nil {
			t.Fatal(err)
		}
		e.EndCheckpointTurn(turn)
	}
	for i := 0; i < maxStoredCheckpoints+1; i++ {
		e.EndCheckpointTurn(e.BeginCheckpointTurn("other", "", "unrelated"))
	}
	if len(e.ListCheckpoints("A")) != 0 {
		t.Fatal("test must evict early checkpoint")
	}
	if err := e.FlushCheckpointState(); err != nil {
		t.Fatal(err)
	}
	other := reviewTestEngine(t, root)
	other.SetCheckpointStorePath(store)
	if err := other.LoadCheckpointState(); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"A", "B"} {
		if got := reviewPaths(other, id); !slices.Equal(got, []string{id + ".txt"}) {
			t.Fatalf("missing owner %s: %v", id, got)
		}
	}
	if err := other.ResolveSessionReview("B", other.AgentEditedReviewsForSession("B")[0], true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "B.txt")); !os.IsNotExist(err) {
		t.Fatal("new file not removed")
	}
	if _, err := os.Stat(filepath.Join(root, "A.txt")); err != nil {
		t.Fatal(err)
	}
}

func TestReviewSessionNativeAndExternalSources(t *testing.T) {
	e := reviewTestEngine(t, t.TempDir())
	a := e.BeginCheckpointTurn("A", "", "earlier")
	e.BindReviewSource(a, "worker-a")
	b := e.BeginCheckpointTurn("B", "", "later")
	e.BindReviewSource(b, "worker-b")
	for _, src := range []string{"worker-a", "worker-b", ""} {
		if _, err := e.CreateWorkspaceFile(WithReviewSource(t.Context(), src), "file-"+src, "ok"); err != nil {
			t.Fatal(err)
		}
	}
	e.EndCheckpointTurn(a)
	if _, err := e.CreateWorkspaceFile(WithReviewSource(t.Context(), "worker-a"), "late", "ok"); err != nil {
		t.Fatal(err)
	}
	e.EndCheckpointTurn(b)
	if !slices.Equal(reviewPaths(e, "A"), []string{"file-worker-a"}) || !slices.Equal(reviewPaths(e, "B"), []string{"file-worker-b"}) || len(e.AgentEditedReviews()) != 4 {
		t.Fatalf("unrelated turn captured edits: %+v", e.AgentEditedReviews())
	}
	if len(e.ListCheckpoints("A")[0].Files) != 1 || len(e.ListCheckpoints("B")[0].Files) != 1 {
		t.Fatal("tool checkpoint attribution crossed sessions")
	}
}

func TestReviewSessionRestartSharedAndLegacy(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		name := "current"
		if legacy {
			name = "legacy"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "shared.txt")
			if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
				t.Fatal(err)
			}
			store := filepath.Join(t.TempDir(), "review.gz")
			e := reviewTestEngine(t, root)
			e.SetCheckpointStorePath(store)
			a := e.BeginCheckpointTurn("A", "", "first")
			reviewEdit(t, e, WithCheckpointTurn(t.Context(), a), path, "A")
			e.EndCheckpointTurn(a)
			b := e.BeginCheckpointTurn("B", "", "second")
			reviewEdit(t, e, WithCheckpointTurn(t.Context(), b), path, "B")
			e.EndCheckpointTurn(b)
			if _, err := e.CreateWorkspaceFile(t.Context(), "unknown.txt", "other"); err != nil {
				t.Fatal(err)
			}
			if err := e.FlushCheckpointState(); err != nil {
				t.Fatal(err)
			}
			e.Close()
			if legacy {
				st := decodePersistedCheckpointFile(t, store)
				for _, f := range st.AIBaselines {
					f.ReviewSessions = nil
				}
				for _, cp := range st.Checkpoints {
					for _, f := range cp.Files {
						f.ReviewSessions = nil
					}
				}
				file, err := os.Create(store)
				if err != nil {
					t.Fatal(err)
				}
				z := gzip.NewWriter(file)
				if err := json.NewEncoder(z).Encode(st); err != nil {
					t.Fatal(err)
				}
				if err := z.Close(); err != nil {
					t.Fatal(err)
				}
				if err := file.Close(); err != nil {
					t.Fatal(err)
				}
			}
			next := reviewTestEngine(t, root)
			next.SetCheckpointStorePath(store)
			if err := next.LoadCheckpointState(); err != nil {
				t.Fatal(err)
			}
			if next.PendingReviewCount() != 2 || !next.IsSharedReview(path) || !slices.Equal(reviewPaths(next, "A"), []string{"shared.txt"}) || !slices.Equal(reviewPaths(next, "B"), []string{"shared.txt"}) {
				t.Fatalf("lost ownership: %+v", next.AgentEditedReviews())
			}
			if _, err := next.RestoreToCheckpoint(b); err != nil {
				t.Fatal(err)
			}
			if len(reviewPaths(next, "B")) != 0 || len(reviewPaths(next, "A")) != 1 || next.IsSharedReview(path) {
				t.Fatal("did not restore owner A")
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != "A" {
				t.Fatalf("rollback %q %v", got, err)
			}
			f := next.AgentEditedReviewsForSession("A")[0]
			if err := next.ResolveSessionReview("A", f, true); err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != "old" {
				t.Fatalf("original %q %v", got, err)
			}
			if !next.IsAgentEdited(filepath.Join(root, "unknown.txt")) || next.PendingReviewCount() != 1 {
				t.Fatal("unassigned edit resolved from chat")
			}
		})
	}
}

func TestReviewSessionRenameClearAndReuse(t *testing.T) {
	e := reviewTestEngine(t, t.TempDir())
	a := e.BeginCheckpointTurn("A", "", "create")
	if _, err := e.CreateWorkspaceFile(t.Context(), "a.txt", "original"); err != nil {
		t.Fatal(err)
	}
	e.EndCheckpointTurn(a)
	old := e.AgentEditedReviewsForSession("A")[0]
	path, err := e.RenamePath("a.txt", "moved.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(reviewPaths(e, "A"), []string{"moved.txt"}) || e.ResolveWorkspaceReview(old, true) == nil {
		t.Fatal("rename lost owner or allowed obsolete action")
	}
	e.ClearAgentEdited(path)
	b := e.BeginCheckpointTurn("B", "", "later")
	reviewEdit(t, e, t.Context(), path, "new")
	e.EndCheckpointTurn(b)
	if e.IsSharedReview(path) || len(reviewPaths(e, "A")) != 0 || len(reviewPaths(e, "B")) != 1 {
		t.Fatal("accept failed to start a new review")
	}
	if err := e.DeletePath("moved.txt"); err != nil {
		t.Fatal(err)
	}
	if e.PendingReviewCount() != 0 {
		t.Fatal("deleted file retained review")
	}
}

func TestReviewSessionToolEditsShareExistingReview(t *testing.T) {
	root := t.TempDir()
	e := reviewTestEngine(t, root)
	e.SetFormatterConfig(FormatterConfig{Formatters: map[string]string{"web": "none"}})
	for name, data := range map[string]string{".editorconfig": "root = true\n[*.js]\ntrim_trailing_whitespace = true\n", "a.js": "const x = 1;\n", "b.txt": "old\n", "c.txt": "untouched\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	a := e.BeginCheckpointTurn("A", "", "first")
	for name, data := range map[string]string{"a.js": "const x = 2;  \n", "b.txt": "first\n"} {
		reviewEdit(t, e, WithCheckpointTurn(t.Context(), a), name, data)
	}
	e.EndCheckpointTurn(a)
	b := e.BeginCheckpointTurn("B", "", "second")
	ctx := WithCheckpointTurn(t.Context(), b)
	if _, err := e.FormatFile(ctx, "a.js"); err != nil {
		t.Fatal(err)
	}
	edit := &lsp.WorkspaceEdit{Changes: map[string][]lsp.TextEdit{}}
	for _, name := range []string{"b.txt", "c.txt"} {
		edit.Changes[lsp.PathToURI(filepath.Join(root, name))] = []lsp.TextEdit{{NewText: "second\n"}}
	}
	if _, err := e.ApplyWorkspaceEdit(ctx, edit); err != nil {
		t.Fatal(err)
	}
	e.EndCheckpointTurn(b)
	if got := reviewPaths(e, "B"); !slices.Equal(got, []string{"a.js", "b.txt", "c.txt"}) {
		t.Fatalf("format and LSP ownership: %v", got)
	}
	for _, r := range e.AgentEditedReviewsForSession("A") {
		if !r.Shared() || e.ResolveSessionReview("A", r, true) == nil {
			t.Errorf("able to undo B's tools on %s", r.RelPath)
		}
	}
}
