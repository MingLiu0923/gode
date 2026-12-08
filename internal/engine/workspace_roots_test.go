package engine

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestMultiRootAddListResolveSearchAndRemove(t *testing.T) {
	base := t.TempDir()
	alphaDir := filepath.Join(base, "alpha")
	betaDir := filepath.Join(base, "beta")
	nestedAlphaDir := filepath.Join(base, "nested", "alpha")

	write := func(abs, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", abs, err)
		}
		if err := os.WriteFile(abs, []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", abs, err)
		}
	}

	write(filepath.Join(alphaDir, "main.go"), "package main\n// SHARED_TOKEN_ALPHA\nfunc main() {}\n")
	write(filepath.Join(alphaDir, "pkg", "util.go"), "package pkg\nconst Token = \"SHARED_TOKEN\"\n")
	write(filepath.Join(alphaDir, ".gitignore"), "ignored.txt\n")
	write(filepath.Join(alphaDir, "ignored.txt"), "SHARED_TOKEN_IGNORED_A\n")

	write(filepath.Join(betaDir, "main.go"), "package main\n// SHARED_TOKEN_BETA\nfunc main() {}\n")
	write(filepath.Join(betaDir, "service", "api.go"), "package service\nconst Token = \"SHARED_TOKEN\"\n")
	write(filepath.Join(betaDir, ".gitignore"), "secret.log\n")
	write(filepath.Join(betaDir, "secret.log"), "SHARED_TOKEN_IGNORED_B\n")

	write(filepath.Join(nestedAlphaDir, "readme.md"), "# nested alpha\n")

	eng, err := New(alphaDir, "headless")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Close()

	if eng.IsMultiRoot() {
		t.Fatalf("expected single-root initially")
	}
	alphaMainAbs := filepath.Clean(filepath.Join(alphaDir, "main.go"))
	alphaDoc, err := eng.GetOrOpenDocument(alphaMainAbs)
	if err != nil {
		t.Fatalf("open alpha/main.go: %v", err)
	}
	if alphaDoc.RelPath != "main.go" {
		t.Fatalf("single-root RelPath = %q, want %q", alphaDoc.RelPath, "main.go")
	}

	// Attach betaDir.
	betaRoot, added, err := eng.AddWorkspaceRoot(betaDir)
	if err != nil {
		t.Fatalf("AddWorkspaceRoot(beta): %v", err)
	}
	if !added || betaRoot.Name != "beta" {
		t.Fatalf("AddWorkspaceRoot(beta) = (%+v, %v), want (Name=beta, added=true)", betaRoot, added)
	}
	// Duplicate attach is idempotent.
	if r2, added2, err := eng.AddWorkspaceRoot(betaDir); err != nil || added2 || r2.Name != "beta" {
		t.Fatalf("duplicate AddWorkspaceRoot(beta) = (%+v, %v, %v)", r2, added2, err)
	}
	if !eng.IsMultiRoot() {
		t.Fatalf("expected IsMultiRoot() == true after attaching beta")
	}
	if alphaDoc.RelPath != "alpha/main.go" {
		t.Fatalf("expected open primary doc RelPath remapped to %q, got %q", "alpha/main.go", alphaDoc.RelPath)
	}

	// Attach nested/alpha to verify unique alias disambiguation (no '/').
	nestedRoot, addedNested, err := eng.AddWorkspaceRoot(nestedAlphaDir)
	if err != nil {
		t.Fatalf("AddWorkspaceRoot(nested/alpha): %v", err)
	}
	if !addedNested || nestedRoot.Name == "alpha" || strings.Contains(nestedRoot.Name, "/") {
		t.Fatalf("unexpected disambiguated root alias: %+v (added=%v)", nestedRoot, addedNested)
	}

	// ListFiles spans all roots with virtual rel paths.
	files, err := eng.ListFiles(context.Background(), "")
	if err != nil {
		t.Fatalf("ListFiles: %v", err)
	}
	rels := make([]string, 0, len(files))
	for _, f := range files {
		rels = append(rels, f.RelPath)
	}
	for _, want := range []string{"alpha/main.go", "alpha/pkg/util.go", "beta/main.go", "beta/service/api.go", nestedRoot.Name + "/readme.md"} {
		if !slices.Contains(rels, want) {
			t.Fatalf("ListFiles missing %q; got %v", want, rels)
		}
	}

	// ListWorkspaceDirs includes root aliases and nested directories.
	dirs := eng.ListWorkspaceDirs()
	for _, want := range []string{"alpha", "alpha/pkg", "beta", "beta/service", nestedRoot.Name} {
		if !slices.Contains(dirs, want) {
			t.Fatalf("ListWorkspaceDirs missing %q; got %v", want, dirs)
		}
	}

	// ResolvePath handles both virtual paths and absolute paths across roots.
	gotAbs, gotRel, err := eng.ResolvePath("beta/service/api.go")
	if err != nil || gotAbs != filepath.Clean(filepath.Join(betaDir, "service", "api.go")) || gotRel != "beta/service/api.go" {
		t.Fatalf("ResolvePath(virtual) = (%q, %q, %v)", gotAbs, gotRel, err)
	}
	gotAbs2, gotRel2, err := eng.ResolvePath(filepath.Join(betaDir, "main.go"))
	if err != nil || gotAbs2 != filepath.Clean(filepath.Join(betaDir, "main.go")) || gotRel2 != "beta/main.go" {
		t.Fatalf("ResolvePath(abs) = (%q, %q, %v)", gotAbs2, gotRel2, err)
	}

	// WorkspaceSearch searches across all roots while honoring each root's .gitignore.
	hits, err := eng.WorkspaceSearch(context.Background(), SearchRequest{Query: "SHARED_TOKEN"})
	if err != nil {
		t.Fatalf("WorkspaceSearch: %v", err)
	}
	hitRels := make([]string, 0, len(hits))
	for _, h := range hits {
		hitRels = append(hitRels, h.RelPath)
	}
	for _, want := range []string{"alpha/main.go", "alpha/pkg/util.go", "beta/main.go", "beta/service/api.go"} {
		if !slices.Contains(hitRels, want) {
			t.Fatalf("WorkspaceSearch missing %q; hits=%v", want, hitRels)
		}
	}
	for _, forbidden := range []string{"alpha/ignored.txt", "beta/secret.log"} {
		if slices.Contains(hitRels, forbidden) {
			t.Fatalf("WorkspaceSearch must honor per-root .gitignore, unexpectedly matched %q", forbidden)
		}
	}

	// File operations inside attached secondary root beta.
	createdAbs, err := eng.CreateFile("beta/service/new.go")
	if err != nil {
		t.Fatalf("CreateFile in secondary root: %v", err)
	}
	if _, err := os.Stat(createdAbs); err != nil {
		t.Fatalf("created file missing on disk: %v", err)
	}
	renamedAbs, err := eng.RenamePath("beta/service/new.go", "beta/service/renamed.go")
	if err != nil {
		t.Fatalf("RenamePath in secondary root: %v", err)
	}
	if _, err := os.Stat(renamedAbs); err != nil {
		t.Fatalf("renamed file missing on disk: %v", err)
	}
	if err := eng.DeletePath("beta/service/renamed.go"); err != nil {
		t.Fatalf("DeletePath in secondary root: %v", err)
	}
	if _, err := os.Stat(renamedAbs); !os.IsNotExist(err) {
		t.Fatalf("expected renamed.go removed from disk, err=%v", err)
	}

	// Workspace root folders themselves MUST NOT be deletable or renamable on disk.
	if err := eng.DeletePath("beta"); err == nil {
		t.Fatalf("expected DeletePath on attached workspace root to fail")
	}
	if err := eng.DeletePath("alpha"); err == nil {
		t.Fatalf("expected DeletePath on primary workspace root to fail")
	}
	if _, err := eng.RenamePath("beta", "beta2"); err == nil {
		t.Fatalf("expected RenamePath on attached workspace root to fail")
	}

	// Primary root cannot be detached.
	if err := eng.RemoveWorkspaceRoot(alphaDir); err == nil {
		t.Fatalf("expected RemoveWorkspaceRoot(primary) to fail")
	}

	// Open a doc in beta, then detach nested/alpha and beta -> beta doc closes, beta stays on disk, alpha doc returns to single-root RelPath.
	betaMainAbs := filepath.Clean(filepath.Join(betaDir, "main.go"))
	if _, err := eng.GetOrOpenDocument(betaMainAbs); err != nil {
		t.Fatalf("open beta/main.go: %v", err)
	}
	if err := eng.RemoveWorkspaceRoot(nestedAlphaDir); err != nil {
		t.Fatalf("RemoveWorkspaceRoot(nested/alpha): %v", err)
	}
	if err := eng.RemoveWorkspaceRoot(betaDir); err != nil {
		t.Fatalf("RemoveWorkspaceRoot(beta): %v", err)
	}
	if eng.IsMultiRoot() {
		t.Fatalf("expected single-root mode after detaching all extra roots")
	}
	eng.mu.RLock()
	_, betaStillOpen := eng.docs[betaMainAbs]
	eng.mu.RUnlock()
	if betaStillOpen {
		t.Fatalf("expected open doc in detached root beta to be closed")
	}
	if _, err := os.Stat(betaMainAbs); err != nil {
		t.Fatalf("detaching workspace root must NOT delete files on disk: %v", err)
	}
	if alphaDoc.RelPath != "main.go" {
		t.Fatalf("expected alpha doc RelPath restored to %q, got %q", "main.go", alphaDoc.RelPath)
	}
}

func TestMultiRootPerRootLSPKeys(t *testing.T) {
	base := t.TempDir()
	primary := filepath.Join(base, "primary")
	secondary := filepath.Join(base, "secondary")
	_ = os.MkdirAll(primary, 0o755)
	_ = os.MkdirAll(secondary, 0o755)

	eng, err := New(primary, "headless")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Close()

	if got := eng.lspEntryKey(primary, "go"); got != "go" {
		t.Fatalf("primary root LSP key = %q, want %q for backward compatibility", got, "go")
	}
	secKey := eng.lspEntryKey(secondary, "go")
	if secKey == "go" || !strings.HasPrefix(secKey, "go\x00") {
		t.Fatalf("secondary root LSP key = %q, want distinct root-scoped key", secKey)
	}
}

func TestMultiRootResolversForMCP(t *testing.T) {
	base := t.TempDir()
	alpha := filepath.Join(base, "alpha")
	beta := filepath.Join(base, "beta")
	_ = os.MkdirAll(filepath.Join(alpha, "cmd"), 0o755)
	_ = os.MkdirAll(filepath.Join(beta, "pkg", "svc"), 0o755)
	_ = os.WriteFile(filepath.Join(beta, "pkg", "svc", "api.go"), []byte("package svc\n"), 0o644)

	eng, err := New(alpha, "headless")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Close()
	if _, _, err := eng.AddWorkspaceRoot(beta); err != nil {
		t.Fatalf("AddWorkspaceRoot(beta): %v", err)
	}

	// ResolveWorkspaceRoot by alias, case-insensitive alias, abs path, and unknown error.
	if r, err := eng.ResolveWorkspaceRoot(""); err != nil || r.Name != "alpha" {
		t.Fatalf("ResolveWorkspaceRoot('') = (%+v, %v)", r, err)
	}
	if r, err := eng.ResolveWorkspaceRoot("beta"); err != nil || r.Name != "beta" {
		t.Fatalf("ResolveWorkspaceRoot('beta') = (%+v, %v)", r, err)
	}
	if r, err := eng.ResolveWorkspaceRoot("BETA"); err != nil || r.Name != "beta" {
		t.Fatalf("ResolveWorkspaceRoot('BETA') = (%+v, %v)", r, err)
	}
	if r, err := eng.ResolveWorkspaceRoot(filepath.Join(beta, "pkg", "svc", "api.go")); err != nil || r.Name != "beta" {
		t.Fatalf("ResolveWorkspaceRoot(abs) = (%+v, %v)", r, err)
	}
	if _, err := eng.ResolveWorkspaceRoot("nonexistent"); err == nil || !strings.Contains(err.Error(), "beta") {
		t.Fatalf("expected unknown root error listing available roots, got %v", err)
	}

	// ResolveRootAndPackage handles both explicit root and "<rootName>/..." prefix auto-inference.
	if r, pkg, err := eng.ResolveRootAndPackage("beta", "./pkg/svc"); err != nil || r.Name != "beta" || pkg != "./pkg/svc" {
		t.Fatalf("ResolveRootAndPackage(explicit) = (%+v, %q, %v)", r, pkg, err)
	}
	if r, pkg, err := eng.ResolveRootAndPackage("beta", "./beta/pkg/svc"); err != nil || r.Name != "beta" || pkg != "./pkg/svc" {
		t.Fatalf("ResolveRootAndPackage(redundant prefix) = (%+v, %q, %v)", r, pkg, err)
	}
	if r, pkg, err := eng.ResolveRootAndPackage("", "./beta/..."); err != nil || r.Name != "beta" || pkg != "./..." {
		t.Fatalf("ResolveRootAndPackage(inferred) = (%+v, %q, %v)", r, pkg, err)
	}
	if r, pkg, err := eng.ResolveRootAndPackage("", "beta"); err != nil || r.Name != "beta" || pkg != "." {
		t.Fatalf("ResolveRootAndPackage(root only) = (%+v, %q, %v)", r, pkg, err)
	}

	// ResolveGitTarget maps virtual paths, abs paths, and explicit root+localRel cleanly.
	if r, localRel, err := eng.ResolveGitTarget("", "beta/pkg/svc/api.go"); err != nil || r.Name != "beta" || localRel != "pkg/svc/api.go" {
		t.Fatalf("ResolveGitTarget(virtual) = (%+v, %q, %v)", r, localRel, err)
	}
	if r, localRel, err := eng.ResolveGitTarget("", filepath.Join(beta, "pkg", "svc", "api.go")); err != nil || r.Name != "beta" || localRel != "pkg/svc/api.go" {
		t.Fatalf("ResolveGitTarget(abs) = (%+v, %q, %v)", r, localRel, err)
	}
	if r, localRel, err := eng.ResolveGitTarget("beta", "pkg/svc/api.go"); err != nil || r.Name != "beta" || localRel != "pkg/svc/api.go" {
		t.Fatalf("ResolveGitTarget(explicit root) = (%+v, %q, %v)", r, localRel, err)
	}
}
