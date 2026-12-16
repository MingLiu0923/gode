package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// CursorPos stores a 0-based line and column for session restoration.
type CursorPos struct {
	Line int `json:"line"`
	Col  int `json:"col"`
}

// SavedBreakpoint stores a persisted debugger line breakpoint for a workspace session.
type SavedBreakpoint struct {
	Path         string `json:"path"`
	Line         int    `json:"line"`
	Enabled      *bool  `json:"enabled,omitempty"`
	Condition    string `json:"condition,omitempty"`
	HitCondition string `json:"hit_condition,omitempty"`
	LogMessage   string `json:"log_message,omitempty"`
	Source       string `json:"source,omitempty"`
}

// PluginShortcut identifies a view, its optional sub-tab, or an explicitly
// selected command. Never persist query strings, plugin results or credentials.
type PluginShortcut struct {
	PanelID   string `json:"panel_id,omitempty"`
	PluginID  string `json:"plugin_id"`
	ViewID    string `json:"view_id,omitempty"`
	TabID     string `json:"tab_id,omitempty"`
	CommandID string `json:"command_id,omitempty"`
}

// WorkspaceSession remembers open tabs, active file, cursor positions, layout,
// split editor tabs, and Hot Exit unsaved buffer snapshots per workspace root
// at ~/.config/gode/sessions/<hash>.json.
type WorkspaceSession struct {
	EditorDefaults        map[string]string    `json:"editor_defaults,omitempty"`
	SidebarPins           []PluginShortcut     `json:"sidebar_pins"`
	RecentPluginTools     []PluginShortcut     `json:"recent_plugin_tools,omitempty"`
	ExtraRoots            []string             `json:"extra_roots,omitempty"`
	PinnedGitRoot         string               `json:"pinned_git_root,omitempty"`
	OpenFiles             []string             `json:"open_files,omitempty"`
	RecentFiles           []string             `json:"recent_files,omitempty"`
	ActiveFile            string               `json:"active_file,omitempty"`
	Cursors               map[string]CursorPos `json:"cursors,omitempty"`
	UnsavedBuffers        map[string]string    `json:"unsaved_buffers,omitempty"`
	WindowWidth           float32              `json:"window_width,omitempty"`
	WindowHeight          float32              `json:"window_height,omitempty"`
	SidebarWidth          float32              `json:"sidebar_width,omitempty"`
	TerminalHeight        float32              `json:"terminal_height,omitempty"`
	GitLogHeight          float32              `json:"git_log_height,omitempty"`
	GitLogOpen            bool                 `json:"git_log_open,omitempty"`
	TerminalOpen          bool                 `json:"terminal_open,omitempty"`
	TerminalDockedRight   bool                 `json:"terminal_docked_right,omitempty"`
	SplitRightTabs        []string             `json:"split_right_tabs,omitempty"`
	ActiveSplitTab        string               `json:"active_split_tab,omitempty"`
	ShowSidebar           *bool                `json:"show_sidebar,omitempty"`
	ShowBottom            *bool                `json:"show_bottom,omitempty"`
	BottomTab             int                  `json:"bottom_tab,omitempty"`
	ShowAI                *bool                `json:"show_ai,omitempty"`
	AIWidth               float32              `json:"ai_width,omitempty"`
	ActiveAISessionID     string               `json:"active_ai_session_id,omitempty"`
	DebugWatches          []string             `json:"debug_watches,omitempty"`
	DebugBreakpoints      []SavedBreakpoint    `json:"debug_breakpoints,omitempty"`
	DebugBreakpointsMuted bool                 `json:"debug_breakpoints_muted,omitempty"`
	DebugExceptionFilters []string             `json:"debug_exception_filters,omitempty"`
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

// AICheckpointPath returns the per-workspace gzip-compressed AI review &
// checkpoint persistence file path: ~/.config/gode/sessions/<hash>-ai-checkpoints.json.gz.
func AICheckpointPath(rootDir string) string {
	abs, err := filepath.Abs(rootDir)
	if err != nil {
		abs = rootDir
	}
	sum := sha256.Sum256([]byte(filepath.Clean(abs)))
	base := filepath.Dir(DefaultPath())
	return filepath.Join(base, "sessions", hex.EncodeToString(sum[:8])+"-ai-checkpoints.json.gz")
}

// PruneStaleAICheckpointFiles removes abandoned *-ai-checkpoints.json.gz files
// in the sessions directory older than maxAge (skipping keepPath).
func PruneStaleAICheckpointFiles(keepPath string, maxAge time.Duration) {
	if maxAge <= 0 {
		return
	}
	dir := filepath.Dir(keepPath)
	if dir == "" || dir == "." {
		dir = filepath.Join(filepath.Dir(DefaultPath()), "sessions")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cleanKeep := filepath.Clean(keepPath)
	cutoff := time.Now().Add(-maxAge)
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), "-ai-checkpoints.json.gz") {
			continue
		}
		p := filepath.Join(dir, ent.Name())
		if filepath.Clean(p) == cleanKeep {
			continue
		}
		if info, err := ent.Info(); err == nil && info.ModTime().Before(cutoff) {
			_ = os.Remove(p)
		}
	}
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

const maxRestorableWindows = 8

// OpenWindowsSession stores the ordered list of workspace directories open
// across Gode windows so quitting and relaunching restores all open projects.
// Index 0 is the most recently focused (primary) window.
type OpenWindowsSession struct {
	Workspaces []string `json:"workspaces,omitempty"`
}

func openWindowsSessionPath() string {
	return filepath.Join(filepath.Dir(DefaultPath()), "sessions", "open_windows.json")
}

// sanitizeOpenWorkspaces cleans, deduplicates, filters unsafe/home directories,
// and caps the list to maxRestorableWindows. When requireExisting is true, only
// directories currently present on disk are kept.
func sanitizeOpenWorkspaces(dirs []string, requireExisting bool) []string {
	home, _ := os.UserHomeDir()
	cleanHome := ""
	if home != "" {
		cleanHome = filepath.Clean(home)
	}
	seen := make(map[string]bool, len(dirs))
	out := make([]string, 0, min(len(dirs), maxRestorableWindows))
	for _, raw := range dirs {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		abs, err := filepath.Abs(trimmed)
		if err != nil {
			abs = trimmed
		}
		clean := filepath.Clean(abs)
		if IsUnsafeWorkspaceDir(clean) || (cleanHome != "" && clean == cleanHome) {
			continue
		}
		if seen[clean] {
			continue
		}
		if requireExisting {
			info, err := os.Stat(clean)
			if err != nil || !info.IsDir() {
				continue
			}
		}
		seen[clean] = true
		out = append(out, clean)
		if len(out) >= maxRestorableWindows {
			break
		}
	}
	return out
}

// LoadOpenWindows returns the ordered list of existing workspace directories
// saved from the previous Gode session.
func LoadOpenWindows() []string {
	return LoadOpenWindowsFrom(openWindowsSessionPath())
}

// LoadOpenWindowsFrom reads saved open window workspaces from a specific file path.
func LoadOpenWindowsFrom(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var s OpenWindowsSession
	if err := json.Unmarshal(data, &s); err != nil {
		return nil
	}
	return sanitizeOpenWorkspaces(s.Workspaces, true)
}

// SaveOpenWindows atomically persists the currently open window workspace roots.
func SaveOpenWindows(workspaces []string) error {
	return SaveOpenWindowsTo(openWindowsSessionPath(), workspaces)
}

// SaveOpenWindowsTo atomically persists open window workspace roots to path.
func SaveOpenWindowsTo(path string, workspaces []string) error {
	clean := sanitizeOpenWorkspaces(workspaces, false)
	if len(clean) == 0 {
		return nil
	}
	b, err := json.MarshalIndent(OpenWindowsSession{Workspaces: clean}, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(b, '\n'), 0o644)
}
