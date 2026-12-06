package config

import (
	"encoding/json"
	"os"
	"path/filepath"

	"gode/internal/theme"
)

// Settings holds Gode's persistent user preferences stored at
// ~/.config/gode/settings.json.
type Settings struct {
	// Appearance
	Theme      theme.ID `json:"theme"`
	FontFamily string   `json:"font_family"`
	FontSize   float32  `json:"font_size"`
	Minimap    bool     `json:"minimap"`

	// Editor
	StickyScroll   bool `json:"sticky_scroll"`
	SoftWrap       bool `json:"soft_wrap"`
	Ligatures      bool `json:"ligatures"`
	SmoothCaret    bool `json:"smooth_caret"`
	AutoFollowTree bool `json:"auto_follow_tree"`

	// Go & LSP
	AutoModReadonly bool `json:"auto_mod_readonly"`
	SmartJumpImpl   bool `json:"smart_jump_impl"`
	FmtOnSave       bool `json:"fmt_on_save"`
	InlayHints      bool `json:"inlay_hints"`
	TestCodeLens    bool `json:"test_code_lens"`
	ErrorLens       bool `json:"error_lens"`

	// Debug & Terminal
	InlineDebugVars bool `json:"inline_debug_vars"`
	PanelDockRight  bool `json:"panel_dock_right"`

	// Git
	DiffStyle   string `json:"diff_style"` // "split" or "unified"
	InlineBlame bool   `json:"inline_blame"`
	GutterBlame bool   `json:"gutter_blame"`

	// Passenger MCP
	MCPMode     string `json:"mcp_mode"` // "Ask" or "Auto"
	FollowAgent bool   `json:"follow_agent"`

	// Keymap (preset + custom overrides, e.g. imported from GoLand/IDEA XML)
	KeymapPreset    string            `json:"keymap_preset"` // "idea", "winc", "vscode"
	KeymapOverrides map[string]string `json:"keymap_overrides,omitempty"`
	KeymapImportSrc string            `json:"keymap_import_src,omitempty"`

	// Workspace history for Winc Project Switcher
	RecentWorkspaces []string `json:"recent_workspaces,omitempty"`
}

// Default returns confirmed Gode defaults (墨蓝 Dark, GoLand/IDEA keymap, Ask MCP guard).
func Default() Settings {
	return Settings{
		Theme:           theme.Dark,
		FontFamily:      "JetBrains Mono",
		FontSize:        13,
		Minimap:         false,
		StickyScroll:    true,
		SoftWrap:        false,
		Ligatures:       true,
		SmoothCaret:     true,
		AutoFollowTree:  true,
		AutoModReadonly: true,
		SmartJumpImpl:   true,
		FmtOnSave:       true,
		InlayHints:      true,
		TestCodeLens:    true,
		ErrorLens:       true,
		InlineDebugVars: true,
		PanelDockRight:  false,
		DiffStyle:       "split",
		InlineBlame:     true,
		GutterBlame:     false,
		MCPMode:         "Ask",
		FollowAgent:     true,
		KeymapPreset:    "idea",
		KeymapOverrides: map[string]string{},
	}
}

// DefaultPath returns ~/.config/gode/settings.json.
func DefaultPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(os.TempDir(), "gode-settings.json")
	}
	return filepath.Join(home, ".config", "gode", "settings.json")
}

// Load reads settings from path, filling missing fields from Default().
func Load(path string) Settings {
	cfg := Default()
	if path == "" {
		path = DefaultPath()
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg
	}
	_ = json.Unmarshal(data, &cfg)
	if cfg.Theme == "" {
		cfg.Theme = theme.Dark
	}
	if cfg.FontSize < 10 || cfg.FontSize > 24 {
		cfg.FontSize = 13
	}
	if cfg.KeymapPreset == "" {
		cfg.KeymapPreset = "idea"
	}
	if cfg.MCPMode == "" {
		cfg.MCPMode = "Ask"
	}
	if cfg.DiffStyle == "" {
		cfg.DiffStyle = "split"
	}
	if cfg.KeymapOverrides == nil {
		cfg.KeymapOverrides = map[string]string{}
	}
	return cfg
}

// Save writes settings atomically to path.
func Save(path string, cfg Settings) error {
	if path == "" {
		path = DefaultPath()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// RecordRecentWorkspace moves dir to the front of cfg.RecentWorkspaces (max 10).
func RecordRecentWorkspace(cfg *Settings, dir string) {
	if cfg == nil || dir == "" {
		return
	}
	abs, err := filepath.Abs(dir)
	if err == nil {
		dir = abs
	}
	dir = filepath.Clean(dir)
	out := make([]string, 0, len(cfg.RecentWorkspaces)+1)
	out = append(out, dir)
	for _, item := range cfg.RecentWorkspaces {
		clean := filepath.Clean(item)
		if clean != "" && clean != dir {
			out = append(out, clean)
		}
		if len(out) >= 10 {
			break
		}
	}
	cfg.RecentWorkspaces = out
}
