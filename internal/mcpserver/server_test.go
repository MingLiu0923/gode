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
