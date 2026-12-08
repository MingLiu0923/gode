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

// WorkspaceSession remembers open tabs, active file, cursor positions, layout,
// split editor tabs, and Hot Exit unsaved buffer snapshots per workspace root
// at ~/.config/gode/sessions/<hash>.json.
type WorkspaceSession struct {
	ExtraRoots          []string             `json:"extra_roots,omitempty"`
	OpenFiles           []string             `json:"open_files,omitempty"`
	RecentFiles         []string             `json:"recent_files,omitempty"`
	ActiveFile          string               `json:"active_file,omitempty"`
	Cursors             map[string]CursorPos `json:"cursors,omitempty"`
	UnsavedBuffers      map[string]string    `json:"unsaved_buffers,omitempty"`
	WindowWidth         float32              `json:"window_width,omitempty"`
	WindowHeight        float32              `json:"window_height,omitempty"`
	SidebarWidth        float32              `json:"sidebar_width,omitempty"`
	TerminalHeight      float32              `json:"terminal_height,omitempty"`
	GitLogHeight        float32              `json:"git_log_height,omitempty"`
	GitLogOpen          bool                 `json:"git_log_open,omitempty"`
	TerminalOpen        bool                 `json:"terminal_open,omitempty"`
	TerminalDockedRight bool                 `json:"terminal_docked_right,omitempty"`
	SplitRightTabs      []string             `json:"split_right_tabs,omitempty"`
	ActiveSplitTab      string               `json:"active_split_tab,omitempty"`
	ShowSidebar         *bool                `json:"show_sidebar,omitempty"`
	ShowBottom          *bool                `json:"show_bottom,omitempty"`
	BottomTab           int                  `json:"bottom_tab,omitempty"`
	ShowAI              *bool                `json:"show_ai,omitempty"`
	AIWidth             float32              `json:"ai_width,omitempty"`
	ActiveAISessionID   string               `json:"active_ai_session_id,omitempty"`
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

// SaveSession atomically persists s for rootDir using temp-file + fsync + rename.
func SaveSession(rootDir string, s WorkspaceSession) error {
	p := sessionPath(rootDir)
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(p, append(b, '\n'), 0o644)
}
