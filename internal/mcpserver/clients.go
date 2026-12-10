package mcpserver

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ClientStatus describes Gode MCP registration status for one external AI client.
type ClientStatus struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	ConfigPath     string `json:"config_path"`
	ClientPresent  bool   `json:"client_present"`
	Registered     bool   `json:"registered"`
	MatchesCurrent bool   `json:"matches_current"`
	CurrentDetail  string `json:"current_detail,omitempty"`
}

// ClientConfigSnippetJSON returns a clean, global, multi-project MCP client
// configuration snippet pointing at Gode's fixed localhost Streamable HTTP endpoint.
func ClientConfigSnippetJSON(mcpURL string) string {
	cfg := map[string]any{
		"mcpServers": map[string]any{
			"gode": map[string]any{
				"type": "http",
				"url":  mcpURL,
			},
		},
	}
	b, _ := json.MarshalIndent(cfg, "", "  ")
	return string(b)
}

// DetectMCPClients inspects local Claude Code, Codex, Cursor, and Antigravity
// configurations under homeDir (defaulting to os.UserHomeDir) and reports
// whether each client is registered against targetURL.
func DetectMCPClients(homeDir, targetURL string) []ClientStatus {
	home := resolveHomeDir(homeDir)
	targetURL = strings.TrimSpace(targetURL)

	out := []ClientStatus{
		detectJSONClient(home, "claude", "Claude Code", filepath.Join(home, ".claude.json"), filepath.Join(home, ".claude"), targetURL),
		detectCodexClient(home, targetURL),
		detectJSONClient(home, "cursor", "Cursor", filepath.Join(home, ".cursor", "mcp.json"), filepath.Join(home, ".cursor"), targetURL),
		detectAntigravityClient(home, targetURL),
	}
	return out
}

// InstallMCPClient registers Gode's global Streamable HTTP MCP endpoint into
// clientID ("claude", "codex", "cursor", or "antigravity") without disturbing
// existing servers, settings, or TOML comments. Returns the updated path.
func InstallMCPClient(homeDir, clientID, mcpURL string) (string, error) {
	home := resolveHomeDir(homeDir)
	if home == "" {
		return "", fmt.Errorf("cannot locate user home directory")
	}
	mcpURL = strings.TrimSpace(mcpURL)
	if mcpURL == "" {
		return "", fmt.Errorf("MCP gateway URL is empty")
	}

	switch strings.ToLower(strings.TrimSpace(clientID)) {
	case "claude":
		p := filepath.Join(home, ".claude.json")
		err := upsertJSONMCPServer(p, map[string]any{
			"type": "http",
			"url":  mcpURL,
		})
		return p, err
	case "codex":
		p := filepath.Join(home, ".codex", "config.toml")
		err := upsertCodexTOMLServer(p, mcpURL)
		return p, err
	case "cursor":
		p := filepath.Join(home, ".cursor", "mcp.json")
		err := upsertJSONMCPServer(p, map[string]any{
			"url": mcpURL,
		})
		return p, err
	case "antigravity":
		primary := filepath.Join(home, ".gemini", "config", "mcp_config.json")
		entry := map[string]any{"url": mcpURL}
		if err := upsertJSONMCPServer(primary, entry); err != nil {
			return primary, err
		}
		// Also sync legacy Antigravity Desktop path when ~/.gemini/antigravity exists.
		legacyDir := filepath.Join(home, ".gemini", "antigravity")
		if info, err := os.Stat(legacyDir); err == nil && info.IsDir() {
			_ = upsertJSONMCPServer(filepath.Join(legacyDir, "mcp_config.json"), entry)
		}
		return primary, nil
	default:
		return "", fmt.Errorf("unsupported MCP client %q", clientID)
	}
}

// UninstallMCPClient removes the `gode` MCP server entry from clientID while
// preserving all other settings and servers.
func UninstallMCPClient(homeDir, clientID string) (string, error) {
	home := resolveHomeDir(homeDir)
	if home == "" {
		return "", fmt.Errorf("cannot locate user home directory")
	}
	switch strings.ToLower(strings.TrimSpace(clientID)) {
	case "claude":
		p := filepath.Join(home, ".claude.json")
		return p, removeJSONMCPServer(p)
	case "codex":
		p := filepath.Join(home, ".codex", "config.toml")
		return p, removeCodexTOMLServer(p)
	case "cursor":
		p := filepath.Join(home, ".cursor", "mcp.json")
		return p, removeJSONMCPServer(p)
	case "antigravity":
		primary := filepath.Join(home, ".gemini", "config", "mcp_config.json")
		if err := removeJSONMCPServer(primary); err != nil {
			return primary, err
		}
		legacy := filepath.Join(home, ".gemini", "antigravity", "mcp_config.json")
		if _, err := os.Stat(legacy); err == nil {
			_ = removeJSONMCPServer(legacy)
		}
		return primary, nil
	default:
		return "", fmt.Errorf("unsupported MCP client %q", clientID)
	}
}

func resolveHomeDir(homeDir string) string {
	if strings.TrimSpace(homeDir) != "" {
		return homeDir
	}
	h, _ := os.UserHomeDir()
	return h
}

func pathExists(p string) bool {
	if p == "" {
		return false
	}
	_, err := os.Stat(p)
	return err == nil
}

func detectJSONClient(home, id, name, cfgPath, probeDir, targetURL string) ClientStatus {
	st := ClientStatus{
		ID:            id,
		Name:          name,
		ConfigPath:    cfgPath,
		ClientPresent: pathExists(cfgPath) || pathExists(probeDir),
	}
	reg, detail := inspectJSONMCPServer(cfgPath)
	st.Registered = reg
	st.CurrentDetail = detail
	st.MatchesCurrent = reg && targetURL != "" && strings.EqualFold(strings.TrimSpace(detail), targetURL)
	return st
}

func detectAntigravityClient(home, targetURL string) ClientStatus {
	primary := filepath.Join(home, ".gemini", "config", "mcp_config.json")
	legacy := filepath.Join(home, ".gemini", "antigravity", "mcp_config.json")
	st := ClientStatus{
		ID:         "antigravity",
		Name:       "Antigravity",
		ConfigPath: primary,
		ClientPresent: pathExists(primary) ||
			pathExists(legacy) ||
			pathExists(filepath.Join(home, ".gemini", "antigravity")) ||
			pathExists(filepath.Join(home, ".gemini", "antigravity-cli")),
	}
	if reg, detail := inspectJSONMCPServer(primary); reg {
		st.Registered = true
		st.CurrentDetail = detail
		st.MatchesCurrent = targetURL != "" && strings.EqualFold(strings.TrimSpace(detail), targetURL)
		return st
	}
	if reg, detail := inspectJSONMCPServer(legacy); reg {
		st.Registered = true
		st.ConfigPath = legacy
		st.CurrentDetail = detail
		st.MatchesCurrent = targetURL != "" && strings.EqualFold(strings.TrimSpace(detail), targetURL)
	}
	return st
}

func inspectJSONMCPServer(cfgPath string) (registered bool, detail string) {
	data, err := os.ReadFile(cfgPath)
	if err != nil || len(strings.TrimSpace(string(data))) == 0 {
		return false, ""
	}
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		return false, ""
	}
	servers, ok := root["mcpServers"].(map[string]any)
	if !ok {
		return false, ""
	}
	entry, ok := servers["gode"].(map[string]any)
	if !ok {
		return false, ""
	}
	if u, ok := entry["url"].(string); ok && strings.TrimSpace(u) != "" {
		return true, strings.TrimSpace(u)
	}
	if u, ok := entry["serverUrl"].(string); ok && strings.TrimSpace(u) != "" {
		return true, strings.TrimSpace(u)
	}
	if cmd, ok := entry["command"].(string); ok && strings.TrimSpace(cmd) != "" {
		return true, "stdio: " + filepath.Base(strings.TrimSpace(cmd))
	}
	return true, "configured"
}

func upsertJSONMCPServer(cfgPath string, entry map[string]any) error {
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		return err
	}
	root := map[string]any{}
	if data, err := os.ReadFile(cfgPath); err == nil {
		trimmed := strings.TrimSpace(string(data))
		if trimmed != "" {
			if err := json.Unmarshal([]byte(trimmed), &root); err != nil {
				return fmt.Errorf("parse existing %s: %w", filepath.Base(cfgPath), err)
			}
		}
	}
	servers, ok := root["mcpServers"].(map[string]any)
	if !ok || servers == nil {
		servers = map[string]any{}
	}
	servers["gode"] = entry
	root["mcpServers"] = servers

	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(cfgPath, append(out, '\n'), 0o644)
}

func removeJSONMCPServer(cfgPath string) error {
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return nil
	}
	var root map[string]any
	if err := json.Unmarshal([]byte(trimmed), &root); err != nil {
		return fmt.Errorf("parse existing %s: %w", filepath.Base(cfgPath), err)
	}
	servers, ok := root["mcpServers"].(map[string]any)
	if !ok {
		return nil
	}
	if _, exists := servers["gode"]; !exists {
		return nil
	}
	delete(servers, "gode")
	root["mcpServers"] = servers

	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(cfgPath, append(out, '\n'), 0o644)
}

func detectCodexClient(home, targetURL string) ClientStatus {
	cfgPath := filepath.Join(home, ".codex", "config.toml")
	st := ClientStatus{
		ID:            "codex",
		Name:          "Codex",
		ConfigPath:    cfgPath,
		ClientPresent: pathExists(cfgPath) || pathExists(filepath.Join(home, ".codex")),
	}
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		return st
	}
	reg, detail := inspectCodexTOMLServer(string(data))
	st.Registered = reg
	st.CurrentDetail = detail
	st.MatchesCurrent = reg && targetURL != "" && strings.EqualFold(strings.TrimSpace(detail), targetURL)
	return st
}

func isCodexGodeTableHeader(trimmedLine string) bool {
	if !strings.HasPrefix(trimmedLine, "[") || strings.HasPrefix(trimmedLine, "[[") {
		return false
	}
	end := strings.IndexByte(trimmedLine, ']')
	if end < 0 {
		return false
	}
	name := strings.TrimSpace(trimmedLine[1:end])
	return name == "mcp_servers.gode" ||
		name == `mcp_servers."gode"` ||
		strings.HasPrefix(name, "mcp_servers.gode.") ||
		strings.HasPrefix(name, `mcp_servers."gode".`)
}

func isTOMLTableHeader(trimmedLine string) bool {
	return strings.HasPrefix(trimmedLine, "[") && strings.Contains(trimmedLine, "]")
}

func inspectCodexTOMLServer(content string) (registered bool, detail string) {
	norm := strings.ReplaceAll(content, "\r\n", "\n")
	inGode := false
	for _, line := range strings.Split(norm, "\n") {
		trimmed := strings.TrimSpace(line)
		if isTOMLTableHeader(trimmed) {
			inGode = isCodexGodeTableHeader(trimmed)
			if inGode {
				registered = true
			}
			continue
		}
		if !inGode || trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		k, v, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}
		key := strings.TrimSpace(k)
		val := stripTOMLInlineComment(strings.TrimSpace(v))
		if u, err := strconv.Unquote(val); err == nil {
			val = u
		} else {
			val = strings.Trim(val, `"'`)
		}
		if key == "url" && val != "" {
			return true, val
		}
		if key == "command" && val != "" && detail == "" {
			detail = "stdio: " + filepath.Base(val)
		}
	}
	if registered && detail == "" {
		detail = "configured"
	}
	return registered, detail
}

func stripCodexGodeSections(content string) string {
	norm := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(norm, "\n")
	out := make([]string, 0, len(lines))
	skipping := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if isTOMLTableHeader(trimmed) {
			if isCodexGodeTableHeader(trimmed) {
				skipping = true
				// Drop one preceding blank separator line if we added one before the table.
				if len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
					out = out[:len(out)-1]
				}
				continue
			}
			skipping = false
		}
		if skipping {
			continue
		}
		out = append(out, line)
	}
	return strings.Trim(strings.Join(out, "\n"), "\n")
}

func stripTOMLInlineComment(s string) string {
	var quote byte
	escaped := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if quote == '"' && ch == '\\' && !escaped {
				escaped = true
				continue
			}
			if ch == quote && !escaped {
				quote = 0
			}
			escaped = false
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			continue
		}
		if ch == '#' {
			return strings.TrimSpace(s[:i])
		}
	}
	return strings.TrimSpace(s)
}

func upsertCodexTOMLServer(cfgPath, mcpURL string) error {
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		return err
	}
	var existing string
	if b, err := os.ReadFile(cfgPath); err == nil {
		existing = string(b)
	}
	cleaned := stripCodexGodeSections(existing)
	block := fmt.Sprintf("[mcp_servers.gode]\nurl = %s\n", strconv.Quote(mcpURL))
	var next string
	if strings.TrimSpace(cleaned) == "" {
		next = block
	} else {
		next = cleaned + "\n\n" + block
	}
	return atomicWriteFile(cfgPath, []byte(next), 0o644)
}

func removeCodexTOMLServer(cfgPath string) error {
	b, err := os.ReadFile(cfgPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	cleaned := stripCodexGodeSections(string(b))
	if cleaned != "" {
		cleaned += "\n"
	}
	return atomicWriteFile(cfgPath, []byte(cleaned), 0o644)
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	if info, err := os.Stat(path); err == nil {
		perm = info.Mode().Perm()
	}
	tmp := path + ".gode-tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
