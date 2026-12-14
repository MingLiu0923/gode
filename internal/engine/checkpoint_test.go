package engine

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui/editor"
)

func TestPreTurnCheckpointPreservesUserUnsavedEdits(t *testing.T) {
	ws := t.TempDir()
	appPath := filepath.Join(ws, "app.go")
	diskContent := "package main\n\nfunc main() {\n\tprintln(\"disk\")\n}\n"
	if err := os.WriteFile(appPath, []byte(diskContent), 0o644); err != nil {
		t.Fatal(err)
	}

	eng, err := New(ws, "gui")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Close()

	// User opens app.go and types an unsaved comment without pressing Save.
	doc, err := eng.GetOrOpenDocument(appPath)
	if err != nil {
		t.Fatalf("GetOrOpenDocument: %v", err)
	}
	userUnsaved := "package main\n\n// USER_UNSAVED_WIP\nfunc main() {\n\tprintln(\"disk\")\n}\n"
	doc.Buffer.Edit(editor.Edit{Start: 0, End: doc.Buffer.Len(), Text: userUnsaved})
	if !doc.Buffer.Modified() {
		t.Fatalf("expected user buffer to be modified")
	}

	// AI starts a turn and edits app.go twice.
	cpID := eng.BeginCheckpointTurn("sess-1", "turn-1", "update println")
	if _, err := eng.EditFile(context.Background(), EditRequest{
		Path:    "app.go",
		OldText: `println("disk")`,
		NewText: `println("ai-v1")`,
	}); err != nil {
		t.Fatalf("EditFile 1: %v", err)
	}
	if _, err := eng.EditFile(context.Background(), EditRequest{
		Path:    "app.go",
		OldText: `println("ai-v1")`,
		NewText: `println("ai-v2")`,
	}); err != nil {
		t.Fatalf("EditFile 2: %v", err)
	}
	eng.EndCheckpointTurn(cpID)

	// AgentEditedLineRanges must highlight ONLY the AI-changed line (line 4, 0-based),
	// NOT the user's pre-existing unsaved comment on line 2!
	ranges := eng.AgentEditedLineRanges(appPath)
	if len(ranges) != 1 || ranges[0][0] != 4 || ranges[0][1] != 4 {
		t.Fatalf("AgentEditedLineRanges = %v, want [[4 4]] (excluding user WIP)", ranges)
	}

	// RevertAgentEdit MUST restore userUnsaved (NOT diskContent!).
	if err := eng.RevertAgentEdit(appPath); err != nil {
		t.Fatalf("RevertAgentEdit: %v", err)
	}
	if got := doc.Buffer.String(); got != userUnsaved {
		t.Fatalf("RevertAgentEdit clobbered user unsaved edits!\ngot:\n%s\nwant:\n%s", got, userUnsaved)
	}
	if !doc.Buffer.Modified() {
		t.Fatalf("expected buffer to remain modified (preserving user's unsaved state)")
	}
	if eng.IsAgentEdited(appPath) {
		t.Fatalf("expected AI edited flag cleared after RevertAgentEdit")
	}
}

func TestPerHunkAcceptAndReject(t *testing.T) {
	ws := t.TempDir()
	filePath := filepath.Join(ws, "multi.go")
	initial := strings.Join([]string{
		"package main",
		"const A = 1",
		"const B = 2",
		"const C = 3",
		"const D = 4",
		"const E = 5",
		"const F = 6",
		"const G = 7",
	}, "\n")
	if err := os.WriteFile(filePath, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}

	eng, err := New(ws, "gui")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Close()

	// AI modifies two scattered lines (const A and const G).
	cpID := eng.BeginCheckpointTurn("sess-hunk", "turn-hunk", "two hunks")
	if _, err := eng.EditFile(context.Background(), EditRequest{
		Path:    "multi.go",
		OldText: "const A = 1",
		NewText: "const A = 100\nconst A2 = 101",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.EditFile(context.Background(), EditRequest{
		Path:    "multi.go",
		OldText: "const G = 7",
		NewText: "const G = 700",
	}); err != nil {
		t.Fatal(err)
	}
	eng.EndCheckpointTurn(cpID)

	hunks := eng.AgentFileHunks(filePath)
	if len(hunks) != 2 {
		t.Fatalf("expected 2 independent hunks, got %d: %+v", len(hunks), hunks)
	}
	reviews := eng.AgentEditedReviews()
	if len(reviews) != 1 || reviews[0].Added != 3 || reviews[0].Deleted != 2 {
		t.Fatalf("unexpected AgentEditedReviews: %+v", reviews)
	}
	ranges := eng.AgentEditedLineRanges(filePath)
	if !slices.Equal(ranges, [][2]int{{1, 2}, {8, 8}}) {
		t.Fatalf("unexpected ranges: %v", ranges)
	}
	// Callers must not be able to alter the next frame or what gets accepted.
	hunks[0].NewLines[0] = "corrupt"
	reviews[0].Hunks[1].OldLines[0] = "corrupt"
	hunks[0].NewCount = 0
	ranges[0][0] = 99
	if got := eng.AgentEditedLineRanges(filePath); got[0][0] != 1 {
		t.Fatalf("ranges aliased a previous result: %v", got)
	}

	// Accept hunk 0 (const A = 100 / A2 = 101) -> hunk 1 (const G = 700) remains pending.
	if err := eng.AcceptAgentHunk(filePath, 0); err != nil {
		t.Fatalf("AcceptAgentHunk(0): %v", err)
	}
	rem := eng.AgentFileHunks(filePath)
	if got := eng.AgentEditedLineRanges(filePath); !slices.Equal(got, [][2]int{{8, 8}}) {
		t.Fatalf("ranges after advancing only the baseline: %v", got)
	}
	if len(rem) != 1 || len(rem[0].NewLines) != 1 || rem[0].NewLines[0] != "const G = 700" {
		t.Fatalf("expected only G hunk remaining after accepting A, got %+v", rem)
	}

	// Reject the remaining hunk (index 0 now) -> reverts const G back to 7, keeps A=100/A2=101!
	if err := eng.RejectAgentHunk(filePath, 0); err != nil {
		t.Fatalf("RejectAgentHunk(0): %v", err)
	}
	doc, _ := eng.GetOrOpenDocument(filePath)
	got := doc.Buffer.String()
	if !strings.Contains(got, "const A = 100\nconst A2 = 101") {
		t.Fatalf("accepted hunk A should remain intact, got:\n%s", got)
	}
	if !strings.Contains(got, "const G = 7") || strings.Contains(got, "const G = 700") {
		t.Fatalf("rejected hunk G should be reverted to 7, got:\n%s", got)
	}
	if eng.IsAgentEdited(filePath) {
		t.Fatalf("expected AI review flag cleared once all hunks resolved")
	}
}

func pendingAgentDiff(t testing.TB) (*Engine, *Document) {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, "review.txt")
	middle := strings.Repeat("unchanged\n", 450)
	text := "first\n" + middle + "last"
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	e, err := New(root, "gui")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	doc, err := e.GetOrOpenDocumentDeferredLSP(path)
	if err != nil {
		t.Fatal(err)
	}
	e.CapturePreEditSnapshot(path)
	doc.Buffer.Reset("FIRST\n" + middle + "LAST")
	e.MarkAgentEdited(path)
	return e, doc
}

func TestAgentDiffRedraw(t *testing.T) {
	e, doc := pendingAgentDiff(t)
	path := doc.AbsPath
	allocs := testing.AllocsPerRun(5, func() {
		if len(e.AgentFileHunks(path)) != 2 || len(e.AgentEditedLineRanges(path)) != 2 {
			t.Fatal("expected two scattered edits")
		}
	})
	// Allow defensive copies of the two results but no rebuilding the LCS.
	if allocs > 20 {
		t.Fatalf("unchanged review uses %.0f allocations per redraw", allocs)
	}
	doc.Buffer.Edit(editor.Edit{Start: 0, End: 5, Text: "first"})
	if got := e.AgentEditedLineRanges(path); !slices.Equal(got, [][2]int{{451, 451}}) {
		t.Fatalf("stale ranges after edit: %v", got)
	}
	e.AcceptAllAgentEdits()
	if e.AgentFileHunks(path) != nil || e.AgentEditedLineRanges(path) != nil {
		t.Fatal("accepted review still visible")
	}
	e.MarkAgentEdited(path)
	if got := e.AgentFileHunks(path); len(got) != 1 {
		t.Fatalf("expected one hunk against disk, got %v", got)
	}
	doc.Original.Reset(doc.Buffer.String())
	if got := e.AgentFileHunks(path); len(got) != 0 {
		t.Fatalf("stale hunks after changing disk baseline: %v", got)
	}
}

func TestAgentDiffClosedFileAndReopen(t *testing.T) {
	e, doc := pendingAgentDiff(t)
	path := doc.AbsPath
	if got := e.AgentFileHunks(path); len(got) != 2 {
		t.Fatal("missing live edits")
	}
	e.CloseDocument(path)
	for _, text := range []string{"on disk", "changed again"} {
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		h := e.AgentFileHunks(path)
		if len(h) != 1 || !slices.Equal(h[0].NewLines, []string{text}) || e.AgentEditedLineRanges(path) != nil {
			t.Fatalf("expected fresh disk-only review for %q", text)
		}
	}
	if _, err := e.GetOrOpenDocumentDeferredLSP(path); err != nil {
		t.Fatal(err)
	}
	if got := e.AgentEditedLineRanges(path); !slices.Equal(got, [][2]int{{0, 0}}) {
		t.Fatalf("stale review on reopen: %v", got)
	}
}

func TestAgentDiffEmptyLines(t *testing.T) {
	e, doc := pendingAgentDiff(t)
	e.ClearAgentEdited(doc.AbsPath)
	for _, tc := range []struct {
		old, new string
		want     [][2]int
	}{
		{"", "new\n", [][2]int{{0, 0}}},
		{"old\n", "", nil},
		{"old", "", [][2]int{{0, 0}}},
		{"a\nb\nc", "a\nc", nil},
		{"a\nb\nc", "x\nb\nz", [][2]int{{0, 0}, {2, 2}}},
	} {
		doc.Original.Reset(tc.old)
		doc.Buffer.Reset(tc.new)
		e.MarkAgentEdited(doc.AbsPath)
		if got := e.AgentEditedLineRanges(doc.AbsPath); !slices.Equal(got, tc.want) {
			t.Errorf("%q to %q: got %v, want %v", tc.old, tc.new, got, tc.want)
		}
	}
}

func BenchmarkAgentDiffRedraw(b *testing.B) {
	e, doc := pendingAgentDiff(b)
	b.ReportAllocs()
	for b.Loop() {
		e.AgentFileHunks(doc.AbsPath)
		e.AgentEditedLineRanges(doc.AbsPath)
		e.AgentEditedReviews()
	}
}

func TestRestoreToCheckpointMultiTurnCreateDeleteAndMultiRoot(t *testing.T) {
	base := t.TempDir()
	alphaDir := filepath.Join(base, "alpha")
	betaDir := filepath.Join(base, "beta")
	_ = os.MkdirAll(alphaDir, 0o755)
	_ = os.MkdirAll(betaDir, 0o755)

	aPath := filepath.Join(alphaDir, "a.go")
	victimPath := filepath.Join(alphaDir, "victim.go")
	bPath := filepath.Join(betaDir, "b.go")
	_ = os.WriteFile(aPath, []byte("package alpha\n// disk\n"), 0o644)
	_ = os.WriteFile(victimPath, []byte("package alpha\n// victim\n"), 0o644)
	_ = os.WriteFile(bPath, []byte("package beta\n// beta-orig\n"), 0o644)

	eng, err := New(alphaDir, "gui")
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	if _, _, err := eng.AddWorkspaceRoot(betaDir); err != nil {
		t.Fatal(err)
	}

	// User has unsaved WIP in alpha/a.go before Turn 1.
	docA, _ := eng.GetOrOpenDocument(aPath)
	userA := "package alpha\n// user-wip\n"
	docA.Buffer.Edit(editor.Edit{Start: 0, End: docA.Buffer.Len(), Text: userA})

	// Turn 1: edits alpha/a.go AND creates beta/created.go.
	cp1 := eng.BeginCheckpointTurn("sess-mt", "turn-1", "turn one")
	if _, err := eng.EditFile(context.Background(), EditRequest{
		Path:    "alpha/a.go",
		OldText: "// user-wip",
		NewText: "// turn-1-ai",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.CreateWorkspaceFile(context.Background(), "beta/created.go", "package beta\n"); err != nil {
		t.Fatal(err)
	}
	eng.EndCheckpointTurn(cp1)

	// Turn 2: edits alpha/a.go again, edits beta/b.go (saved to disk!), and deletes alpha/victim.go.
	cp2 := eng.BeginCheckpointTurn("sess-mt", "turn-2", "turn two")
	if _, err := eng.EditFile(context.Background(), EditRequest{
		Path:    "alpha/a.go",
		OldText: "// turn-1-ai",
		NewText: "// turn-2-ai",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.EditFile(context.Background(), EditRequest{
		Path:    "beta/b.go",
		OldText: "// beta-orig",
		NewText: "// beta-turn-2",
		Save:    true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := eng.DeleteWorkspacePath(context.Background(), "alpha/victim.go"); err != nil {
		t.Fatal(err)
	}
	eng.EndCheckpointTurn(cp2)

	// Rewind to before Turn 2: victim.go recreated, beta/b.go restored on disk & buffer,
	// alpha/a.go back to turn-1-ai, and beta/created.go STILL exists!
	restored2, err := eng.RestoreToCheckpoint(cp2)
	if err != nil {
		t.Fatalf("RestoreToCheckpoint(cp2): %v", err)
	}
	if len(restored2) != 3 {
		t.Fatalf("expected 3 files restored for cp2, got %v", restored2)
	}
	if data, err := os.ReadFile(victimPath); err != nil || !strings.Contains(string(data), "// victim") {
		t.Fatalf("expected victim.go recreated, err=%v data=%q", err, string(data))
	}
	if data, err := os.ReadFile(bPath); err != nil || !strings.Contains(string(data), "// beta-orig") {
		t.Fatalf("expected beta/b.go restored on disk, err=%v data=%q", err, string(data))
	}
	if !strings.Contains(docA.Buffer.String(), "// turn-1-ai") {
		t.Fatalf("expected alpha/a.go back to turn-1-ai, got %q", docA.Buffer.String())
	}
	createdPath := filepath.Join(betaDir, "created.go")
	if _, err := os.Stat(createdPath); err != nil {
		t.Fatalf("expected beta/created.go still present after rewinding cp2: %v", err)
	}

	// Now rewind to before Turn 1: beta/created.go removed from disk, alpha/a.go back to user's unsaved WIP!
	if _, err := eng.RestoreToCheckpoint(cp1); err != nil {
		t.Fatalf("RestoreToCheckpoint(cp1): %v", err)
	}
	if _, err := os.Stat(createdPath); !os.IsNotExist(err) {
		t.Fatalf("expected AI-created beta/created.go deleted on cp1 restore, err=%v", err)
	}
	if got := docA.Buffer.String(); got != userA {
		t.Fatalf("expected alpha/a.go back to user unsaved WIP %q, got %q", userA, got)
	}
}
