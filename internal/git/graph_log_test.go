package git

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func assertGraphInvariants(t *testing.T, commits []Commit, rows []GraphRow) {
	t.Helper()
	if len(rows) != len(commits) {
		t.Fatalf("rows len %d != commits len %d", len(rows), len(commits))
	}
	if len(rows) == 0 {
		return
	}
	maxLanes := rows[0].MaxLanes
	if maxLanes < 1 {
		t.Fatalf("MaxLanes must be >= 1, got %d", maxLanes)
	}
	for i, r := range rows {
		if r.MaxLanes != maxLanes {
			t.Fatalf("row %d MaxLanes=%d differs from row 0 MaxLanes=%d", i, r.MaxLanes, maxLanes)
		}
		if r.Column < 0 || r.Column >= r.MaxLanes {
			t.Fatalf("row %d Column=%d out of [0,%d)", i, r.Column, r.MaxLanes)
		}
		if r.Color < 0 || r.Color >= graphPaletteSize {
			t.Fatalf("row %d Color=%d out of [0,%d)", i, r.Color, graphPaletteSize)
		}
		for _, l := range r.ActiveLanes {
			if l.Col < 0 || l.Col >= r.MaxLanes {
				t.Fatalf("row %d ActiveLane col=%d out of bounds", i, l.Col)
			}
			if l.Col == r.Column {
				t.Fatalf("row %d ActiveLane collides with commit Column=%d", i, r.Column)
			}
		}
		for _, e := range r.IncomingEdges {
			if e.ToCol != r.Column {
				t.Fatalf("row %d IncomingEdge ToCol=%d != Column=%d", i, e.ToCol, r.Column)
			}
			if e.FromCol < 0 || e.FromCol >= r.MaxLanes {
				t.Fatalf("row %d IncomingEdge FromCol=%d out of bounds", i, e.FromCol)
			}
		}
		for _, e := range r.OutgoingEdges {
			if e.FromCol != r.Column {
				t.Fatalf("row %d OutgoingEdge FromCol=%d != Column=%d", i, e.FromCol, r.Column)
			}
			if e.ToCol < 0 || e.ToCol >= r.MaxLanes {
				t.Fatalf("row %d OutgoingEdge ToCol=%d out of bounds", i, e.ToCol)
			}
		}
		// Root commit must have 0 outgoing edges.
		if len(commits[i].Parents) == 0 && len(r.OutgoingEdges) != 0 {
			t.Fatalf("row %d root commit has %d outgoing edges", i, len(r.OutgoingEdges))
		}
	}

	// Continuity invariant: bottom active column endpoints of row r MUST equal
	// top active column endpoints of row r+1 (zero orphaned or disconnected lanes).
	for i := 0; i < len(rows)-1; i++ {
		bottom := make(map[int]bool)
		for _, l := range rows[i].ActiveLanes {
			bottom[l.Col] = true
		}
		for _, e := range rows[i].OutgoingEdges {
			bottom[e.ToCol] = true
		}

		top := make(map[int]bool)
		for _, l := range rows[i+1].ActiveLanes {
			top[l.Col] = true
		}
		for _, e := range rows[i+1].IncomingEdges {
			top[e.FromCol] = true
		}

		if len(bottom) != len(top) {
			t.Fatalf("continuity break between row %d and %d: bottom=%v top=%v\nrow[%d]=%+v\nrow[%d]=%+v",
				i, i+1, bottom, top, i, rows[i], i+1, rows[i+1])
		}
		for col := range bottom {
			if !top[col] {
				t.Fatalf("orphaned lane col=%d from row %d to %d: bottom=%v top=%v", col, i, i+1, bottom, top)
			}
		}
	}
}

func TestComputeCommitGraph_Topologies(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		if rows := ComputeCommitGraph(nil); len(rows) != 0 {
			t.Fatalf("expected empty rows, got %d", len(rows))
		}
	})

	t.Run("linear history", func(t *testing.T) {
		commits := []Commit{
			{FullSHA: "c3", Parents: []string{"c2"}},
			{FullSHA: "c2", Parents: []string{"c1"}},
			{FullSHA: "c1", Parents: nil},
		}
		rows := ComputeCommitGraph(commits)
		assertGraphInvariants(t, commits, rows)
		if rows[0].MaxLanes != 1 {
			t.Fatalf("expected MaxLanes=1 for linear history, got %d", rows[0].MaxLanes)
		}
		for i, r := range rows {
			if r.Column != 0 {
				t.Fatalf("row %d expected col 0, got %d", i, r.Column)
			}
		}
	})

	t.Run("branch and 2-parent merge", func(t *testing.T) {
		// M merges B into A, both descending from R.
		commits := []Commit{
			{FullSHA: "M", Parents: []string{"A", "B"}},
			{FullSHA: "B", Parents: []string{"R"}},
			{FullSHA: "A", Parents: []string{"R"}},
			{FullSHA: "R", Parents: nil},
		}
		rows := ComputeCommitGraph(commits)
		assertGraphInvariants(t, commits, rows)
		if rows[0].MaxLanes != 2 {
			t.Fatalf("expected MaxLanes=2, got %d", rows[0].MaxLanes)
		}
		if len(rows[0].OutgoingEdges) != 2 {
			t.Fatalf("expected 2 outgoing edges from merge commit, got %+v", rows[0].OutgoingEdges)
		}
		if rows[1].Column != 1 || rows[2].Column != 0 || rows[3].Column != 0 {
			t.Fatalf("unexpected columns: M=%d B=%d A=%d R=%d",
				rows[0].Column, rows[1].Column, rows[2].Column, rows[3].Column)
		}
		// B (col 1) has parent R which is not yet in col 0 (A holds col 0), so R gets merged at row 3 via IncomingEdges!
		if len(rows[3].IncomingEdges) != 2 {
			t.Fatalf("expected 2 incoming edges converging into R, got %+v", rows[3].IncomingEdges)
		}
	})

	t.Run("octopus 3-parent merge", func(t *testing.T) {
		commits := []Commit{
			{FullSHA: "OCTO", Parents: []string{"P1", "P2", "P3"}},
			{FullSHA: "P3", Parents: []string{"BASE"}},
			{FullSHA: "P2", Parents: []string{"BASE"}},
			{FullSHA: "P1", Parents: []string{"BASE"}},
			{FullSHA: "BASE", Parents: nil},
		}
		rows := ComputeCommitGraph(commits)
		assertGraphInvariants(t, commits, rows)
		if rows[0].MaxLanes < 3 {
			t.Fatalf("expected MaxLanes >= 3 for octopus merge, got %d", rows[0].MaxLanes)
		}
		if len(rows[0].OutgoingEdges) != 3 {
			t.Fatalf("expected 3 outgoing edges from octopus merge, got %d", len(rows[0].OutgoingEdges))
		}
	})

	t.Run("disjoint orphan branches and interleaved commits", func(t *testing.T) {
		commits := []Commit{
			{FullSHA: "TIP1", Parents: []string{"A1"}},
			{FullSHA: "TIP2", Parents: []string{"B1"}},
			{FullSHA: "A1", Parents: []string{"ROOT1"}},
			{FullSHA: "ORPHAN", Parents: nil},
			{FullSHA: "B1", Parents: []string{"ROOT1"}},
			{FullSHA: "ROOT1", Parents: nil},
		}
		rows := ComputeCommitGraph(commits)
		assertGraphInvariants(t, commits, rows)
		if rows[0].MaxLanes < 2 {
			t.Fatalf("expected parallel lanes >= 2, got %d", rows[0].MaxLanes)
		}
	})
}

func TestLogFiltered_FileHistory_DistinctAuthors(t *testing.T) {
	ctx := context.Background()
	bareDir := t.TempDir()
	workDir := t.TempDir()

	bare := NewRepo(bareDir)
	if _, err := bare.run(ctx, "init", "--bare", "-b", "main"); err != nil {
		t.Fatalf("init bare: %v", err)
	}

	repo := NewRepo(workDir)
	mustRun := func(args ...string) string {
		t.Helper()
		out, err := repo.run(ctx, args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return out
	}
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(workDir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	mustRun("init", "-b", "main")
	mustRun("config", "user.name", "Alice Dev")
	mustRun("config", "user.email", "alice@example.com")
	mustRun("remote", "add", "origin", bareDir)

	write("alpha.txt", "v1\n")
	mustRun("add", "alpha.txt")
	mustRun("commit", "-m", "init: alpha", "-m", "Detailed body line 1\nDetailed body line 2")
	mustRun("tag", "v0.1.0")
	mustRun("push", "-u", "origin", "main")

	// Branch with slash to verify local vs remote decoration classification!
	if err := repo.CreateBranch(ctx, "feat/sub", "main", true); err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}
	mustRun("config", "user.name", "Bob Reviewer")
	mustRun("config", "user.email", "bob@example.com")
	write("beta.txt", "from feat\n")
	mustRun("add", "beta.txt")
	mustRun("commit", "-m", "feat: add beta")

	// Back on main: rename alpha.txt -> gamma.txt to test FileHistory --follow.
	if err := repo.Checkout(ctx, "main"); err != nil {
		t.Fatalf("Checkout main: %v", err)
	}
	mustRun("mv", "alpha.txt", "gamma.txt")
	write("gamma.txt", "v1\nv2\n")
	mustRun("add", "-A")
	mustRun("commit", "-m", "refactor: rename alpha to gamma")

	all := repo.LogFiltered(ctx, LogFilter{Limit: 20})
	if len(all) != 3 {
		t.Fatalf("expected 3 commits, got %d", len(all))
	}
	// Verify graph invariants on real git log.
	rows := make([]GraphRow, len(all))
	for i, c := range all {
		rows[i] = c.Graph
	}
	assertGraphInvariants(t, all, rows)

	// Verify Children reverse links: init commit should have 2 children (main's tip + feat/sub's tip).
	var initCommit, featCommit, mainCommit *Commit
	for i := range all {
		switch all[i].Subject {
		case "init: alpha":
			initCommit = &all[i]
		case "feat: add beta":
			featCommit = &all[i]
		case "refactor: rename alpha to gamma":
			mainCommit = &all[i]
		}
	}
	if initCommit == nil || featCommit == nil || mainCommit == nil {
		t.Fatalf("missing expected commits in %+v", all)
	}
	if len(initCommit.Children) != 2 {
		t.Fatalf("expected 2 children on init commit, got %v", initCommit.Children)
	}
	if initCommit.AuthorEmail != "alice@example.com" {
		t.Fatalf("unexpected AuthorEmail: %q", initCommit.AuthorEmail)
	}
	if initCommit.Body != "Detailed body line 1\nDetailed body line 2" {
		t.Fatalf("unexpected Body: %q", initCommit.Body)
	}

	// Verify Decorations classification:
	// - mainCommit: HEAD -> main (Kind "head")
	// - featCommit: feat/sub (Kind "local", NOT "remote" despite containing '/')
	// - initCommit: origin/main (Kind "remote"), v0.1.0 (Kind "tag")
	hasDec := func(decs []RefDecoration, name, kind string) bool {
		for _, d := range decs {
			if d.Name == name && d.Kind == kind {
				return true
			}
		}
		return false
	}
	if !hasDec(mainCommit.Decorations, "main", "head") {
		t.Fatalf("expected head decoration 'main', got %+v", mainCommit.Decorations)
	}
	if !hasDec(featCommit.Decorations, "feat/sub", "local") {
		t.Fatalf("expected local decoration 'feat/sub', got %+v", featCommit.Decorations)
	}
	if !hasDec(initCommit.Decorations, "origin/main", "remote") || !hasDec(initCommit.Decorations, "v0.1.0", "tag") {
		t.Fatalf("expected remote 'origin/main' and tag 'v0.1.0', got %+v", initCommit.Decorations)
	}

	// Filter by SHA prefix via Query!
	bySHA := repo.LogFiltered(ctx, LogFilter{Query: featCommit.SHA})
	if len(bySHA) != 1 || bySHA[0].FullSHA != featCommit.FullSHA {
		t.Fatalf("Query by SHA %s failed: got %+v", featCommit.SHA, bySHA)
	}

	// Filter by Author.
	byAuthor := repo.LogFiltered(ctx, LogFilter{Author: "alice@example.com"})
	if len(byAuthor) != 1 || byAuthor[0].FullSHA != initCommit.FullSHA {
		t.Fatalf("Author filter failed: got %+v", byAuthor)
	}

	// Filter by --remotes.
	remotesOnly := repo.LogFiltered(ctx, LogFilter{Branch: "--remotes"})
	if len(remotesOnly) != 1 || remotesOnly[0].FullSHA != initCommit.FullSHA {
		t.Fatalf("--remotes filter failed: got %+v", remotesOnly)
	}

	// Filter by Since.
	future := repo.LogFiltered(ctx, LogFilter{Since: "2099-01-01"})
	if len(future) != 0 {
		t.Fatalf("expected 0 commits for future Since, got %d", len(future))
	}
	recent := repo.LogFiltered(ctx, LogFilter{Since: "24 hours ago"})
	if len(recent) != 3 {
		t.Fatalf("expected 3 commits in last 24h, got %d", len(recent))
	}

	// FileHistory follows rename alpha.txt -> gamma.txt (2 commits!).
	hist := repo.FileHistory(ctx, "gamma.txt", 10)
	if len(hist) != 2 {
		t.Fatalf("expected 2 commits in FileHistory across rename, got %d: %+v", len(hist), hist)
	}

	// DistinctAuthors.
	authors, err := repo.DistinctAuthors(ctx, 10)
	if err != nil {
		t.Fatalf("DistinctAuthors: %v", err)
	}
	if len(authors) != 2 || !slices.Contains(authors, "Alice Dev") || !slices.Contains(authors, "Bob Reviewer") {
		t.Fatalf("unexpected DistinctAuthors: %v", authors)
	}
}
