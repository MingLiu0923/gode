package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
)

// CursorPos stores a 0-based line and column for session restoration.
type CursorPos struct {
	Line int `json:"line"`
	Col  int `json:"col"`
}

// WorkspaceSession remembers open tabs, active file, cursor positions, and layout
// per workspace root at ~/.config/gode/sessions/<hash>.json.
type WorkspaceSession struct {
	OpenFiles    []string             `json:"open_files,omitempty"`
	RecentFiles  []string             `json:"recent_files,omitempty"`
	ActiveFile   string               `json:"active_file,omitempty"`
	Cursors      map[string]CursorPos `json:"cursors,omitempty"`
	SidebarWidth float32              `json:"sidebar_width,omitempty"`
	ShowSidebar  *bool                `json:"show_sidebar,omitempty"`
	ShowBottom   *bool                `json:"show_bottom,omitempty"`
	BottomTab    int                  `json:"bottom_tab,omitempty"`
}

func sessionPath(rootDir string) string {
	abs, err := filepath.Abs(rootDir)
	if err != nil {
		abs = rootDir
	}
	sum := sha256.Sum256([]byte(filepath.Clean(abs)))
	base := filepath.Dir(DefaultPath())
	return filepath.Join(base, "sessions", hex.EncodeToString(sum[:8])+".json")
}

// LoadSession reads the saved WorkspaceSession for rootDir, returning nil if absent.
func LoadSession(rootDir string) *WorkspaceSession {
	data, err := os.ReadFile(sessionPath(rootDir))
	if err != nil {
		return nil
	}
	var s WorkspaceSession
	if err := json.Unmarshal(data, &s); err != nil {
		return nil
	}
	return &s
}

// SaveSession atomically persists s for rootDir.
func SaveSession(rootDir string, s WorkspaceSession) error {
	p := sessionPath(rootDir)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}
