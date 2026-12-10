package ai

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestScheduledMCPArgsForCLIBackends(t *testing.T) {
	for _, strict := range []bool{false, true} {
		want := []string{"--mcp", "/test/worktree"}
		if strict {
			want = []string{"--mcp", "--require-attach", "/test/worktree"}
		}
		servers := buildACPMCPServers("/bin/gode", "/test/worktree", strict)
		if len(servers) != 1 || !slices.Equal(servers[0]["args"].([]string), want) {
			t.Fatalf("ACP server args: %v", servers)
		}
		path, err := writeTempMCPConfig("/bin/gode", "/test/worktree", strict)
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
		if !slices.Equal(cfg.MCPServers["gode"].Args, want) {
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
