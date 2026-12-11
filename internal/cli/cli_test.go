package cli

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"gode/internal/config"
	"gode/internal/engine"
	"gode/internal/ipc"
)

func TestRequireAttachedMCP(t *testing.T) {
	root := t.TempDir()
	args, err := ParseCLIArgs([]string{"--mcp", "--require-attach", root})
	if err != nil || !args.MCP || !args.RequireAttach || args.Target != root {
		t.Fatalf("unexpected parsed MCP args: %+v, %v", args, err)
	}
	for _, flags := range [][]string{{"--require-attach"}, {"--mcp", "--require-attach", "--headless"}, {"--mcp", "--require-attach", "--diff", root, root}} {
		if _, err := ParseCLIArgs(flags); err == nil {
			t.Fatalf("conflicting flags accepted: %v", flags)
		}
	}
	if err := runMCP(root, false, true); err == nil || !strings.Contains(err.Error(), "workspace engine") {
		t.Fatalf("missing workspace owner should fail before starting MCP: %v", err)
	}
}

func TestAttachedMCPNeverFallsBackOnDisconnect(t *testing.T) {
	root := t.TempDir()
	e, err := engine.New(root, "gui")
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	listener, err := ipc.Listen(root, e)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	stopped := make(chan error, 1)
	go func() { stopped <- runAttachedMCP(ctx, root, serverTransport) }()
	client := mcp.NewClient(&mcp.Implementation{Name: "attached-mcp-test", Version: "1"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	call := &mcp.CallToolParams{Name: "editor_context", Arguments: map[string]any{}}
	result, err := session.CallTool(ctx, call)
	if err != nil || result.IsError {
		t.Fatalf("workspace engine should be reachable: %v, %v", result, err)
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	result, err = session.CallTool(ctx, call)
	if err == nil && !result.IsError {
		t.Fatalf("attached-only MCP continued serving after engine teardown: %+v", result)
	}
	_ = session.Close()
	select {
	case <-stopped:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestFilterLaunchArgsDropsMacOSPSN(t *testing.T) {
	got := filterLaunchArgs([]string{"-psn_0_123456", "--version", "/tmp/demo"})
	want := []string{"--version", "/tmp/demo"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("filterLaunchArgs = %v, want %v", got, want)
	}
}

func TestResolveDefaultGUIWorkspaceAvoidsRootDisk(t *testing.T) {
	recent := t.TempDir()
	cfg := config.Default()
	cfg.RecentWorkspaces = []string{"/", "/nonexistent/path/for/gode", recent}

	got := resolveDefaultGUIWorkspace("/", cfg)
	if filepath.Clean(got) != filepath.Clean(recent) {
		t.Fatalf("resolveDefaultGUIWorkspace(\"/\") = %q, want recent %q", got, recent)
	}
}

func TestResolveDefaultGUIWorkspaceKeepsProjectCWD(t *testing.T) {
	proj := t.TempDir()
	recent := t.TempDir()
	cfg := config.Default()
	cfg.RecentWorkspaces = []string{recent}

	got := resolveDefaultGUIWorkspace(proj, cfg)
	if filepath.Clean(got) != filepath.Clean(proj) {
		t.Fatalf("resolveDefaultGUIWorkspace(%q) = %q, want %q", proj, got, proj)
	}
}

func TestResolveDefaultGUIWorkspaceFallbackWhenNoRecent(t *testing.T) {
	cfg := config.Default()
	got := resolveDefaultGUIWorkspace("/", cfg)
	if config.IsUnsafeWorkspaceDir(got) {
		t.Fatalf("fallback workspace %q must not be unsafe root", got)
	}
	if info, err := os.Stat(got); err != nil || !info.IsDir() {
		t.Fatalf("fallback workspace %q should be an existing directory: %v", got, err)
	}
}

func TestResolveDefaultGUIWorkspacesMultiWindowRestore(t *testing.T) {
	projA := t.TempDir()
	projB := t.TempDir()
	projC := t.TempDir()
	cfg := config.Default()
	cfg.RestoreLastWorkspace = true
	cfg.RecentWorkspaces = []string{projA}

	// 1. Finder/Dock launch (cwd="/") restores all valid saved open windows in focus order.
	got := resolveDefaultGUIWorkspaces("/", cfg, []string{projB, projA, "/nonexistent/gode/dir", projB})
	want := []string{filepath.Clean(projB), filepath.Clean(projA)}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("resolveDefaultGUIWorkspaces(/) = %v, want %v", got, want)
	}

	// 2. Explicit terminal project cwd opens ONLY that project, not unrelated saved windows.
	gotCWD := resolveDefaultGUIWorkspaces(projC, cfg, []string{projB, projA})
	wantCWD := []string{filepath.Clean(projC)}
	if !reflect.DeepEqual(gotCWD, wantCWD) {
		t.Fatalf("resolveDefaultGUIWorkspaces(projC) = %v, want %v", gotCWD, wantCWD)
	}

	// 3. Disabling RestoreLastWorkspace skips multi-window restore cleanly.
	cfg.RestoreLastWorkspace = false
	gotOff := resolveDefaultGUIWorkspaces("/", cfg, []string{projB, projA})
	if len(gotOff) != 1 || gotOff[0] == filepath.Clean(projB) || gotOff[0] == filepath.Clean(projA) {
		t.Fatalf("expected fallback workspace when RestoreLastWorkspace=false, got %v", gotOff)
	}

	// 4. Verify ephemeral CLI launches (--diff / explicit path / project CWD when session exists)
	// skip overwriting saved open_windows.json while normal Finder/Dock launches persist it.
	if !shouldSkipWindowSessionPersist(true, false, false, nil) {
		t.Fatalf("--diff must always skip persisting open_windows.json")
	}
	if !shouldSkipWindowSessionPersist(false, true, false, []string{projA, projB}) {
		t.Fatalf("explicit target CLI launch must not overwrite existing saved multi-window session")
	}
	if !shouldSkipWindowSessionPersist(false, false, true, []string{projA, projB}) {
		t.Fatalf("explicit CWD CLI launch must not overwrite existing saved multi-window session")
	}
	if shouldSkipWindowSessionPersist(false, false, false, []string{projA, projB}) {
		t.Fatalf("normal Finder/Dock session launch must persist open_windows.json")
	}
	if shouldSkipWindowSessionPersist(false, false, true, nil) {
		t.Fatalf("first-time CLI launch with no saved session should persist open_windows.json")
	}
}

func TestFindWorkspaceRootMultiLanguage(t *testing.T) {
	markers := []string{
		"go.work",
		"go.mod",
		".git",
		"package.json",
		"Cargo.toml",
		"pyproject.toml",
		"pom.xml",
		"build.gradle",
		"build.gradle.kts",
		"CMakeLists.txt",
	}
	for _, marker := range markers {
		t.Run(marker, func(t *testing.T) {
			root := t.TempDir()
			nested := filepath.Join(root, "src", "pkg", "sub")
			if err := os.MkdirAll(nested, 0o755); err != nil {
				t.Fatal(err)
			}
			markerPath := filepath.Join(root, marker)
			if marker == ".git" {
				if err := os.MkdirAll(markerPath, 0o755); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.WriteFile(markerPath, []byte("test"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			got := FindWorkspaceRoot(nested)
			if filepath.Clean(got) != filepath.Clean(root) {
				t.Fatalf("FindWorkspaceRoot(%q) = %q, want %q", nested, got, root)
			}
		})
	}
}

func TestParseGodeURL(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "Cargo.toml"), []byte("[package]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	srcDir := filepath.Join(root, "src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mainRS := filepath.Join(srcDir, "main.rs")
	if err := os.WriteFile(mainRS, []byte("fn main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Standard gode://file/path:line:col
	raw := "gode://file" + filepath.ToSlash(mainRS) + ":42:10"
	dir, file, line, col, ok := ParseGodeURL(raw)
	if !ok {
		t.Fatalf("ParseGodeURL(%q) returned ok=false", raw)
	}
	if filepath.Clean(dir) != filepath.Clean(root) || filepath.Clean(file) != filepath.Clean(mainRS) || line != 42 || col != 10 {
		t.Fatalf("ParseGodeURL(%q) = (%q, %q, %d, %d), want (%q, %q, 42, 10)", raw, dir, file, line, col, root, mainRS)
	}

	// gode://file/path:line (col defaults to 1)
	rawLineOnly := "gode://file" + filepath.ToSlash(mainRS) + ":18"
	_, _, line, col, ok = ParseGodeURL(rawLineOnly)
	if !ok || line != 18 || col != 1 {
		t.Fatalf("ParseGodeURL(%q) line/col = (%d, %d, %v), want (18, 1, true)", rawLineOnly, line, col, ok)
	}

	// Query form gode://open?file=...&line=7&col=3
	rawQuery := "gode://open?file=" + filepath.ToSlash(mainRS) + "&line=7&col=3"
	dir, file, line, col, ok = ParseGodeURL(rawQuery)
	if !ok || filepath.Clean(dir) != filepath.Clean(root) || filepath.Clean(file) != filepath.Clean(mainRS) || line != 7 || col != 3 {
		t.Fatalf("ParseGodeURL(%q) = (%q, %q, %d, %d, %v)", rawQuery, dir, file, line, col, ok)
	}

	// Directory URL
	rawDir := "gode://file" + filepath.ToSlash(root)
	dir, file, line, col, ok = ParseGodeURL(rawDir)
	if !ok || filepath.Clean(dir) != filepath.Clean(root) || file != "" || line != 0 || col != 0 {
		t.Fatalf("ParseGodeURL(%q) = (%q, %q, %d, %d, %v)", rawDir, dir, file, line, col, ok)
	}

	// Non-gode URL returns ok=false
	if _, _, _, _, ok := ParseGodeURL("https://example.com/foo.go"); ok {
		t.Fatalf("expected non-gode URL to return ok=false")
	}

	// Also verify resolveCLIArg integrates ParseGodeURL
	rDir, rFile, rLine, rCol := resolveCLIArg(raw)
	if filepath.Clean(rDir) != filepath.Clean(root) || filepath.Clean(rFile) != filepath.Clean(mainRS) || rLine != 42 || rCol != 10 {
		t.Fatalf("resolveCLIArg(%q) = (%q, %q, %d, %d)", raw, rDir, rFile, rLine, rCol)
	}
}

func TestParseCLIArgsDiffNewWindowAndInstallCLI(t *testing.T) {
	// --diff with 2 files
	parsed, err := ParseCLIArgs([]string{"--diff", "a.go", "b.go"})
	if err != nil {
		t.Fatalf("ParseCLIArgs(--diff): %v", err)
	}
	if !parsed.DiffMode || parsed.DiffFileA != "a.go" || parsed.DiffFileB != "b.go" {
		t.Fatalf("unexpected diff parse: %+v", parsed)
	}

	// --diff with <2 files errors
	if _, err := ParseCLIArgs([]string{"--diff", "only-one.go"}); err == nil {
		t.Fatalf("expected error for --diff with only 1 arg")
	}

	// -n / --new-window
	for _, flagName := range []string{"-n", "--new-window"} {
		parsed, err := ParseCLIArgs([]string{flagName, "/tmp/demo"})
		if err != nil || !parsed.NewWindow || parsed.Target != "/tmp/demo" {
			t.Fatalf("ParseCLIArgs(%q) = (%+v, %v)", flagName, parsed, err)
		}
	}

	// --install-cli
	parsed, err = ParseCLIArgs([]string{"--install-cli"})
	if err != nil || !parsed.InstallCLI {
		t.Fatalf("ParseCLIArgs(--install-cli) = (%+v, %v)", parsed, err)
	}
}

func TestInstallCLIToSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink test runs on Unix")
	}
	binDir := t.TempDir()
	fakeExe := filepath.Join(t.TempDir(), "Gode.app", "Contents", "MacOS", "gode")
	if err := os.MkdirAll(filepath.Dir(fakeExe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fakeExe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	target := filepath.Join(binDir, "gode")
	got, err := installCLITo(fakeExe, []string{target})
	if err != nil {
		t.Fatalf("installCLITo: %v", err)
	}
	if got != target {
		t.Fatalf("installed path = %q, want %q", got, target)
	}
	linkDst, err := os.Readlink(target)
	if err != nil || linkDst != fakeExe {
		t.Fatalf("Readlink = (%q, %v), want %q", linkDst, err, fakeExe)
	}
	// Re-installing over existing symlink should be idempotent.
	if got2, err := installCLITo(fakeExe, []string{target}); err != nil || got2 != target {
		t.Fatalf("re-installCLITo = (%q, %v)", got2, err)
	}
}
