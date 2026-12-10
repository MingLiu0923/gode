package git

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCommitFileDiffAndCommitDiff(t *testing.T) {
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
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mustRun("init", "-b", "main")
	mustRun("config", "user.name", "tester")
	mustRun("config", "user.email", "tester@example.com")

	// Commit 1 (root commit): add a.go and b.go
	write("a.go", "package main\n\nfunc A() int { return 1 }\n")
	write("b.go", "package main\n\n// B returns a greeting.\nfunc B() string {\n\tmsg := \"old\"\n\treturn msg\n}\n")
	mustRun("add", "a.go", "b.go")
	mustRun("commit", "-m", "root commit")

	// Commit 2: modify a.go
	write("a.go", "package main\n\nfunc A() int { return 42 }\n")
	mustRun("add", "a.go")
	mustRun("commit", "-m", "update A")

	// Commit 3: rename b.go -> pkg/b_new.go with a 1-line edit (>80% similarity for git -M), and delete a.go
	if err := os.Remove(filepath.Join(dir, "b.go")); err != nil {
		t.Fatal(err)
	}
	write("pkg/b_new.go", "package main\n\n// B returns a greeting.\nfunc B() string {\n\tmsg := \"renamed\"\n\treturn msg\n}\n")
	if err := os.Remove(filepath.Join(dir, "a.go")); err != nil {
		t.Fatal(err)
	}
	mustRun("add", "-A")
	mustRun("commit", "-m", "rename b and delete a")

	commits := repo.Log(ctx, 10, "ALL", "")
	if len(commits) != 3 {
		t.Fatalf("expected 3 commits, got %d", len(commits))
	}
	c3, c2, c1 := commits[0], commits[1], commits[2]

	// 1. Root commit: parent is empty, CommitFileDiff returns added lines
	if p := repo.CommitParentSHA(ctx, c1.FullSHA); p != "" {
		t.Fatalf("expected root commit parent empty, got %q", p)
	}
	rootDiff, err := repo.CommitFileDiff(ctx, c1.FullSHA, "a.go", "", DiffOptions{})
	if err != nil {
		t.Fatalf("CommitFileDiff root: %v", err)
	}
	if rootDiff.Status != "A" || rootDiff.Added != 3 || len(rootDiff.Hunks) == 0 {
		t.Fatalf("unexpected root commit diff: %+v", rootDiff)
	}

	// 2. Normal modification commit: parent matches c1, ShowFileAtRef returns parent & commit versions
	if p := repo.CommitParentSHA(ctx, c2.FullSHA); p != c1.FullSHA {
		t.Fatalf("expected c2 parent %q, got %q", c1.FullSHA, p)
	}
	modDiff, err := repo.CommitFileDiff(ctx, c2.FullSHA, "a.go", "", DiffOptions{})
	if err != nil {
		t.Fatalf("CommitFileDiff mod: %v", err)
	}
	if modDiff.Added != 1 || modDiff.Deleted != 1 || len(modDiff.Hunks) != 1 {
		t.Fatalf("unexpected mod diff: %+v", modDiff)
	}
	oldTxt, err := repo.ShowFileAtRef(ctx, c1.FullSHA, "a.go")
	if err != nil || oldTxt != "package main\n\nfunc A() int { return 1 }\n" {
		t.Fatalf("ShowFileAtRef c1 failed: err=%v txt=%q", err, oldTxt)
	}
	newTxt, err := repo.ShowFileAtRef(ctx, c2.FullSHA, "a.go")
	if err != nil || newTxt != "package main\n\nfunc A() int { return 42 }\n" {
		t.Fatalf("ShowFileAtRef c2 failed: err=%v txt=%q", err, newTxt)
	}

	// 3. Rename + delete commit: CommitFiles uses -z and reports clean OldPath/RelPath without {a => b}
	c3Files := repo.CommitFiles(ctx, c3.FullSHA)
	if len(c3Files) != 2 {
		t.Fatalf("expected 2 files in c3, got %+v", c3Files)
	}
	var renamedFile, deletedFile *CommitFile
	for i := range c3Files {
		switch c3Files[i].RelPath {
		case "pkg/b_new.go":
			renamedFile = &c3Files[i]
		case "a.go":
			deletedFile = &c3Files[i]
		}
	}
	if renamedFile == nil || renamedFile.Status != "R" || renamedFile.OldPath != "b.go" {
		t.Fatalf("expected clean renamed file R b.go -> pkg/b_new.go, got %+v", c3Files)
	}
	if deletedFile == nil || deletedFile.Status != "D" || deletedFile.Deleted != 3 {
		t.Fatalf("expected deleted a.go with 3 deleted lines, got %+v", c3Files)
	}

	renDiff, err := repo.CommitFileDiff(ctx, c3.FullSHA, renamedFile.RelPath, renamedFile.OldPath, DiffOptions{})
	if err != nil {
		t.Fatalf("CommitFileDiff rename: %v", err)
	}
	if renDiff.Status != "R" || renDiff.OldPath != "b.go" || renDiff.RelPath != "pkg/b_new.go" {
		t.Fatalf("unexpected rename diff: %+v", renDiff)
	}

	delDiff, err := repo.CommitFileDiff(ctx, c3.FullSHA, "a.go", "", DiffOptions{})
	if err != nil {
		t.Fatalf("CommitFileDiff delete: %v", err)
	}
	if delDiff.Status != "D" || delDiff.Deleted != 3 {
		t.Fatalf("unexpected delete diff: %+v", delDiff)
	}

	// 4. Full commit diff returns both files in c3
	allC3, err := repo.CommitDiff(ctx, c3.FullSHA, false)
	if err != nil {
		t.Fatalf("CommitDiff c3: %v", err)
	}
	if len(allC3) != 2 {
		t.Fatalf("expected 2 files in CommitDiff(c3), got %d", len(allC3))
	}
}

func TestBranchSortingNaturalAndRecent(t *testing.T) {
	if CompareNatural("YAAS-6205", "YAAS-22907") >= 0 {
		t.Fatalf("expected YAAS-6205 < YAAS-22907")
	}
	if CompareNatural("release/1.2", "release/1.10") >= 0 {
		t.Fatalf("expected release/1.2 < release/1.10")
	}
	if CompareNatural("alpha", "Beta") >= 0 {
		t.Fatalf("expected case-insensitive alpha < Beta")
	}

	branches := []BranchInfo{
		{Name: "zeta", CommitUnix: 500},
		{Name: "YAAS-22907/z-task", CommitUnix: 100},
		{Name: "YAAS-6205/a-task", CommitUnix: 900, CheckoutOrder: 2},
		{Name: "main", CommitUnix: 200, CheckoutOrder: 3},
		{Name: "feat/beta", CommitUnix: 300},
		{Name: "feat/alpha", CommitUnix: 800, Current: true, CheckoutOrder: 1},
		{Name: "alpha", CommitUnix: 150},
	}

	// Name sort: Current first -> main -> natural A-Z
	byName := SortBranches(branches, BranchSortName)
	wantName := []string{
		"feat/alpha", // Current
		"main",       // Default branch pinned after current
		"alpha",
		"feat/beta",
		"YAAS-6205/a-task",
		"YAAS-22907/z-task",
		"zeta",
	}
	for i, w := range wantName {
		if byName[i].Name != w {
			t.Fatalf("SortBranches(Name)[%d] = %q, want %q (full=%v)", i, byName[i].Name, w, byName)
		}
	}

	// Recent sort: Current first -> recent checkout MRU -> CommitUnix desc
	byRecent := SortBranches(branches, BranchSortRecent)
	wantRecent := []string{
		"feat/alpha",        // Current (order 1)
		"YAAS-6205/a-task",  // CheckoutOrder 2
		"main",              // CheckoutOrder 3
		"zeta",              // CommitUnix 500
		"feat/beta",         // CommitUnix 300
		"alpha",             // CommitUnix 150
		"YAAS-22907/z-task", // CommitUnix 100
	}
	for i, w := range wantRecent {
		if byRecent[i].Name != w {
			t.Fatalf("SortBranches(Recent)[%d] = %q, want %q", i, byRecent[i].Name, w)
		}
	}

	// BuildSortedPrefixTree in Name mode: Current folder ("feat") pinned at very top, then main/leaves A-Z, then other dirs natural A-Z.
	nameTree := BuildSortedPrefixTree(branches, BranchSortName)
	if len(nameTree.Items) != 6 || nameTree.Items[0].Dir == nil || nameTree.Items[0].Dir.Name != "feat" {
		t.Fatalf("expected current branch dir 'feat' first in Name mode Items, got %+v", nameTree.Items)
	}
	if nameTree.Items[1].Leaf == nil || nameTree.Items[1].Leaf.Leaf != "main" {
		t.Fatalf("expected main second in Name mode Items, got %+v", nameTree.Items[1])
	}
	if nameTree.Items[4].Dir == nil || nameTree.Items[4].Dir.Name != "YAAS-6205" || nameTree.Items[5].Dir == nil || nameTree.Items[5].Dir.Name != "YAAS-22907" {
		t.Fatalf("expected YAAS-6205 before YAAS-22907 in Name mode, got %+v", nameTree.Items)
	}

	// BuildSortedPrefixTree in Recent mode: unified Items order = feat (Current) -> YAAS-6205 (order 2) -> main (order 3) -> zeta (500) -> alpha (150) -> YAAS-22907 (100)!
	recentTree := BuildSortedPrefixTree(branches, BranchSortRecent)
	wantRecentRoot := []string{"dir:feat", "dir:YAAS-6205", "leaf:main", "leaf:zeta", "leaf:alpha", "dir:YAAS-22907"}
	if len(recentTree.Items) != len(wantRecentRoot) {
		t.Fatalf("unexpected recentTree.Items len=%d", len(recentTree.Items))
	}
	for i, want := range wantRecentRoot {
		var got string
		if recentTree.Items[i].Dir != nil {
			got = "dir:" + recentTree.Items[i].Dir.Name
		} else if recentTree.Items[i].Leaf != nil {
			got = "leaf:" + recentTree.Items[i].Leaf.Leaf
		}
		if got != want {
			t.Fatalf("recentTree.Items[%d] = %q, want %q", i, got, want)
		}
	}
}

func TestBranchCheckoutOrderFromRealReflog(t *testing.T) {
	dir := t.TempDir()
	repo := NewRepo(dir)
	ctx := context.Background()

	mustRun := func(args ...string) {
		t.Helper()
		if _, err := repo.run(ctx, args...); err != nil {
			t.Fatalf("git %v failed: %v", args, err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustRun("init", "-b", "main")
	mustRun("config", "user.name", "tester")
	mustRun("config", "user.email", "tester@example.com")
	mustRun("add", "main.go")
	mustRun("commit", "-m", "init")
	mustRun("branch", "alpha")
	mustRun("branch", "YAAS-6205/employees")
	mustRun("branch", "YAAS-22907/other")

	// 1. Checkout YAAS-6205/employees -> YAAS-6205/employees must float to #1 ABOVE main!
	if err := repo.Checkout(ctx, "YAAS-6205/employees"); err != nil {
		t.Fatalf("checkout YAAS-6205/employees: %v", err)
	}
	local, _, _, _ := repo.Branches(ctx)
	tree := BuildSortedPrefixTree(local, BranchSortRecent)
	if len(tree.Items) < 2 || tree.Items[0].Dir == nil || tree.Items[0].Dir.Name != "YAAS-6205" || !tree.Items[0].Dir.HasCurrent {
		t.Fatalf("expected YAAS-6205 dir at very top after checkout, got %+v", tree.Items)
	}
	if tree.Items[1].Leaf == nil || tree.Items[1].Leaf.Full != "main" {
		t.Fatalf("expected previous branch main at #2 right below current, got %+v", tree.Items[1])
	}

	// 2. Checkout alpha -> alpha is #1, YAAS-6205 is #2 (just switched from), main is #3!
	if err := repo.Checkout(ctx, "alpha"); err != nil {
		t.Fatalf("checkout alpha: %v", err)
	}
	local, _, _, _ = repo.Branches(ctx)
	tree = BuildSortedPrefixTree(local, BranchSortRecent)
	if len(tree.Items) < 3 {
		t.Fatalf("expected at least 3 top-level items, got %d", len(tree.Items))
	}
	if tree.Items[0].Leaf == nil || tree.Items[0].Leaf.Full != "alpha" {
		t.Fatalf("expected current branch alpha at #1, got %+v", tree.Items[0])
	}
	if tree.Items[1].Dir == nil || tree.Items[1].Dir.Name != "YAAS-6205" {
		t.Fatalf("expected previously checked-out YAAS-6205 at #2, got %+v", tree.Items[1])
	}
	if tree.Items[2].Leaf == nil || tree.Items[2].Leaf.Full != "main" {
		t.Fatalf("expected main at #3, got %+v", tree.Items[2])
	}
}

func TestBranchSortAndPrefixTreePrioritizesFavoritesBeneathCurrent(t *testing.T) {
	branches := []BranchInfo{
		{Name: "alpha", CommitUnix: 900, CheckoutOrder: 2},
		{Name: "main", CommitUnix: 800, Current: true, CheckoutOrder: 1},
		{Name: "zebra", CommitUnix: 100, Favorite: true},
		{Name: "feat/old-fav", CommitUnix: 50, Favorite: true},
		{Name: "feat/unstarred", CommitUnix: 700},
		{Name: "hotfix/recent", CommitUnix: 950, CheckoutOrder: 3},
	}

	// Both Name and Recent sort must rank: Current #1 -> Favorites #2 -> others.
	for _, mode := range []BranchSortMode{BranchSortRecent, BranchSortName} {
		sorted := SortBranches(branches, mode)
		if sorted[0].Name != "main" {
			t.Fatalf("mode=%s: expected Current 'main' at index 0, got %q", mode, sorted[0].Name)
		}
		if !sorted[1].Favorite || !sorted[2].Favorite {
			t.Fatalf("mode=%s: expected favorited branches at indices 1..2, got %+v", mode, sorted[:4])
		}
		if sorted[3].Favorite {
			t.Fatalf("mode=%s: unexpected favorite at index 3: %+v", mode, sorted[3])
		}

		tree := BuildSortedPrefixTree(branches, mode)
		if len(tree.Items) < 3 {
			t.Fatalf("mode=%s: unexpected items len=%d", mode, len(tree.Items))
		}
		// Item 0 must be Current leaf ("main").
		if tree.Items[0].Leaf == nil || tree.Items[0].Leaf.Full != "main" {
			t.Fatalf("mode=%s: expected current 'main' at Items[0], got %+v", mode, tree.Items[0])
		}
		// Items 1 & 2 must be the favorited leaf ("zebra") and the folder holding a favorite ("feat").
		favNames := map[string]bool{}
		for _, it := range tree.Items[1:3] {
			if it.Leaf != nil {
				favNames["leaf:"+it.Leaf.Full] = true
			} else if it.Dir != nil {
				if !it.Dir.HasFavorite {
					t.Fatalf("mode=%s: expected dir %q to have HasFavorite=true", mode, it.Dir.Name)
				}
				favNames["dir:"+it.Dir.Name] = true
				// Inside "feat/", "old-fav" must sort before "unstarred".
				if len(it.Dir.Leaves) != 2 || it.Dir.Leaves[0].Full != "feat/old-fav" {
					t.Fatalf("mode=%s: expected feat/old-fav first inside feat/, got %+v", mode, it.Dir.Leaves)
				}
			}
		}
		if !favNames["leaf:zebra"] || !favNames["dir:feat"] {
			t.Fatalf("mode=%s: expected leaf:zebra and dir:feat in Items[1:3], got %+v", mode, favNames)
		}
	}
}
