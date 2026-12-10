package mcpserver

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFourClientInstallDetectUpdateAndUninstall(t *testing.T) {
	home := t.TempDir()
	const targetURL = "http://127.0.0.1:64345/mcp"

	// Pre-populate realistic existing user configs across all 4 clients.
	claudePath := filepath.Join(home, ".claude.json")
	if err := os.WriteFile(claudePath, []byte(`{
  "numStartups": 42,
  "mcpServers": {
    "idea": { "type": "sse", "url": "http://127.0.0.1:64342/sse" },
    "gode": { "command": "/old/path/gode", "args": ["--mcp", "/some/single/project"] }
  }
}`), 0o644); err != nil {
		t.Fatal(err)
	}

	codexDir := filepath.Join(home, ".codex")
	if err := os.MkdirAll(codexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	codexPath := filepath.Join(codexDir, "config.toml")
	origCodex := `# User Codex Config
model = "gpt-5"

[mcp_servers.gendo]
url = "https://gendo.chowbus.com/mcp"

[mcp_servers.chowbus]
command = "chowbus"
args = ["mcp"]
`
	if err := os.WriteFile(codexPath, []byte(origCodex), 0o644); err != nil {
		t.Fatal(err)
	}

	// Cursor exists with a 0-byte empty mcp.json (mirrors real empty files).
	cursorDir := filepath.Join(home, ".cursor")
	if err := os.MkdirAll(cursorDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cursorDir, "mcp.json"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	// Legacy Antigravity desktop dir exists alongside modern ~/.gemini/config.
	agyLegacyDir := filepath.Join(home, ".gemini", "antigravity")
	if err := os.MkdirAll(agyLegacyDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Initial detection: Claude has stale stdio config; Codex/Cursor/Antigravity unregistered.
	before := DetectMCPClients(home, targetURL)
	if len(before) != 4 {
		t.Fatalf("expected 4 clients, got %d", len(before))
	}
	byID := func(list []ClientStatus) map[string]ClientStatus {
		m := make(map[string]ClientStatus, len(list))
		for _, s := range list {
			m[s.ID] = s
		}
		return m
	}
	bMap := byID(before)
	if !bMap["claude"].Registered || bMap["claude"].MatchesCurrent {
		t.Fatalf("expected claude stale stdio config (Registered=true, MatchesCurrent=false), got %+v", bMap["claude"])
	}
	for _, id := range []string{"codex", "cursor", "antigravity"} {
		if bMap[id].Registered || bMap[id].MatchesCurrent {
			t.Fatalf("expected %s unregistered initially, got %+v", id, bMap[id])
		}
	}

	// 2. Install all 4 clients.
	for _, id := range []string{"claude", "codex", "cursor", "antigravity"} {
		if _, err := InstallMCPClient(home, id, targetURL); err != nil {
			t.Fatalf("InstallMCPClient(%s): %v", id, err)
		}
	}

	after := byID(DetectMCPClients(home, targetURL))
	for _, id := range []string{"claude", "codex", "cursor", "antigravity"} {
		if !after[id].Registered || !after[id].MatchesCurrent {
			t.Fatalf("expected %s registered & matching %s, got %+v", id, targetURL, after[id])
		}
	}

	// Verify ~/.claude.json preserved numStartups & idea while upgrading gode to HTTP.
	claudeData, _ := os.ReadFile(claudePath)
	var claudeObj map[string]any
	if err := json.Unmarshal(claudeData, &claudeObj); err != nil {
		t.Fatalf("parse claude.json: %v", err)
	}
	if int(claudeObj["numStartups"].(float64)) != 42 {
		t.Fatalf("claude.json lost numStartups: %+v", claudeObj)
	}
	claudeServers := claudeObj["mcpServers"].(map[string]any)
	if _, ok := claudeServers["idea"]; !ok {
		t.Fatalf("claude.json lost sibling server 'idea'")
	}
	godeClaude := claudeServers["gode"].(map[string]any)
	if godeClaude["type"] != "http" || godeClaude["url"] != targetURL {
		t.Fatalf("unexpected claude gode entry: %+v", godeClaude)
	}

	// Verify ~/.codex/config.toml preserved comments & sibling servers and appended [mcp_servers.gode].
	codexData, _ := os.ReadFile(codexPath)
	codexStr := string(codexData)
	for _, keep := range []string{"# User Codex Config", `model = "gpt-5"`, "[mcp_servers.gendo]", "[mcp_servers.chowbus]", "[mcp_servers.gode]", targetURL} {
		if !strings.Contains(codexStr, keep) {
			t.Fatalf("codex config.toml missing %q:\n%s", keep, codexStr)
		}
	}
	// Re-installing Codex is idempotent (no duplicate [mcp_servers.gode] blocks).
	if _, err := InstallMCPClient(home, "codex", targetURL); err != nil {
		t.Fatalf("idempotent codex install: %v", err)
	}
	codexData2, _ := os.ReadFile(codexPath)
	if strings.Count(string(codexData2), "[mcp_servers.gode]") != 1 {
		t.Fatalf("expected exactly one [mcp_servers.gode] table, got:\n%s", string(codexData2))
	}

	// Verify Antigravity wrote both modern ~/.gemini/config/mcp_config.json and legacy ~/.gemini/antigravity/mcp_config.json.
	for _, p := range []string{
		filepath.Join(home, ".gemini", "config", "mcp_config.json"),
		filepath.Join(home, ".gemini", "antigravity", "mcp_config.json"),
	} {
		reg, detail := inspectJSONMCPServer(p)
		if !reg || detail != targetURL {
			t.Fatalf("antigravity config %s = (%v, %q), want (true, %q)", p, reg, detail, targetURL)
		}
	}

	// 3. Uninstall all 4 clients and verify siblings/comments remain intact.
	for _, id := range []string{"claude", "codex", "cursor", "antigravity"} {
		if _, err := UninstallMCPClient(home, id); err != nil {
			t.Fatalf("UninstallMCPClient(%s): %v", id, err)
		}
	}
	removed := byID(DetectMCPClients(home, targetURL))
	for _, id := range []string{"claude", "codex", "cursor", "antigravity"} {
		if removed[id].Registered {
			t.Fatalf("expected %s unregistered after uninstall, got %+v", id, removed[id])
		}
	}
	codexAfterRemove, _ := os.ReadFile(codexPath)
	if !strings.Contains(string(codexAfterRemove), "[mcp_servers.gendo]") || !strings.Contains(string(codexAfterRemove), "# User Codex Config") {
		t.Fatalf("uninstall codex corrupted existing config:\n%s", string(codexAfterRemove))
	}
	claudeAfterRemove, _ := os.ReadFile(claudePath)
	if !strings.Contains(string(claudeAfterRemove), `"idea"`) {
		t.Fatalf("uninstall claude corrupted sibling server 'idea'")
	}
}
