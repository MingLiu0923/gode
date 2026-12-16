package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"gode/internal/engine"
)

type headerRoundTripper struct {
	base    http.RoundTripper
	headers map[string]string
}

func (h headerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	cp := req.Clone(req.Context())
	for k, v := range h.headers {
		cp.Header.Set(k, v)
	}
	base := h.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(cp)
}

func TestGatewayMultiWindowAutoRoutingStreamableHTTPAndSSE(t *testing.T) {
	wsA := filepath.Join(t.TempDir(), "alpha")
	wsB := filepath.Join(t.TempDir(), "beta")
	if err := os.MkdirAll(filepath.Join(wsA, "beta"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wsB, 0o755); err != nil {
		t.Fatal(err)
	}
	fileA := filepath.Join(wsA, "alpha.go")
	nestedInA := filepath.Join(wsA, "beta", "nested.go")
	fileB := filepath.Join(wsB, "beta.go")
	if err := os.WriteFile(fileA, []byte("package alpha\nfunc Alpha() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nestedInA, []byte("package nested\nfunc FromAlphaNestedBeta() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("package beta\nfunc Beta() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	engA, err := engine.New(wsA, "gui")
	if err != nil {
		t.Fatalf("engine A: %v", err)
	}
	t.Cleanup(func() { _ = engA.Close() })
	engB, err := engine.New(wsB, "gui")
	if err != nil {
		t.Fatalf("engine B: %v", err)
	}
	t.Cleanup(func() { _ = engB.Close() })

	reg := NewWindowRegistry()
	reg.Register(engA)
	reg.Register(engB)
	reg.MarkFocused(engA)

	gw, err := StartGateway(reg, 0)
	if err != nil {
		t.Fatalf("StartGateway: %v", err)
	}
	t.Cleanup(func() { _ = gw.Close() })

	// 1. Verify /health reports both windows and never leaks internalToken.
	resp, err := http.Get("http://" + gw.listener.Addr().String() + "/health")
	if err != nil {
		t.Fatalf("GET /health: %v", err)
	}
	defer resp.Body.Close()
	var health map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&health); err != nil {
		t.Fatalf("decode /health: %v", err)
	}
	if health["ok"] != true || int(health["window_count"].(float64)) != 2 {
		t.Fatalf("unexpected /health payload: %+v", health)
	}
	// /health must reject non-localhost Host headers (DNS rebinding protection).
	badReq, err := http.NewRequest(http.MethodGet, "http://"+gw.listener.Addr().String()+"/health", nil)
	if err != nil {
		t.Fatal(err)
	}
	badReq.Host = "evil.example:64345"
	badResp, err := http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatalf("GET /health bad host: %v", err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for non-localhost Host header, got %d", badResp.StatusCode)
	}

	// 2. Connect via modern Streamable HTTP (/mcp) and test multi-window routing.
	ctx := context.Background()
	cli := mcp.NewClient(&mcp.Implementation{Name: "test-http-client", Version: "1.0.0"}, nil)
	sess, err := cli.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: gw.URL()}, nil)
	if err != nil {
		t.Fatalf("StreamableClientTransport connect: %v", err)
	}
	defer sess.Close()

	// workspace_windows lists both open windows with alpha focused.
	winRes, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: "workspace_windows"})
	if err != nil || winRes.IsError {
		t.Fatalf("workspace_windows failed: err=%v res=%+v", err, winRes)
	}
	winTxt := textFromResult(winRes)
	if !strings.Contains(winTxt, filepath.Base(wsA)) || !strings.Contains(winTxt, filepath.Base(wsB)) {
		t.Fatalf("workspace_windows missing open projects: %s", winTxt)
	}

	// Relative path resolves to currently focused window (alpha).
	readA, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "editor_read",
		Arguments: map[string]any{"path": "alpha.go"},
	})
	if err != nil || readA.IsError || !strings.Contains(textFromResult(readA), "func Alpha()") {
		t.Fatalf("expected relative editor_read to route to focused alpha: err=%v out=%s", err, textFromResult(readA))
	}

	// Relative path whose first segment happens to match another open window's name ("beta/nested.go")
	// MUST stay on focused alpha instead of misrouting to window beta!
	readNested, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "editor_read",
		Arguments: map[string]any{"path": "beta/nested.go"},
	})
	if err != nil || readNested.IsError || !strings.Contains(textFromResult(readNested), "FromAlphaNestedBeta") {
		t.Fatalf("relative path beta/nested.go must stay in focused alpha: err=%v out=%s", err, textFromResult(readNested))
	}

	// workspace_files with pattern="beta" must search inside focused alpha, NOT jump to window beta!
	filesRes, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "workspace_files",
		Arguments: map[string]any{"pattern": "beta"},
	})
	if err != nil || filesRes.IsError || !strings.Contains(textFromResult(filesRes), "nested.go") || strings.Contains(textFromResult(filesRes), "beta.go") {
		t.Fatalf("workspace_files(pattern=beta) must stay on focused alpha: err=%v out=%s", err, textFromResult(filesRes))
	}

	// Absolute path inside beta auto-routes to beta even while alpha is focused!
	readBByAbs, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "editor_read",
		Arguments: map[string]any{"path": fileB},
	})
	if err != nil || readBByAbs.IsError || !strings.Contains(textFromResult(readBByAbs), "func Beta()") {
		t.Fatalf("expected absolute path to auto-route to beta: err=%v out=%s", err, textFromResult(readBByAbs))
	}

	// Switching focus to beta makes relative calls follow beta automatically.
	reg.MarkFocused(engB)
	readB, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "editor_read",
		Arguments: map[string]any{"path": "beta.go"},
	})
	if err != nil || readB.IsError || !strings.Contains(textFromResult(readB), "func Beta()") {
		t.Fatalf("expected relative call to follow newly focused beta: err=%v out=%s", err, textFromResult(readB))
	}

	// workspace_select pins this session to alpha even while beta stays focused.
	selRes, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "workspace_select",
		Arguments: map[string]any{"workspace": wsA},
	})
	if err != nil || selRes.IsError {
		t.Fatalf("workspace_select(alpha): err=%v out=%s", err, textFromResult(selRes))
	}
	readPinnedA, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "editor_read",
		Arguments: map[string]any{"path": "alpha.go"},
	})
	if err != nil || readPinnedA.IsError || !strings.Contains(textFromResult(readPinnedA), "func Alpha()") {
		t.Fatalf("expected pinned session to route to alpha: err=%v out=%s", err, textFromResult(readPinnedA))
	}

	// workspace_select("auto") unpins and resumes following focused beta.
	if _, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "workspace_select",
		Arguments: map[string]any{"workspace": "auto"},
	}); err != nil {
		t.Fatalf("workspace_select(auto): %v", err)
	}
	readAutoB, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "editor_read",
		Arguments: map[string]any{"path": "beta.go"},
	})
	if err != nil || readAutoB.IsError || !strings.Contains(textFromResult(readAutoB), "func Beta()") {
		t.Fatalf("expected auto mode to resume routing to focused beta: err=%v out=%s", err, textFromResult(readAutoB))
	}

	// 3. Connect via legacy SSE (/sse) transport (IDEA-compatible) and verify it works too.
	sseCli := mcp.NewClient(&mcp.Implementation{Name: "test-sse-client", Version: "1.0.0"}, nil)
	sseSess, err := sseCli.Connect(ctx, &mcp.SSEClientTransport{Endpoint: gw.SSEURL()}, nil)
	if err != nil {
		t.Fatalf("SSEClientTransport connect: %v", err)
	}
	defer sseSess.Close()

	sseWinRes, err := sseSess.CallTool(ctx, &mcp.CallToolParams{Name: "workspace_windows"})
	if err != nil || sseWinRes.IsError || !strings.Contains(textFromResult(sseWinRes), filepath.Base(wsB)) {
		t.Fatalf("SSE workspace_windows failed: err=%v out=%s", err, textFromResult(sseWinRes))
	}
}

func TestGatewayInternalTokenIsolationAndSourceAudit(t *testing.T) {
	ws := t.TempDir()
	filePath := filepath.Join(ws, "main.go")
	if err := os.WriteFile(filePath, []byte("package main\nfunc main() { println(\"old\") }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	eng, err := engine.New(ws, "gui")
	if err != nil {
		t.Fatalf("engine: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	// External Passenger policy = Deny (must block external writes, NEVER block internal AI sidebar!).
	eng.SetGUIAttached(true)
	eng.SetMCPPolicy("Deny", false)

	reg := NewWindowRegistry()
	reg.Register(eng)
	gw, err := StartGateway(reg, 0)
	if err != nil {
		t.Fatalf("StartGateway: %v", err)
	}
	t.Cleanup(func() { _ = gw.Close() })

	// Discovery file must never leak internalToken.
	discPath := filepath.Join(t.TempDir(), "mcp_gateway.json")
	if err := gw.PublishDiscoveryFile(discPath); err != nil {
		t.Fatalf("PublishDiscoveryFile: %v", err)
	}
	discRaw, err := os.ReadFile(discPath)
	if err != nil {
		t.Fatalf("read discovery: %v", err)
	}
	if strings.Contains(string(discRaw), gw.InternalToken()) {
		t.Fatalf("discovery file leaked InternalToken!")
	}

	ctx := context.Background()

	// 1. External client calling mutating editor_edit MUST be denied by MCPMode=Deny.
	extCli := mcp.NewClient(&mcp.Implementation{Name: "ext", Version: "1.0.0"}, nil)
	extSess, err := extCli.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: gw.URL()}, nil)
	if err != nil {
		t.Fatalf("external connect: %v", err)
	}
	defer extSess.Close()

	extEdit, err := extSess.CallTool(ctx, &mcp.CallToolParams{
		Name: "editor_edit",
		Arguments: map[string]any{
			"path":     "main.go",
			"old_text": "old",
			"new_text": "hacked",
		},
	})
	if err != nil {
		t.Fatalf("external CallTool transport error: %v", err)
	}
	if !extEdit.IsError {
		t.Fatalf("expected external editor_edit to be denied under MCPMode=Deny, got %s", textFromResult(extEdit))
	}

	// 2. Forged token client MUST still be treated as external and denied.
	badHTTP := &http.Client{Transport: headerRoundTripper{
		headers: map[string]string{
			HeaderInternalToken: "wrong-token",
			HeaderCallerSource:  "builtin-claude",
		},
	}}
	badCli := mcp.NewClient(&mcp.Implementation{Name: "forged", Version: "1.0.0"}, nil)
	badSess, err := badCli.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   gw.URL(),
		HTTPClient: badHTTP,
	}, nil)
	if err != nil {
		t.Fatalf("forged connect: %v", err)
	}
	defer badSess.Close()
	badEdit, err := badSess.CallTool(ctx, &mcp.CallToolParams{
		Name: "editor_edit",
		Arguments: map[string]any{
			"path":     "main.go",
			"old_text": "old",
			"new_text": "forged",
		},
	})
	if err != nil || !badEdit.IsError {
		t.Fatalf("expected forged-token editor_edit to be denied, err=%v res=%+v", err, badEdit)
	}

	first := eng.BeginCheckpointTurn("chat-a", "", "provider")
	eng.BindReviewSource(first, "source-a")
	second := eng.BeginCheckpointTurn("chat-b", "", "other provider")
	defer eng.EndCheckpointTurn(first)
	defer eng.EndCheckpointTurn(second)

	// 3. Authenticated internal AI sidebar caller succeeds even under external MCPMode=Deny!
	intHTTP := &http.Client{Transport: headerRoundTripper{
		headers: map[string]string{
			HeaderInternalToken:       gw.InternalToken(),
			engine.ReviewSourceHeader: "source-a",
			HeaderCallerSource:        "builtin-claude",
		},
	}}
	intCli := mcp.NewClient(&mcp.Implementation{Name: "builtin-claude", Version: "1.0.0"}, nil)
	intSess, err := intCli.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   gw.URL() + "?workspace=" + ws,
		HTTPClient: intHTTP,
	}, nil)
	if err != nil {
		t.Fatalf("internal connect: %v", err)
	}
	defer intSess.Close()

	intEdit, err := intSess.CallTool(ctx, &mcp.CallToolParams{
		Name: "editor_edit",
		Arguments: map[string]any{
			"path":     "main.go",
			"old_text": "old",
			"new_text": "updated",
		},
	})
	if err != nil || intEdit.IsError {
		t.Fatalf("expected authenticated internal editor_edit to succeed under external Deny: err=%v out=%s", err, textFromResult(intEdit))
	}

	if len(eng.AgentEditedReviewsForSession("chat-a")) != 1 || len(eng.AgentEditedReviewsForSession("chat-b")) != 0 {
		t.Fatal("HTTP edit followed the last active chat")
	}
	// Verify audit logs distinguish external denied vs builtin-claude ok!
	logs := eng.MCPActivity()
	var sawExtDenied, sawBuiltinOK bool
	for _, rec := range logs {
		if rec.Tool == "editor_edit" && rec.Source == "external" && rec.Status == "denied" {
			sawExtDenied = true
		}
		if rec.Tool == "editor_edit" && rec.Source == "builtin-claude" && rec.Status == "ok" {
			sawBuiltinOK = true
		}
	}
	if !sawExtDenied || !sawBuiltinOK {
		t.Fatalf("expected both external/denied and builtin-claude/ok in MCPActivity, got %+v", logs)
	}
}

func textFromResult(res *mcp.CallToolResult) string {
	if res == nil {
		return ""
	}
	var parts []string
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			parts = append(parts, tc.Text)
		}
	}
	return strings.Join(parts, "\n")
}
