package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitEngineEndToEndWithRealMergeConflict(t *testing.T) {
	dir := t.TempDir()
	repo := NewRepo(dir)
	ctx := context.Background()

	mustRun := func(args ...string) {
		t.Helper()
		if _, err := repo.run(ctx, args...); err != nil {
			t.Fatalf("git %v failed: %v", args, err)
		}
	}
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(dir, rel)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	mustRun("init", "-b", "main")
	mustRun("config", "user.name", "gode-tester")
	mustRun("config", "user.email", "tester@gode.dev")

	// Base commit
	write("stream.go", "package main\n\nfunc Start() string {\n\treturn callBase()\n}\n")
	mustRun("add", "stream.go")
	mustRun("commit", "-m", "init: base stream.go")

	// Create feat/stream branch (tests '/' prefix tree grouping too)
	if err := repo.CreateBranch(ctx, "feat/stream", "main", true); err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}
	write("stream.go", "package main\n\n// trace added on feat\nfunc Start() string {\n\treturn callWithTimeout(15)\n}\n")
	if err := repo.Stage(ctx, "stream.go"); err != nil {
		t.Fatalf("Stage: %v", err)
	}
	if err := repo.Commit(ctx, "feat(stream): timeout 15s", false); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	// Switch to main and make conflicting change on line 4
	if err := repo.Checkout(ctx, "main"); err != nil {
		t.Fatalf("Checkout main: %v", err)
	}
	write("stream.go", "package main\n\nfunc Start() string {\n\treturn callWithRetry(3)\n}\n")
	if err := repo.StageAll(ctx); err != nil {
		t.Fatalf("StageAll: %v", err)
	}
	if err := repo.Commit(ctx, "main: retry 3", false); err != nil {
		t.Fatalf("Commit main: %v", err)
	}

	// Check Branches + PrefixTree + Log + Blame
	local, _, _, _ := repo.Branches(ctx)
	names := make([]string, len(local))
	for i, b := range local {
		names[i] = b.Name
	}
	pt := BuildPrefixTree(names)
	if len(pt.Dirs) != 1 || pt.Dirs[0].Name != "feat" || len(pt.Dirs[0].Leaves) != 1 {
		t.Fatalf("unexpected prefix tree for %v: %+v", names, pt)
	}

	commits := repo.Log(ctx, 10, "ALL", "")
	if len(commits) < 3 {
		t.Fatalf("expected >= 3 commits, got %d", len(commits))
	}
	cFiles := repo.CommitFiles(ctx, commits[0].SHA)
	if len(cFiles) != 1 || cFiles[0].RelPath != "stream.go" {
		t.Fatalf("unexpected CommitFiles: %+v", cFiles)
	}

	blames, err := repo.BlameFile(ctx, "stream.go")
	if err != nil || len(blames) == 0 || blames[0].Author != "gode-tester" {
		t.Fatalf("BlameFile failed: err=%v blames=%+v", err, blames)
	}

	// Trigger a real merge conflict: merge feat/stream into main!
	if err := repo.Merge(ctx, "feat/stream"); err == nil {
		t.Fatalf("expected merge conflict error, got nil")
	}
	st := repo.Status(ctx)
	if len(st.Conflicts) != 1 || st.Conflicts[0].RelPath != "stream.go" {
		t.Fatalf("expected 1 conflict on stream.go, got %+v", st.Conflicts)
	}

	// Load 3-way merge file (should separate non-conflict simple change + real conflict!)
	mf, err := repo.LoadMergeFile(ctx, "stream.go")
	if err != nil {
		t.Fatalf("LoadMergeFile: %v", err)
	}
	if len(mf.Hunks) == 0 {
		t.Fatalf("expected non-empty 3-way merge hunks")
	}
	hasConflict := false
	for i := range mf.Hunks {
		if mf.Hunks[i].IsConflict() {
			hasConflict = true
			// Simulate accepting both Left then Right in sequence!
			mf.Hunks[i].ResultLines = append([]string(nil), mf.Hunks[i].Left...)
			mf.Hunks[i].ResultLines = append(mf.Hunks[i].ResultLines, mf.Hunks[i].Right...)
			mf.Hunks[i].LeftState = SideAccepted
			mf.Hunks[i].RightState = SideAccepted
		} else if mf.Hunks[i].IsSimplePending() {
			if mf.Hunks[i].LeftState == SidePending {
				mf.Hunks[i].ResultLines = append([]string(nil), mf.Hunks[i].Left...)
				mf.Hunks[i].LeftState = SideAccepted
			} else {
				mf.Hunks[i].ResultLines = append([]string(nil), mf.Hunks[i].Right...)
				mf.Hunks[i].RightState = SideAccepted
			}
		}
	}
	if !hasConflict {
		t.Fatalf("expected at least one red conflict hunk in %+v", mf.Hunks)
	}

	merged := mf.RenderResult()
	if !strings.Contains(merged, "callWithTimeout(15)") || !strings.Contains(merged, "callWithRetry(3)") {
		t.Fatalf("unexpected merged output:\n%s", merged)
	}
	if err := repo.SaveResolved(ctx, "stream.go", merged); err != nil {
		t.Fatalf("SaveResolved: %v", err)
	}

	stAfter := repo.Status(ctx)
	if len(stAfter.Conflicts) != 0 {
		t.Fatalf("expected 0 conflicts after SaveResolved, got %+v", stAfter.Conflicts)
	}
}
