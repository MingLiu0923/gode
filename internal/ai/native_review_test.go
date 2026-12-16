package ai

import (
	"encoding/json"
	"os"
	"testing"

	"gode/internal/engine"
)

func TestNativeReviewSourceBothTransports(t *testing.T) {
	req := TurnRequest{PrimaryRoot: t.TempDir(), reviewSource: "provider-instance"}
	for _, gateway := range []string{"http://127.0.0.1:64345/mcp", ""} {
		path, err := writeTempMCPConfig("gode", req, gateway, "token")
		if err != nil {
			t.Fatal(err)
		}
		defer os.Remove(path)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var config struct {
			MCPServers map[string]struct{ Headers, Env map[string]string }
		}
		if err := json.Unmarshal(raw, &config); err != nil {
			t.Fatal(err)
		}
		cli := config.MCPServers["gode"]
		primary, _, fallback := buildACPMCPServerCandidates("gode", req, gateway, "token")
		find := func(entry any, key string) string {
			for _, item := range entry.([]map[string]string) {
				if item["name"] == key {
					return item["value"]
				}
			}
			return ""
		}
		if gateway != "" {
			if cli.Headers[engine.ReviewSourceHeader] != req.reviewSource || find(primary[0]["headers"], engine.ReviewSourceHeader) != req.reviewSource {
				t.Fatal("HTTP review source lost")
			}
		} else if cli.Env[engine.ReviewSourceEnv] != req.reviewSource {
			t.Fatal("stdio review source lost")
		}
		if find(fallback[0]["env"], engine.ReviewSourceEnv) != req.reviewSource {
			t.Fatal("ACP fallback lost source")
		}
	}
}

func TestNativeReviewWarmACPConcurrentChats(t *testing.T) {
	root := t.TempDir()
	eng, err := engine.New(root, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	m := NewManager(eng, NewSessionStore(t.TempDir()), nil)
	defer m.Close()
	b := &ACPBackend{Info: DiscoveredACP{ID: "acp:review", Name: "ACP", Path: os.Args[0], Args: []string{"-test.run=^TestHelperACPServer$"}, Env: map[string]string{"GO_WANT_ACP_HELPER": "1"}}, Broker: m.Broker()}
	m.RegisterBackend(b)
	if err := b.ProbeCapabilities(t.Context(), root); err != nil {
		t.Fatal(err)
	}
	warm := b.warmProc.reviewSource
	var chats []*Session
	var sources []string
	for i := 0; i < 2; i++ {
		s := NewDraftSession(root, b.ID(), BackendACP, "gemini-3-pro", ModeAgent, ApprovalReview)
		m.PutSession(s)
		chats = append(chats, s)
		if err := m.SendPrompt(s, b.ID(), "inspect project", nil, false); err != nil {
			t.Fatal(err)
		}
		pendingCommand(t, m.Broker(), s.ID)
		b.mu.Lock()
		source := b.procs[s.ID].reviewSource
		b.mu.Unlock()
		sources = append(sources, source)
	}
	if warm == "" || warm != sources[0] || sources[0] == sources[1] {
		t.Fatal("MCP source does not identify its provider process")
	}
	// The first edit arrives while the second session owns the foreground.
	for i, path := range []string{"a.txt", "b.txt"} {
		if _, err := eng.CreateWorkspaceFile(engine.WithReviewSource(t.Context(), sources[i]), path, "hello"); err != nil {
			t.Fatal(err)
		}
		if got := eng.AgentEditedReviewsForSession(chats[i].ID); len(got) != 1 || got[0].RelPath != path {
			t.Fatalf("misdirected review %s: %+v", path, got)
		}
	}
	for _, s := range chats {
		if !m.ResolveApproval(s.ID, DecisionDeny) {
			t.Fatal("missing pending request")
		}
		waitForInteractiveChat(t, m, s)
	}
}
