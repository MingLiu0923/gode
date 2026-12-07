package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"gode/internal/lsp"
)

// TestHelperFakeLSPServer acts as a lightweight in-process-spawnable JSON-RPC 2.0
// LSP server when invoked with GODE_FAKE_LSP_TAG set, allowing fully deterministic
// cross-platform multi-LSP routing tests without external binaries.
func TestHelperFakeLSPServer(t *testing.T) {
	tag := os.Getenv("GODE_FAKE_LSP_TAG")
	if tag == "" {
		return
	}
	reader := bufio.NewReader(os.Stdin)
	writeResp := func(id json.RawMessage, result any) {
		rawRes, _ := json.Marshal(result)
		payload, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"result":  json.RawMessage(rawRes),
		})
		fmt.Fprintf(os.Stdout, "Content-Length: %d\r\n\r\n%s", len(payload), payload)
	}

	for {
		contentLen := -1
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				os.Exit(0)
			}
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				break
			}
			if strings.HasPrefix(strings.ToLower(line), "content-length:") {
				v := strings.TrimSpace(line[len("content-length:"):])
				if n, err := strconv.Atoi(v); err == nil {
					contentLen = n
				}
			}
		}
		if contentLen <= 0 {
			continue
		}
		body := make([]byte, contentLen)
		if _, err := io.ReadFull(reader, body); err != nil {
			os.Exit(0)
		}
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(body, &msg); err != nil {
			continue
		}
		switch msg.Method {
		case "initialize":
			writeResp(msg.ID, map[string]any{
				"capabilities": map[string]any{
					"hoverProvider":           true,
					"workspaceSymbolProvider": true,
				},
			})
		case "textDocument/hover":
			writeResp(msg.ID, map[string]any{
				"contents": map[string]any{
					"kind":  "plaintext",
					"value": "hover-from-" + tag,
				},
			})
		case "workspace/symbol":
			writeResp(msg.ID, []map[string]any{
				{
					"name": "Sym_" + tag,
					"kind": 12,
					"location": map[string]any{
						"uri": lsp.PathToURI(filepath.Join(os.TempDir(), tag+".src")),
						"range": map[string]any{
							"start": map[string]any{"line": 0, "character": 0},
							"end":   map[string]any{"line": 0, "character": 4},
						},
					},
				},
			})
		case "exit":
			os.Exit(0)
		default:
			if len(msg.ID) > 0 {
				writeResp(msg.ID, nil)
			}
		}
	}
}

func fakeLSPConfig(t *testing.T, key, name string, langIDs, exts []string) lsp.ServerConfig {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	// Wrap test binary with a small shell/wrapper script? Better: use env via a tiny
	// generated helper script on unix or direct flag? Wait: go test accepts -test.run,
	// and we can pass the tag via -test.benchtime or better: check os.Args!
	// Even simpler: pass tag as an extra arg after --? Go's testing flags stop at non-flag
	// args if not parsed, so pass it via env-free wrapper? Actually let's check:
	// we can put the tag in a tiny POSIX script or read it from os.Args in TestHelperFakeLSPServer.
	_ = exe
	return lsp.ServerConfig{
		Name:        name,
		Command:     exe,
		Args:        []string{"-test.run=^TestHelperFakeLSPServer$"},
		LanguageID:  key,
		LanguageIDs: langIDs,
		Extensions:  exts,
	}
}

func TestMultiLanguageLSPRoutingAndAggregation(t *testing.T) {
	ws := t.TempDir()
	tsFile := filepath.Join(ws, "app.tsx")
	pyFile := filepath.Join(ws, "worker.py")
	javaFile := filepath.Join(ws, "Main.java")
	zigFile := filepath.Join(ws, "build.zig")
	_ = os.WriteFile(tsFile, []byte("export const x: number = 1\n"), 0o644)
	_ = os.WriteFile(pyFile, []byte("def run():\n    return 1\n"), 0o644)
	_ = os.WriteFile(javaFile, []byte("class Main {}\n"), 0o644)
	_ = os.WriteFile(zigFile, []byte("const std = @import(\"std\");\n"), 0o644)

	eng, err := New(ws, "headless")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer eng.Close()

	startFake := func(key, name string, langIDs, exts []string) {
		t.Helper()
		t.Setenv("GODE_FAKE_LSP_TAG", key)
		cfg := fakeLSPConfig(t, key, name, langIDs, exts)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := eng.StartLSP(ctx, cfg); err != nil {
			t.Fatalf("StartLSP(%s): %v", key, err)
		}
	}

	startFake("typescript", "vtsls", []string{"typescript", "typescriptreact", "javascript", "javascriptreact"}, []string{".ts", ".tsx", ".js", ".jsx"})
	startFake("python", "pyright", []string{"python"}, []string{".py"})
	startFake("java", "jdtls", []string{"java"}, []string{".java"})
	startFake("zig", "zls", []string{"zig"}, []string{".zig"})
	t.Setenv("GODE_FAKE_LSP_TAG", "")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Verify each language routes to its dedicated LSP server!
	cases := []struct {
		file     string
		wantText string
		langID   string
		wantName string
	}{
		{tsFile, "hover-from-typescript", "typescriptreact", "vtsls"},
		{pyFile, "hover-from-python", "python", "pyright"},
		{javaFile, "hover-from-java", "java", "jdtls"},
		{zigFile, "hover-from-zig", "zig", "zls"},
	}
	for _, tc := range cases {
		h, err := eng.Hover(ctx, tc.file, 1, 1)
		if err != nil {
			t.Fatalf("Hover(%s): %v", tc.file, err)
		}
		if h == nil || h.Text != tc.wantText {
			t.Fatalf("Hover(%s) = %+v, want %q", tc.file, h, tc.wantText)
		}
		name, status := eng.LSPStatusForLanguage(tc.langID)
		if name != tc.wantName || status != "ready" {
			t.Fatalf("LSPStatusForLanguage(%q) = (%q, %q), want (%q, ready)", tc.langID, name, status, tc.wantName)
		}
	}

	// Verify WorkspaceSymbols aggregates results across all 4 active LSP servers!
	syms, err := eng.WorkspaceSymbols(ctx, "Sym")
	if err != nil {
		t.Fatalf("WorkspaceSymbols: %v", err)
	}
	gotNames := map[string]bool{}
	for _, s := range syms {
		gotNames[s.Name] = true
	}
	for _, want := range []string{"Sym_typescript", "Sym_python", "Sym_java", "Sym_zig"} {
		if !gotNames[want] {
			t.Fatalf("expected aggregated workspace symbol %q in %+v", want, syms)
		}
	}

	// Verify ConfigureLSPs hot-reload cleanly closes removed servers.
	eng.ConfigureLSPs([]lsp.ServerConfig{
		fakeLSPConfig(t, "typescript", "vtsls", []string{"typescript", "typescriptreact"}, []string{".ts", ".tsx"}),
	})
	if _, err := eng.Hover(ctx, pyFile, 1, 1); err == nil {
		t.Fatalf("expected python hover to fail after removing python server from router")
	}
}
