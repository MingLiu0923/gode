package mcpserver_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"gode/internal/engine"
	"gode/internal/ipc"
	"gode/internal/lsp"
	"gode/internal/mcpserver"
)

func TestMCPWithGoplsAndIPCBridge(t *testing.T) {
	// Create a tiny valid Go module to exercise real gopls + IPC + MCP end-to-end.
	dir := t.TempDir()
	goMod := "module example.com/demo\n\ngo 1.22\n"
	mainGo := `package main

import "fmt"

type Greeter interface {
	Greet(name string) string
}

type EnglishGreeter struct{}

func (EnglishGreeter) Greet(name string) string {
	return "Hello, " + name
}

func main() {
	var g Greeter = EnglishGreeter{}
	fmt.Println(g.Greet("Gode"))
}
`
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(mainGo), 0o644); err != nil {
		t.Fatal(err)
	}

	eng, err := engine.New(dir, "gui")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := eng.StartLSP(ctx, lsp.GoplsConfig()); err != nil {
		if strings.Contains(err.Error(), "not found") {
			t.Skipf("skipping gopls integration test: %v", err)
		}
		t.Fatalf("StartLSP (gopls): %v", err)
	}

	// Start the Unix Socket IPC server (simulating a running GUI) and dial it.
	ipcSrv, err := ipc.Listen(dir, eng)
	if err != nil {
		t.Fatalf("ipc.Listen: %v", err)
	}
	defer ipcSrv.Close()

	ipcCli, err := ipc.Dial(dir)
	if err != nil {
		t.Fatalf("ipc.Dial: %v", err)
	}
	defer ipcCli.Close()

	// Connect an MCP client to the MCP server backed by the IPC proxy.
	srv := mcpserver.New(ipcCli)
	t1, t2 := mcp.NewInMemoryTransports()
	srvSession, err := srv.Connect(ctx, t1, nil)
	if err != nil {
		t.Fatalf("srv.Connect: %v", err)
	}
	defer srvSession.Close()

	cli := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.1.0"}, nil)
	cliSession, err := cli.Connect(ctx, t2, nil)
	if err != nil {
		t.Fatalf("cli.Connect: %v", err)
	}
	defer cliSession.Close()

	callTool := func(name string, args map[string]any) string {
		t.Helper()
		res, err := cliSession.CallTool(ctx, &mcp.CallToolParams{
			Name:      name,
			Arguments: args,
		})
		if err != nil {
			t.Fatalf("CallTool(%s) transport error: %v", name, err)
		}
		var out strings.Builder
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				out.WriteString(tc.Text)
			}
		}
		if res.IsError {
			t.Fatalf("CallTool(%s) returned tool error: %s", name, out.String())
		}
		return out.String()
	}

	// 1. workspace_files
	filesText := callTool("workspace_files", nil)
	if !strings.Contains(filesText, "main.go") {
		t.Fatalf("expected main.go in workspace_files, got: %s", filesText)
	}

	// 2. editor_open & editor_read
	openText := callTool("editor_open", map[string]any{"path": "main.go", "line": 16, "col": 8})
	if !strings.Contains(openText, "Opened main.go") {
		t.Fatalf("unexpected editor_open result: %s", openText)
	}
	readText := callTool("editor_read", map[string]any{"path": "main.go", "start_line": 5, "end_line": 13})
	if !strings.Contains(readText, "EnglishGreeter") {
		t.Fatalf("unexpected editor_read result: %s", readText)
	}

	// 3. lsp_symbols
	symsText := callTool("lsp_symbols", map[string]any{"path": "main.go"})
	if !strings.Contains(symsText, "Greeter") || !strings.Contains(symsText, "EnglishGreeter") {
		t.Fatalf("expected Greeter & EnglishGreeter in lsp_symbols, got: %s", symsText)
	}

	// 4. lsp_hover on `Greeter` at line 5, col 6
	hoverText := callTool("lsp_hover", map[string]any{"path": "main.go", "line": 5, "col": 6})
	if !strings.Contains(hoverText, "interface") {
		t.Fatalf("expected interface info in lsp_hover, got: %s", hoverText)
	}

	// 5. lsp_implementations on `Greeter` at line 5, col 6 -> should find EnglishGreeter
	implText := callTool("lsp_implementations", map[string]any{"path": "main.go", "line": 5, "col": 6})
	if !strings.Contains(implText, "EnglishGreeter") {
		t.Fatalf("expected EnglishGreeter in lsp_implementations, got: %s", implText)
	}

	// 6. lsp_definition on `g.Greet` at line 17, col 16 -> should jump to Greeter or EnglishGreeter
	defText := callTool("lsp_definition", map[string]any{"path": "main.go", "line": 17, "col": 16})
	if !strings.Contains(defText, "main.go") {
		t.Fatalf("expected main.go in lsp_definition, got: %s", defText)
	}

	// 6b. SmartDefinitionAtOffset on `g.Greet` at line 17, col 16 -> must jump straight to concrete EnglishGreeter.Greet (line 11), NOT the interface (line 6)!
	mainDoc, err := eng.GetOrOpenDocument("main.go")
	if err != nil {
		t.Fatalf("GetOrOpenDocument: %v", err)
	}
	greetOffset := strings.Index(mainDoc.Buffer.String(), `g.Greet("Gode")`) + 2
	smartRes, err := eng.SmartDefinitionAtOffset(ctx, mainDoc, greetOffset)
	if err != nil {
		t.Fatalf("SmartDefinitionAtOffset: %v", err)
	}
	if smartRes.Direct == nil || !smartRes.ResolvedToImpl || smartRes.Direct.Line != 11 {
		t.Fatalf("expected direct jump to concrete impl on line 11, got: %+v (direct=%+v)", smartRes, smartRes.Direct)
	}

	// 7. debug_toggle_breakpoint & debug_list_breakpoints
	bpRes := callTool("debug_toggle_breakpoint", map[string]any{"path": "main.go", "line": 12, "condition": `name == "Gode"`})
	if !strings.Contains(bpRes, "added") {
		t.Fatalf("unexpected toggle_breakpoint result: %s", bpRes)
	}
	bpsText := callTool("debug_list_breakpoints", nil)
	if !strings.Contains(bpsText, `"source": "ai"`) || !strings.Contains(bpsText, `"line": 12`) {
		t.Fatalf("expected AI breakpoint at line 12, got: %s", bpsText)
	}

	// 8. editor_edit (introduce an undefined identifier) -> verify live gopls diagnostics!
	editRes := callTool("editor_edit", map[string]any{
		"path":     "main.go",
		"old_text": `g.Greet("Gode")`,
		"new_text": `g.Greet(undefinedVar)`,
	})
	if !strings.Contains(editRes, `"modified": true`) {
		t.Fatalf("expected modified=true after editor_edit, got: %s", editRes)
	}

	// Poll briefly for gopls async publishDiagnostics notification.
	deadline := time.Now().Add(8 * time.Second)
	var diagText string
	for time.Now().Before(deadline) {
		diagText = callTool("lsp_diagnostics", map[string]any{"path": "main.go"})
		if strings.Contains(diagText, "undefinedVar") {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if !strings.Contains(diagText, "undefinedVar") {
		t.Fatalf("expected gopls diagnostic mentioning undefinedVar, got: %s", diagText)
	}

	// 9. editor_context should reflect GUI mode, active file, and breakpoint
	ctxText := callTool("editor_context", nil)
	if !strings.Contains(ctxText, `"mode": "gui"`) || !strings.Contains(ctxText, `"active_file": "main.go"`) {
		t.Fatalf("unexpected editor_context: %s", ctxText)
	}

	// 10. Phase 4 new MCP tools: workspace_search, git_status, plus live activity log recording
	searchText := callTool("workspace_search", map[string]any{"query": "EnglishGreeter", "file_mask": "*.go"})
	if !strings.Contains(searchText, "main.go") || !strings.Contains(searchText, "EnglishGreeter") {
		t.Fatalf("unexpected workspace_search result: %s", searchText)
	}
	gitText := callTool("git_status", nil)
	if !strings.Contains(gitText, `"IsRepo": false`) {
		t.Fatalf("unexpected git_status result: %s", gitText)
	}
	if logs := eng.MCPActivity(); len(logs) < 10 {
		t.Fatalf("expected MCP activity log to record calls, got %d", len(logs))
	}
}

func TestMCPDelveDebugAndGoTools(t *testing.T) {
	dir := t.TempDir()
	goMod := "module example.com/calc\n\ngo 1.22\n"
	calcGo := `package calc

func Add(a, b int) int {
	sum := a + b
	return sum
}
`
	calcTestGo := `package calc

import "testing"

func TestAdd(t *testing.T) {
	if got := Add(19, 23); got != 42 {
		t.Fatalf("got %d, want 42", got)
	}
}

func BenchmarkAdd(b *testing.B) {
	for i := 0; i < b.N; i++ {
		_ = Add(i, i+1)
	}
}
`
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "calc.go"), []byte(calcGo), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "calc_test.go"), []byte(calcTestGo), 0o644); err != nil {
		t.Fatal(err)
	}

	eng, err := engine.New(dir, "gui")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Close()

	ipcSrv, err := ipc.Listen(dir, eng)
	if err != nil {
		t.Fatalf("ipc.Listen: %v", err)
	}
	defer ipcSrv.Close()

	ipcCli, err := ipc.Dial(dir)
	if err != nil {
		t.Fatalf("ipc.Dial: %v", err)
	}
	defer ipcCli.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	srv := mcpserver.New(ipcCli)
	t1, t2 := mcp.NewInMemoryTransports()
	srvSession, err := srv.Connect(ctx, t1, nil)
	if err != nil {
		t.Fatalf("srv.Connect: %v", err)
	}
	defer srvSession.Close()

	cli := mcp.NewClient(&mcp.Implementation{Name: "test-debug-client", Version: "0.1.0"}, nil)
	cliSession, err := cli.Connect(ctx, t2, nil)
	if err != nil {
		t.Fatalf("cli.Connect: %v", err)
	}
	defer cliSession.Close()

	callTool := func(name string, args map[string]any) string {
		t.Helper()
		res, err := cliSession.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("CallTool(%s) transport error: %v", name, err)
		}
		var out strings.Builder
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				out.WriteString(tc.Text)
			}
		}
		if res.IsError {
			t.Fatalf("CallTool(%s) returned tool error: %s", name, out.String())
		}
		return out.String()
	}

	// 1. go_test_run
	testOut := callTool("go_test_run", map[string]any{"package": "."})
	if !strings.Contains(testOut, `"passed": 1`) || !strings.Contains(testOut, `"TestAdd"`) {
		t.Fatalf("unexpected go_test_run output: %s", testOut)
	}

	// 2. go_profile (CPU benchmark pprof)
	profOut := callTool("go_profile", map[string]any{"kind": "cpu", "package": ".", "bench": "BenchmarkAdd", "bench_time": "200ms"})
	if !strings.Contains(profOut, `"kind": "cpu"`) {
		t.Fatalf("unexpected go_profile output: %s", profOut)
	}

	// 3. Real Delve DAP debugging via MCP + IPC!
	// Set breakpoint on line 5 (`return sum`) in calc.go
	callTool("debug_toggle_breakpoint", map[string]any{"path": "calc.go", "line": 5})

	if !hasDlvBinary() {
		t.Skip("skipping Delve DAP assertions: dlv not installed in PATH or GOPATH/bin")
	}

	// Launch `dlv dap` in test mode
	callTool("debug_launch", map[string]any{
		"mode":    "test",
		"program": ".",
		"args":    []string{"-test.run", "^TestAdd$"},
	})

	// Wait until Delve pauses on calc.go:5
	deadline := time.Now().Add(15 * time.Second)
	var dbgState string
	for time.Now().Before(deadline) {
		dbgState = callTool("debug_state", nil)
		if strings.Contains(dbgState, `"state": "paused"`) && strings.Contains(dbgState, `"current_line": 5`) {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if !strings.Contains(dbgState, `"state": "paused"`) || !strings.Contains(dbgState, `"current_line": 5`) {
		t.Fatalf("expected debugger paused at calc.go:5, got: %s", dbgState)
	}
	if !strings.Contains(dbgState, `"name": "sum"`) || !strings.Contains(dbgState, `"value": "42"`) {
		t.Fatalf("expected local variable sum=42 in debug_state, got: %s", dbgState)
	}

	// Evaluate Go expression in paused frame
	evalOut := callTool("debug_eval", map[string]any{"expression": "a + b + 1"})
	if !strings.Contains(evalOut, `"result": "43"`) {
		t.Fatalf("expected eval result 43, got: %s", evalOut)
	}

	// Continue to finish cleanly
	callTool("debug_control", map[string]any{"action": "continue"})
}

func hasDlvBinary() bool {
	if _, err := exec.LookPath("dlv"); err == nil {
		return true
	}
	if home, err := os.UserHomeDir(); err == nil {
		if _, err := os.Stat(filepath.Join(home, "go", "bin", "dlv")); err == nil {
			return true
		}
	}
	return false
}

func initGitRepoForTest(t *testing.T, dir, msg string) bool {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		return false
	}
	run := func(args ...string) error {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=GodeTest",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=GodeTest",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		return cmd.Run()
	}
	if err := run("init"); err != nil {
		return false
	}
	if err := run("config", "user.name", "GodeTest"); err != nil {
		return false
	}
	if err := run("config", "user.email", "test@example.com"); err != nil {
		return false
	}
	if err := run("add", "."); err != nil {
		return false
	}
	if err := run("commit", "-m", msg); err != nil {
		return false
	}
	return true
}

func TestMCPMultiRootWorkspaceAndIPCBridge(t *testing.T) {
	base := t.TempDir()
	alphaDir := filepath.Join(base, "alpha")
	betaDir := filepath.Join(base, "beta")

	write := func(abs, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write(filepath.Join(alphaDir, "go.mod"), "module example.com/alpha\n\ngo 1.22\n")
	write(filepath.Join(alphaDir, "alpha.go"), "package alpha\n\n// MULTI_TOKEN alpha\nfunc Add(a, b int) int { return a + b }\n")
	write(filepath.Join(alphaDir, "alpha_test.go"), "package alpha\n\nimport \"testing\"\n\nfunc TestAlphaAdd(t *testing.T) {\n\tif Add(2, 3) != 5 { t.Fatal(\"bad\") }\n}\n")

	write(filepath.Join(betaDir, "go.mod"), "module example.com/beta\n\ngo 1.22\n")
	write(filepath.Join(betaDir, "beta.go"), "package beta\n\n// MULTI_TOKEN beta\nfunc Mul(a, b int) int {\n\treturn a * b\n}\n\nfunc Double(x int) int {\n\treturn Mul(x, 2)\n}\n")
	write(filepath.Join(betaDir, "beta_test.go"), "package beta\n\nimport \"testing\"\n\nfunc TestBetaMul(t *testing.T) {\n\tif Mul(6, 7) != 42 { t.Fatal(\"bad\") }\n}\n")

	hasGit := initGitRepoForTest(t, alphaDir, "init alpha") && initGitRepoForTest(t, betaDir, "init beta")

	eng, err := engine.New(alphaDir, "gui")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Close()

	if _, added, err := eng.AddWorkspaceRoot(betaDir); err != nil || !added {
		t.Fatalf("AddWorkspaceRoot(beta): added=%v err=%v", added, err)
	}
	eng.ConfigureLSPs([]lsp.ServerConfig{lsp.GoplsConfig()})
	eng.SetAutoStartLSP(true)

	ipcSrv, err := ipc.Listen(alphaDir, eng)
	if err != nil {
		t.Fatalf("ipc.Listen: %v", err)
	}
	defer ipcSrv.Close()

	ipcCli, err := ipc.Dial(alphaDir)
	if err != nil {
		t.Fatalf("ipc.Dial: %v", err)
	}
	defer ipcCli.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	srv := mcpserver.New(ipcCli)
	t1, t2 := mcp.NewInMemoryTransports()
	srvSession, err := srv.Connect(ctx, t1, nil)
	if err != nil {
		t.Fatalf("srv.Connect: %v", err)
	}
	defer srvSession.Close()

	cli := mcp.NewClient(&mcp.Implementation{Name: "multiroot-client", Version: "0.1.0"}, nil)
	cliSession, err := cli.Connect(ctx, t2, nil)
	if err != nil {
		t.Fatalf("cli.Connect: %v", err)
	}
	defer cliSession.Close()

	callRaw := func(name string, args map[string]any) (*mcp.CallToolResult, string) {
		t.Helper()
		res, err := cliSession.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("CallTool(%s) transport error: %v", name, err)
		}
		var out strings.Builder
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				out.WriteString(tc.Text)
			}
		}
		return res, out.String()
	}
	callTool := func(name string, args map[string]any) string {
		t.Helper()
		res, out := callRaw(name, args)
		if res.IsError {
			t.Fatalf("CallTool(%s) returned tool error: %s", name, out)
		}
		return out
	}

	// 1. workspace_roots & editor_context expose both mounted projects.
	rootsOut := callTool("workspace_roots", nil)
	if !strings.Contains(rootsOut, `"multi_root": true`) || !strings.Contains(rootsOut, `"name": "alpha"`) || !strings.Contains(rootsOut, `"name": "beta"`) {
		t.Fatalf("unexpected workspace_roots output: %s", rootsOut)
	}
	ctxOut := callTool("editor_context", nil)
	if !strings.Contains(ctxOut, `"multi_root": true`) || !strings.Contains(ctxOut, `"name": "beta"`) {
		t.Fatalf("expected multi-root roots in editor_context, got: %s", ctxOut)
	}

	// 2. workspace_files lists both roots and supports root filtering + unknown root error.
	allFiles := callTool("workspace_files", nil)
	if !strings.Contains(allFiles, "alpha/alpha.go") || !strings.Contains(allFiles, "beta/beta.go") {
		t.Fatalf("workspace_files missing expected multi-root entries: %s", allFiles)
	}
	betaFiles := callTool("workspace_files", map[string]any{"root": "beta"})
	if !strings.Contains(betaFiles, "beta/beta.go") || strings.Contains(betaFiles, "alpha/alpha.go") {
		t.Fatalf("workspace_files(root=beta) mismatch: %s", betaFiles)
	}
	if res, msg := callRaw("workspace_files", map[string]any{"root": "gamma"}); !res.IsError || !strings.Contains(msg, "beta") {
		t.Fatalf("expected tool error listing available roots for unknown root, got isError=%v msg=%s", res.IsError, msg)
	}

	// 3. workspace_search spans all roots and supports root scoping.
	searchAll := callTool("workspace_search", map[string]any{"query": "MULTI_TOKEN"})
	if !strings.Contains(searchAll, "alpha/alpha.go") || !strings.Contains(searchAll, "beta/beta.go") {
		t.Fatalf("workspace_search(all) missing hits across both roots: %s", searchAll)
	}
	searchBeta := callTool("workspace_search", map[string]any{"query": "MULTI_TOKEN", "root": "beta"})
	if !strings.Contains(searchBeta, "beta/beta.go") || strings.Contains(searchBeta, "alpha/alpha.go") {
		t.Fatalf("workspace_search(root=beta) mismatch: %s", searchBeta)
	}

	// 4. editor_open, editor_read, editor_edit on secondary root beta.
	openOut := callTool("editor_open", map[string]any{"path": "beta/beta.go", "line": 4, "col": 6})
	if !strings.Contains(openOut, "Opened beta/beta.go") {
		t.Fatalf("unexpected editor_open output: %s", openOut)
	}
	readOut := callTool("editor_read", map[string]any{"path": "beta/beta.go"})
	if !strings.Contains(readOut, "func Mul") {
		t.Fatalf("unexpected editor_read output: %s", readOut)
	}
	editOut := callTool("editor_edit", map[string]any{
		"path":     "beta/beta.go",
		"old_text": "// MULTI_TOKEN beta",
		"new_text": "// MULTI_TOKEN beta edited",
		"save":     true,
	})
	if !strings.Contains(editOut, `"rel_path": "beta/beta.go"`) || !strings.Contains(editOut, `"saved": true`) {
		t.Fatalf("unexpected editor_edit output: %s", editOut)
	}

	// 5. File CRUD in secondary root returns virtual paths (not ../beta/...) and protects root dir.
	createOut := callTool("workspace_create_file", map[string]any{"path": "beta/tmp.go", "content": "package beta\n"})
	if !strings.Contains(createOut, `"created": "beta/tmp.go"`) {
		t.Fatalf("expected virtual rel path from workspace_create_file, got: %s", createOut)
	}
	renameOut := callTool("workspace_rename_path", map[string]any{"old_path": "beta/tmp.go", "new_path": "beta/tmp2.go"})
	if !strings.Contains(renameOut, `"renamed": "beta/tmp2.go"`) {
		t.Fatalf("expected virtual rel path from workspace_rename_path, got: %s", renameOut)
	}
	callTool("workspace_delete_path", map[string]any{"path": "beta/tmp2.go"})
	if res, _ := callRaw("workspace_delete_path", map[string]any{"path": "beta"}); !res.IsError {
		t.Fatalf("expected workspace_delete_path('beta') to reject deleting a workspace root")
	}

	// 6. Go toolchain (go_test_run, go_build, go_vet) works on secondary root via root arg AND package prefix.
	testExplicit := callTool("go_test_run", map[string]any{"root": "beta", "package": "."})
	if !strings.Contains(testExplicit, `"passed": 1`) || !strings.Contains(testExplicit, `"TestBetaMul"`) {
		t.Fatalf("go_test_run(root=beta) mismatch: %s", testExplicit)
	}
	testInferred := callTool("go_test_run", map[string]any{"package": "./beta/..."})
	if !strings.Contains(testInferred, `"passed": 1`) || !strings.Contains(testInferred, `"TestBetaMul"`) {
		t.Fatalf("go_test_run(package=./beta/...) mismatch: %s", testInferred)
	}
	buildBeta := callTool("go_build", map[string]any{"root": "beta", "package": "./..."})
	if !strings.Contains(buildBeta, `"ok": true`) || !strings.Contains(buildBeta, `"root": "beta"`) {
		t.Fatalf("go_build(root=beta) mismatch: %s", buildBeta)
	}
	vetBeta := callTool("go_vet", map[string]any{"package": "./beta/..."})
	if !strings.Contains(vetBeta, `"ok": true`) || !strings.Contains(vetBeta, `"root": "beta"`) {
		t.Fatalf("go_vet(package=./beta/...) mismatch: %s", vetBeta)
	}

	// 7. Multi-root Git tools (git_status all/targeted, auto-routed git_diff/git_blame/git_stage, targeted git_commit/git_log).
	if hasGit {
		statusAll := callTool("git_status", nil)
		if !strings.Contains(statusAll, `"multi_root": true`) || !strings.Contains(statusAll, `"name": "alpha"`) || !strings.Contains(statusAll, `"name": "beta"`) || !strings.Contains(statusAll, "beta.go") {
			t.Fatalf("git_status(all) mismatch: %s", statusAll)
		}
		statusBeta := callTool("git_status", map[string]any{"root": "beta"})
		if !strings.Contains(statusBeta, `"IsRepo": true`) || !strings.Contains(statusBeta, "beta.go") {
			t.Fatalf("git_status(root=beta) mismatch: %s", statusBeta)
		}
		diffBeta := callTool("git_diff", map[string]any{"path": "beta/beta.go"})
		if !strings.Contains(diffBeta, "MULTI_TOKEN beta edited") {
			t.Fatalf("git_diff(beta/beta.go) mismatch: %s", diffBeta)
		}
		blameBeta := callTool("git_blame", map[string]any{"path": "beta/beta.go"})
		if !strings.Contains(blameBeta, "GodeTest") {
			t.Fatalf("git_blame(beta/beta.go) mismatch: %s", blameBeta)
		}
		callTool("git_stage", map[string]any{"paths": []string{"beta/beta.go"}})
		callTool("git_commit", map[string]any{"root": "beta", "message": "update beta via mcp"})

		logBeta := callTool("git_log", map[string]any{"root": "beta", "limit": 5})
		if !strings.Contains(logBeta, "update beta via mcp") {
			t.Fatalf("git_log(root=beta) missing new commit: %s", logBeta)
		}
		logAlpha := callTool("git_log", map[string]any{"root": "alpha", "limit": 5})
		if strings.Contains(logAlpha, "update beta via mcp") || !strings.Contains(logAlpha, "init alpha") {
			t.Fatalf("git_log(root=alpha) unexpectedly mixed with beta commits: %s", logAlpha)
		}
	}

	// 8. Per-root gopls via MCP on attached secondary module beta (skip if gopls unavailable).
	if lsp.ResolveBinary("gopls") != "" {
		symsBeta := callTool("lsp_symbols", map[string]any{"path": "beta/beta.go"})
		if !strings.Contains(symsBeta, "Mul") || !strings.Contains(symsBeta, "Double") {
			t.Fatalf("lsp_symbols(beta/beta.go) mismatch: %s", symsBeta)
		}
		defBeta := callTool("lsp_definition", map[string]any{"path": "beta/beta.go", "line": 9, "col": 9})
		if !strings.Contains(defBeta, `"rel_path": "beta/beta.go"`) {
			t.Fatalf("lsp_definition(beta/beta.go) expected virtual rel_path 'beta/beta.go', got: %s", defBeta)
		}
	}
}
