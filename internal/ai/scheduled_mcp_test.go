package ai

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"gode/internal/engine"
	"gode/internal/ipc"
)

func TestScheduledMCPConcurrentChat(t *testing.T) {
	f := startScheduledChatFixture(t, ModeAgent)
	task := f.next(t, "scheduled")
	host := f.service.Engine
	chat := NewDraftSession(task.PrimaryRoot, f.task.BackendID, BackendOpenAICompat, "", ModeAgent, ApprovalAuto)
	if err := f.manager.SendPrompt(chat, chat.BackendID, "foreground", nil, false); err != nil {
		t.Fatal(err)
	}
	defer f.manager.Cancel(chat.ID)
	f.next(t, "foreground")
	endpoint := t.TempDir()
	server, err := ipc.Listen(endpoint, f.service)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	client, err := ipc.Dial(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err = client.CreateWorkspaceFile(ctx, "report.txt", "summary"); err != nil {
		t.Fatal(err)
	}
	if _, err = host.EditFile(ctx, engine.EditRequest{Path: "report.txt", FullFile: true, NewText: "wrong"}); err == nil {
		t.Fatal("foreground write crossed into task file")
	}
	if cps := host.ListCheckpoints(task.SessionID); len(cps) != 1 || len(cps[0].Files) != 1 {
		t.Fatalf("missing scheduled IPC edit: %+v", cps)
	}
	if cps := host.ListCheckpoints(chat.ID); len(cps) != 1 || len(cps[0].Files) != 0 {
		t.Fatalf("scheduled edit attributed to foreground: %+v", cps)
	}
	close(f.releaseChat)
	waitForInteractiveChat(t, f.manager, chat)
}

func waitForInteractiveChat(t *testing.T, manager *Manager, s *Session) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if saved, err := manager.Store().Load(s.WorkspaceRoot, s.ID); err == nil && len(saved.Messages) == 2 && saved.Messages[1].Done {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("foreground did not finish")
}

func TestScheduledMCPArgsForCLIBackends(t *testing.T) {
	const testGateway, token = "http://127.0.0.1:12345/mcp", "test-internal-token"
	for _, strict := range []bool{false, true} {
		req := TurnRequest{PrimaryRoot: "/test/worktree", requireMCPAttach: strict}
		gateway := ""
		want := []string{"--mcp", "/test/worktree"}
		if strict {
			gateway = testGateway
			req.mcpAttachRoot = "/test/dedicated-endpoint"
			want = []string{"--mcp", "--require-attach", req.mcpAttachRoot}
		}
		servers, kind, _ := buildACPMCPServerCandidates("/bin/gode", req, gateway, token)
		if kind != "stdio" || len(servers) != 1 || servers[0]["headers"] != nil || !slices.Equal(servers[0]["args"].([]string), want) {
			t.Fatalf("ACP server args: %v", servers)
		}
		path, err := writeTempMCPConfig("/bin/gode", req, gateway, token)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(path) })
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var cfg struct {
			MCPServers map[string]struct{ Args []string }
		}
		if err := json.Unmarshal(raw, &cfg); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(cfg.MCPServers["gode"].Args, want) || strings.Contains(string(raw), token) {
			t.Fatalf("Claude MCP config: %s", raw)
		}
		if got := slices.Contains(BuildClaudeArgs(TurnRequest{requireMCPAttach: strict}, path, ""), "--strict-mcp-config"); got != strict {
			t.Fatalf("strict Claude config = %v, want %v", got, strict)
		}
	}
}

func TestScheduledACPRejectsUnguardedFallbackAndWarmSession(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	b := ACPBackend{Info: DiscoveredACP{ID: "acp:test", Name: "Test", Path: os.Args[0], Args: []string{"-test.run=^TestHelperACPServer$"}, Env: map[string]string{"GO_WANT_ACP_HELPER": "1", "GODE_TEST_ACP_REJECT_MCP": "1"}}}
	b.SetGateway("http://127.0.0.1:12345/mcp", "test-token")
	defer b.Close()
	ws := t.TempDir()
	if err := b.ProbeCapabilities(ctx, ws); err != nil {
		t.Fatalf("ordinary ACP fallback must continue to work: %v", err)
	}
	_, _, err := b.ensureSessionProc(ctx, TurnRequest{SessionID: "isolated", PrimaryRoot: ws, requireMCPAttach: true})
	if err == nil || !strings.Contains(err.Error(), "MCP unsupported") {
		t.Fatalf("scheduled worktree must fail on rejected MCP: %v", err)
	}
}
