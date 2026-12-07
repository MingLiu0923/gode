package theme

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/egoist/mygo/ui"
)

var (
	customMu        sync.RWMutex
	customThemes    []ThemeMeta
	customLoadedDir string
	customLoaded    bool
)

// CustomThemesDir returns ~/.config/gode/themes.
func CustomThemesDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(os.TempDir(), "gode-themes")
	}
	return filepath.Join(home, ".config", "gode", "themes")
}

// ReloadCustomThemes rescans ~/.config/gode/themes/*.json and updates the in-memory theme registry.
func ReloadCustomThemes() []ThemeMeta {
	dir := CustomThemesDir()
	loaded, _ := LoadCustomThemesFromDir(dir)
	customMu.Lock()
	customThemes = loaded
	customLoadedDir = dir
	customLoaded = true
	out := append([]ThemeMeta(nil), customThemes...)
	customMu.Unlock()
	return out
}

func loadedCustomThemes() []ThemeMeta {
	dir := CustomThemesDir()
	customMu.RLock()
	if customLoaded && customLoadedDir == dir {
		out := append([]ThemeMeta(nil), customThemes...)
		customMu.RUnlock()
		return out
	}
	customMu.RUnlock()
	return ReloadCustomThemes()
}

// LoadCustomThemesFromDir parses every *.json theme file inside dir (both Gode native
// and VS Code color theme JSON/JSONC formats), sorted by filename.
func LoadCustomThemesFromDir(dir string) ([]ThemeMeta, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)

	builtins := make(map[string]bool)
	for _, b := range builtinThemes() {
		builtins[strings.ToLower(b.ID)] = true
	}

	seen := make(map[string]bool)
	out := make([]ThemeMeta, 0, len(names))
	for _, name := range names {
		full := filepath.Join(dir, name)
		data, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		meta, err := ParseThemeJSON(data, full)
		if err != nil {
			continue
		}
		idLower := strings.ToLower(meta.ID)
		if builtins[idLower] || seen[idLower] {
			meta.ID = "custom-" + slugifyThemeID(strings.TrimSuffix(name, filepath.Ext(name)))
			meta.Palette.ID = ID(meta.ID)
			idLower = strings.ToLower(meta.ID)
		}
		if seen[idLower] {
			continue
		}
		seen[idLower] = true
		meta.Custom = true
		meta.SourcePath = full
		out = append(out, meta)
	}
	return out, nil
}

// nativeThemeFile is Gode's clean editable JSON schema saved in ~/.config/gode/themes/*.json.
type nativeThemeFile struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	EnglishName  string            `json:"english_name,omitempty"`
	Dark         *bool             `json:"dark,omitempty"`
	Type         string            `json:"type,omitempty"`
	Colors       map[string]string `json:"colors"`
	TerminalANSI []string          `json:"terminal_ansi,omitempty"`
}

// vsCodeThemeFile captures standard VS Code Color Theme JSON / JSONC structure.
type vsCodeThemeFile struct {
	Name        string            `json:"name"`
	Type        string            `json:"type"`
	Colors      map[string]string `json:"colors"`
	TokenColors []vsCodeTokenRule `json:"tokenColors"`
}

type vsCodeTokenRule struct {
	Name     string          `json:"name,omitempty"`
	Scope    json.RawMessage `json:"scope,omitempty"`
	Settings struct {
		Foreground string `json:"foreground,omitempty"`
		FontStyle  string `json:"fontStyle,omitempty"`
	} `json:"settings"`
}

// ParseThemeJSON parses either a Gode native theme JSON file or a VS Code Color Theme
// JSON/JSONC file (tolerating // comments, /* */ comments, and trailing commas).
func ParseThemeJSON(data []byte, sourcePath string) (ThemeMeta, error) {
	cleaned := stripJSONC(data)
	if len(bytes.TrimSpace(cleaned)) == 0 {
		return ThemeMeta{}, errors.New("empty theme JSON")
	}

	var probe struct {
		ID          string            `json:"id"`
		Name        string            `json:"name"`
		Type        string            `json:"type"`
		Dark        *bool             `json:"dark"`
		Colors      map[string]string `json:"colors"`
		TokenColors json.RawMessage   `json:"tokenColors"`
	}
	if err := json.Unmarshal(cleaned, &probe); err != nil {
		return ThemeMeta{}, fmt.Errorf("parse theme JSON: %w", err)
	}

	isVSCode := len(bytes.TrimSpace(probe.TokenColors)) > 2 || probe.Type != ""
	if !isVSCode {
		for k := range probe.Colors {
			if strings.Contains(k, ".") {
				isVSCode = true
				break
			}
		}
	}

	if isVSCode && probe.Dark == nil {
		return parseVSCodeThemeJSON(cleaned, sourcePath)
	}
	return parseNativeThemeJSON(cleaned, sourcePath)
}

func parseNativeThemeJSON(cleaned []byte, sourcePath string) (ThemeMeta, error) {
	var raw nativeThemeFile
	if err := json.Unmarshal(cleaned, &raw); err != nil {
		return ThemeMeta{}, fmt.Errorf("parse native theme: %w", err)
	}

	dark := true
	if raw.Dark != nil {
		dark = *raw.Dark
	} else if strings.EqualFold(raw.Type, "light") {
		dark = false
	} else if c, ok := parseHexColor(raw.Colors["card"]); ok {
		dark = relativeLuminance(c) < 0.5
	}

	base := baseTokensForMode(dark)
	baseName := strings.TrimSuffix(filepath.Base(sourcePath), filepath.Ext(sourcePath))
	if strings.TrimSpace(raw.Name) == "" {
		raw.Name = baseName
	}
	if strings.TrimSpace(raw.Name) == "" {
		raw.Name = "Custom Theme"
	}
	if strings.TrimSpace(raw.EnglishName) == "" {
		raw.EnglishName = raw.Name
	}
	id := slugifyThemeID(raw.ID)
	if id == "" {
		id = slugifyThemeID(raw.Name)
	}
	if id == "" {
		id = "custom-theme"
	}

	base.id = ID(id)
	base.dark = dark

	apply := func(dst *ui.Color, keys ...string) {
		for _, k := range keys {
			if c, ok := parseHexColor(raw.Colors[k]); ok {
				if c.A < 255 {
					c = compositeOver(c, base.card)
				}
				*dst = c
				return
			}
		}
	}

	apply(&base.card, "card", "card_bg", "editor_bg")
	apply(&base.frame, "frame", "frame_bg", "canvas")
	apply(&base.popup, "popup", "popup_bg")
	apply(&base.text, "text", "foreground")
	apply(&base.textMuted, "text_muted", "muted")
	apply(&base.textDim, "text_dim", "dim")
	apply(&base.accent, "accent")
	apply(&base.accentFill, "accent_fill", "accent")
	apply(&base.selection, "selection")
	apply(&base.gutter, "gutter")
	apply(&base.gutterCur, "gutter_cur", "gutter_active")
	apply(&base.errCol, "error")
	apply(&base.warnCol, "warning")
	apply(&base.gitMod, "git_mod")
	apply(&base.gitAdd, "git_add", "success")
	apply(&base.gitDel, "git_del")
	apply(&base.gitConf, "git_conflict")
	apply(&base.aiViolet, "ai_violet")
	apply(&base.synText, "syn_text", "text")
	apply(&base.synKey, "syn_keyword")
	apply(&base.synType, "syn_type")
	apply(&base.synFunc, "syn_func")
	apply(&base.synStr, "syn_string")
	apply(&base.synNum, "syn_number")
	apply(&base.synCom, "syn_comment")

	if len(raw.TerminalANSI) == 16 {
		allValid := true
		var ansi [16]ui.Color
		for i, hexStr := range raw.TerminalANSI {
			c, ok := parseHexColor(hexStr)
			if !ok {
				allValid = false
				break
			}
			ansi[i] = c
		}
		if allValid {
			base.terminalANSI = ansi
			base.hasTerminalANSI = true
		}
	}

	return ThemeMeta{
		ID:          id,
		Name:        strings.TrimSpace(raw.Name),
		EnglishName: strings.TrimSpace(raw.EnglishName),
		Dark:        dark,
		Custom:      true,
		SourcePath:  sourcePath,
		Palette:     buildPalette(base),
	}, nil
}

func parseVSCodeThemeJSON(cleaned []byte, sourcePath string) (ThemeMeta, error) {
	var raw vsCodeThemeFile
	if err := json.Unmarshal(cleaned, &raw); err != nil {
		return ThemeMeta{}, fmt.Errorf("parse VS Code theme: %w", err)
	}

	colors := make(map[string]string, len(raw.Colors))
	for k, v := range raw.Colors {
		colors[strings.ToLower(k)] = v
	}

	// Determine light vs dark.
	dark := true
	switch strings.ToLower(strings.TrimSpace(raw.Type)) {
	case "light", "hclight", "hc-light":
		dark = false
	case "dark", "hcdark", "hc-dark", "hc":
		dark = true
	default:
		if c, ok := parseHexColor(colors["editor.background"]); ok {
			dark = relativeLuminance(c) < 0.5
		}
	}

	tok := baseTokensForMode(dark)

	name := strings.TrimSpace(raw.Name)
	if name == "" && sourcePath != "" {
		name = strings.TrimSuffix(filepath.Base(sourcePath), filepath.Ext(sourcePath))
		name = strings.TrimSuffix(name, "-color-theme")
	}
	if name == "" {
		name = "Imported VS Code Theme"
	}
	id := slugifyThemeID(name)
	if id == "" {
		id = "vscode-theme"
	}
	tok.id = ID(id)
	tok.dark = dark

	pickColor := func(keys ...string) (ui.Color, bool) {
		for _, k := range keys {
			if v, ok := colors[strings.ToLower(k)]; ok {
				if c, valid := parseHexColor(v); valid {
					return c, true
				}
			}
		}
		return ui.Color{}, false
	}

	if c, ok := pickColor("editor.background"); ok {
		tok.card = opaqueColor(c, tok.card)
	}
	if c, ok := pickColor("sideBar.background", "titleBar.activeBackground", "activityBar.background", "panel.background"); ok {
		tok.frame = opaqueColor(c, tok.card)
	} else {
		if dark {
			tok.frame = mixColor(ui.Hex("#000000"), tok.card, 0.22)
		} else {
			tok.frame = mixColor(ui.Hex("#000000"), tok.card, 0.05)
		}
	}
	if c, ok := pickColor("editorWidget.background", "dropdown.background", "quickInput.background", "menu.background"); ok {
		tok.popup = opaqueColor(c, tok.card)
	} else {
		if dark {
			tok.popup = mixColor(ui.Hex("#FFFFFF"), tok.card, 0.06)
		} else {
			tok.popup = ui.Hex("#FFFFFF")
		}
	}

	if c, ok := pickColor("editor.foreground", "foreground"); ok {
		tok.text = opaqueColor(c, tok.card)
		tok.synText = tok.text
	}
	if c, ok := pickColor("descriptionForeground", "sideBar.foreground", "tab.inactiveForeground"); ok {
		tok.textMuted = opaqueColor(c, tok.card)
	} else {
		tok.textMuted = mixColor(tok.card, tok.text, 0.32)
	}
	if c, ok := pickColor("disabledForeground", "editorLineNumber.foreground", "input.placeholderForeground"); ok {
		tok.textDim = opaqueColor(c, tok.card)
	} else {
		tok.textDim = mixColor(tok.card, tok.text, 0.55)
	}

	if c, ok := pickColor("focusBorder", "textLink.foreground", "activityBarBadge.background", "button.background"); ok {
		tok.accent = opaqueColor(c, tok.card)
	}
	if c, ok := pickColor("button.background", "activityBarBadge.background", "focusBorder", "textLink.foreground"); ok {
		tok.accentFill = opaqueColor(c, tok.card)
	} else {
		tok.accentFill = tok.accent
	}
	if c, ok := pickColor("editor.selectionBackground", "list.activeSelectionBackground"); ok {
		tok.selection = compositeOver(c, tok.card)
	}
	if c, ok := pickColor("editorLineNumber.foreground"); ok {
		tok.gutter = opaqueColor(c, tok.card)
	}
	if c, ok := pickColor("editorLineNumber.activeForeground"); ok {
		tok.gutterCur = opaqueColor(c, tok.card)
	}
	if c, ok := pickColor("editorError.foreground", "errorForeground", "terminal.ansiRed"); ok {
		tok.errCol = opaqueColor(c, tok.card)
	}
	if c, ok := pickColor("editorWarning.foreground", "list.warningForeground", "terminal.ansiYellow"); ok {
		tok.warnCol = opaqueColor(c, tok.card)
	}
	if c, ok := pickColor("editorGutter.addedBackground", "gitDecoration.addedResourceForeground", "gitDecoration.untrackedResourceForeground", "terminal.ansiGreen"); ok {
		tok.gitAdd = opaqueColor(c, tok.card)
	}
	if c, ok := pickColor("editorGutter.modifiedBackground", "gitDecoration.modifiedResourceForeground", "terminal.ansiBlue"); ok {
		tok.gitMod = opaqueColor(c, tok.card)
	}
	if c, ok := pickColor("editorGutter.deletedBackground", "gitDecoration.deletedResourceForeground", "terminal.ansiRed"); ok {
		tok.gitDel = opaqueColor(c, tok.card)
	}
	if c, ok := pickColor("gitDecoration.conflictingResourceForeground", "terminal.ansiMagenta"); ok {
		tok.gitConf = opaqueColor(c, tok.card)
	}
	if c, ok := pickColor("terminal.ansiMagenta", "terminal.ansiBrightMagenta"); ok {
		tok.aiViolet = opaqueColor(c, tok.card)
	}

	// Map VS Code tokenColors scopes to Gode syntax tokens.
	var hasKey, hasType, hasFunc, hasStr, hasNum, hasCom bool
	for _, rule := range raw.TokenColors {
		fg, ok := parseHexColor(rule.Settings.Foreground)
		if !ok {
			continue
		}
		fg = opaqueColor(fg, tok.card)
		for _, sc := range parseVSCodeScopes(rule.Scope) {
			s := strings.ToLower(strings.TrimSpace(sc))
			switch {
			case !hasCom && (s == "comment" || strings.HasPrefix(s, "comment.") || strings.HasPrefix(s, "punctuation.definition.comment")):
				tok.synCom = fg
				hasCom = true
			case !hasStr && (s == "string" || strings.HasPrefix(s, "string.quoted") || strings.HasPrefix(s, "string.")):
				tok.synStr = fg
				hasStr = true
			case !hasKey && (s == "keyword" || s == "keyword.control" || s == "storage" || s == "storage.type" || strings.HasPrefix(s, "keyword.")):
				tok.synKey = fg
				hasKey = true
			case !hasFunc && (s == "entity.name.function" || s == "support.function" || strings.HasPrefix(s, "entity.name.function.")):
				tok.synFunc = fg
				hasFunc = true
			case !hasType && (s == "entity.name.type" || s == "support.type" || s == "entity.name.class" || s == "support.class" || strings.HasPrefix(s, "entity.name.type.")):
				tok.synType = fg
				hasType = true
			case !hasNum && (s == "constant.numeric" || strings.HasPrefix(s, "constant.numeric.") || s == "constant.language"):
				tok.synNum = fg
				hasNum = true
			}
		}
	}

	// Preserve terminal.ansi* palette if VS Code theme defines them.
	ansiKeys := [16]string{
		"terminal.ansiBlack",
		"terminal.ansiRed",
		"terminal.ansiGreen",
		"terminal.ansiYellow",
		"terminal.ansiBlue",
		"terminal.ansiMagenta",
		"terminal.ansiCyan",
		"terminal.ansiWhite",
		"terminal.ansiBrightBlack",
		"terminal.ansiBrightRed",
		"terminal.ansiBrightGreen",
		"terminal.ansiBrightYellow",
		"terminal.ansiBrightBlue",
		"terminal.ansiBrightMagenta",
		"terminal.ansiBrightCyan",
		"terminal.ansiBrightWhite",
	}
	baseTerm := buildPalette(tok).BuildTerminalTheme()
	var ansi [16]ui.Color
	ansiCount := 0
	for i, k := range ansiKeys {
		if c, ok := pickColor(k); ok {
			ansi[i] = opaqueColor(c, tok.card)
			ansiCount++
		} else {
			ansi[i] = baseTerm.Palette[i]
		}
	}
	if ansiCount > 0 {
		tok.terminalANSI = ansi
		tok.hasTerminalANSI = true
	}

	return ThemeMeta{
		ID:          id,
		Name:        name,
		EnglishName: name,
		Dark:        dark,
		Custom:      true,
		SourcePath:  sourcePath,
		Palette:     buildPalette(tok),
	}, nil
}

// ImportVSCodeTheme reads a VS Code Color Theme JSON/JSONC file (or Gode theme JSON),
// converts it to a Gode native ThemeMeta, persists it to ~/.config/gode/themes/<slug>.json,
// reloads the theme registry, and returns the imported ThemeMeta.
func ImportVSCodeTheme(srcPath string) (ThemeMeta, error) {
	data, err := os.ReadFile(srcPath)
	if err != nil {
		return ThemeMeta{}, fmt.Errorf("read theme file: %w", err)
	}
	meta, err := ParseThemeJSON(data, srcPath)
	if err != nil {
		return ThemeMeta{}, err
	}

	id := ensureNonBuiltinID(meta.ID)
	meta.ID = id
	meta.Palette.ID = ID(id)

	destDir := CustomThemesDir()
	destPath := filepath.Join(destDir, id+".json")
	if err := saveNativeThemeFile(destPath, meta); err != nil {
		return ThemeMeta{}, err
	}
	meta.Custom = true
	meta.SourcePath = destPath
	ReloadCustomThemes()
	return meta, nil
}

// CreateCustomThemeTemplate writes an editable starter theme JSON seeded from Winc's
// default Dark or Light palette into ~/.config/gode/themes/<slug>.json and returns
// the created ThemeMeta and its file path on disk.
func CreateCustomThemeTemplate(name string, dark bool) (ThemeMeta, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		if dark {
			name = "My Dark Theme"
		} else {
			name = "My Light Theme"
		}
	}
	id := ensureNonBuiltinID(slugifyThemeID(name))
	if id == "" {
		if dark {
			id = "custom-dark"
		} else {
			id = "custom-light"
		}
	}

	tok := baseTokensForMode(dark)
	tok.id = ID(id)
	meta := ThemeMeta{
		ID:          id,
		Name:        name,
		EnglishName: name,
		Dark:        dark,
		Custom:      true,
		Palette:     buildPalette(tok),
	}

	destDir := CustomThemesDir()
	destPath := filepath.Join(destDir, id+".json")
	if err := saveNativeThemeFile(destPath, meta); err != nil {
		return ThemeMeta{}, "", err
	}
	meta.SourcePath = destPath
	ReloadCustomThemes()
	return meta, destPath, nil
}

// DeleteCustomTheme removes a user custom theme JSON file inside ~/.config/gode/themes
// and reloads the theme registry.
func DeleteCustomTheme(id string) error {
	tm, ok := LookupTheme(id)
	if !ok || !tm.Custom || tm.SourcePath == "" {
		return fmt.Errorf("custom theme %q not found", id)
	}
	dir := filepath.Clean(CustomThemesDir())
	src := filepath.Clean(tm.SourcePath)
	rel, err := filepath.Rel(dir, src)
	if err != nil || strings.HasPrefix(rel, "..") {
		return fmt.Errorf("refusing to delete theme outside %s", dir)
	}
	if err := os.Remove(src); err != nil && !os.IsNotExist(err) {
		return err
	}
	ReloadCustomThemes()
	return nil
}

func saveNativeThemeFile(destPath string, meta ThemeMeta) error {
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return err
	}
	dark := meta.Dark
	p := meta.Palette
	doc := nativeThemeFile{
		ID:          meta.ID,
		Name:        meta.Name,
		EnglishName: meta.EnglishName,
		Dark:        &dark,
		Colors: map[string]string{
			"frame":        formatHexColor(p.FrameBg),
			"card":         formatHexColor(p.CardBg),
			"popup":        formatHexColor(p.PopupBg),
			"text":         formatHexColor(p.Text),
			"text_muted":   formatHexColor(p.TextMuted),
			"text_dim":     formatHexColor(p.TextDim),
			"accent":       formatHexColor(p.Accent),
			"accent_fill":  formatHexColor(p.AccentFill),
			"selection":    formatHexColor(p.Selected),
			"gutter":       formatHexColor(p.Gutter),
			"gutter_cur":   formatHexColor(p.GutterCur),
			"error":        formatHexColor(p.Error),
			"warning":      formatHexColor(p.Warning),
			"git_mod":      formatHexColor(p.GitMod),
			"git_add":      formatHexColor(p.GitAdd),
			"git_del":      formatHexColor(p.GitDel),
			"git_conflict": formatHexColor(p.GitConflict),
			"ai_violet":    formatHexColor(p.AIViolet),
			"syn_text":     formatHexColor(p.SynText),
			"syn_keyword":  formatHexColor(p.SynKeyword),
			"syn_type":     formatHexColor(p.SynType),
			"syn_func":     formatHexColor(p.SynFunc),
			"syn_string":   formatHexColor(p.SynString),
			"syn_number":   formatHexColor(p.SynNumber),
			"syn_comment":  formatHexColor(p.SynComment),
		},
	}
	if p.HasTerminalANSI {
		doc.TerminalANSI = make([]string, 16)
		for i, c := range p.TerminalANSI {
			doc.TerminalANSI[i] = formatHexColor(c)
		}
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(destPath), ".theme-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if _, err := tmp.Write(raw); err != nil {
		cleanup()
		return err
	}
	_ = tmp.Chmod(0o644)
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func ensureNonBuiltinID(id string) string {
	id = slugifyThemeID(id)
	if id == "" {
		return "custom-theme"
	}
	if id == string(System) {
		return "custom-" + id
	}
	for _, b := range builtinThemes() {
		if strings.EqualFold(b.ID, id) {
			return "custom-" + id
		}
	}
	return id
}

func baseTokensForMode(dark bool) wincTokens {
	var p Palette
	if dark {
		p = darkPalette()
	} else {
		p = lightPalette()
	}
	return wincTokens{
		id:         p.ID,
		dark:       p.Dark,
		frame:      p.FrameBg,
		card:       p.CardBg,
		popup:      p.PopupBg,
		text:       p.Text,
		textMuted:  p.TextMuted,
		textDim:    p.TextDim,
		accent:     p.Accent,
		accentFill: p.AccentFill,
		selection:  p.Selected,
		gutter:     p.Gutter,
		gutterCur:  p.GutterCur,
		errCol:     p.Error,
		warnCol:    p.Warning,
		gitMod:     p.GitMod,
		gitAdd:     p.GitAdd,
		gitDel:     p.GitDel,
		gitConf:    p.GitConflict,
		aiViolet:   p.AIViolet,
		synText:    p.SynText,
		synKey:     p.SynKeyword,
		synType:    p.SynType,
		synFunc:    p.SynFunc,
		synStr:     p.SynString,
		synNum:     p.SynNumber,
		synCom:     p.SynComment,
	}
}

func parseVSCodeScopes(raw json.RawMessage) []string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	var single string
	if err := json.Unmarshal(trimmed, &single); err == nil {
		parts := strings.Split(single, ",")
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			if s := strings.TrimSpace(p); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	var list []string
	if err := json.Unmarshal(trimmed, &list); err == nil {
		return list
	}
	return nil
}

func slugifyThemeID(s string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

func formatHexColor(c ui.Color) string {
	return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B)
}

func parseHexColor(raw string) (ui.Color, bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "#")
	switch len(s) {
	case 3:
		r, err1 := strconv.ParseUint(strings.Repeat(s[0:1], 2), 16, 8)
		g, err2 := strconv.ParseUint(strings.Repeat(s[1:2], 2), 16, 8)
		b, err3 := strconv.ParseUint(strings.Repeat(s[2:3], 2), 16, 8)
		if err1 != nil || err2 != nil || err3 != nil {
			return ui.Color{}, false
		}
		return ui.Color{R: uint8(r), G: uint8(g), B: uint8(b), A: 255}, true
	case 4:
		r, err1 := strconv.ParseUint(strings.Repeat(s[0:1], 2), 16, 8)
		g, err2 := strconv.ParseUint(strings.Repeat(s[1:2], 2), 16, 8)
		b, err3 := strconv.ParseUint(strings.Repeat(s[2:3], 2), 16, 8)
		a, err4 := strconv.ParseUint(strings.Repeat(s[3:4], 2), 16, 8)
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
			return ui.Color{}, false
		}
		return ui.Color{R: uint8(r), G: uint8(g), B: uint8(b), A: uint8(a)}, true
	case 6:
		r, err1 := strconv.ParseUint(s[0:2], 16, 8)
		g, err2 := strconv.ParseUint(s[2:4], 16, 8)
		b, err3 := strconv.ParseUint(s[4:6], 16, 8)
		if err1 != nil || err2 != nil || err3 != nil {
			return ui.Color{}, false
		}
		return ui.Color{R: uint8(r), G: uint8(g), B: uint8(b), A: 255}, true
	case 8:
		r, err1 := strconv.ParseUint(s[0:2], 16, 8)
		g, err2 := strconv.ParseUint(s[2:4], 16, 8)
		b, err3 := strconv.ParseUint(s[4:6], 16, 8)
		a, err4 := strconv.ParseUint(s[6:8], 16, 8)
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
			return ui.Color{}, false
		}
		return ui.Color{R: uint8(r), G: uint8(g), B: uint8(b), A: uint8(a)}, true
	default:
		return ui.Color{}, false
	}
}

func compositeOver(fg, bg ui.Color) ui.Color {
	if fg.A == 255 {
		return fg
	}
	if fg.A == 0 {
		return bg
	}
	return mixColor(fg, bg, float32(fg.A)/255.0)
}

func opaqueColor(c, bg ui.Color) ui.Color {
	if c.A < 255 {
		return compositeOver(c, bg)
	}
	return c
}

// stripJSONC strips // comments, /* */ comments, and trailing commas before } or ]
// while preserving double-quoted JSON strings verbatim.
func stripJSONC(src []byte) []byte {
	// Pass 1: remove UTF-8 BOM and comments.
	src = bytes.TrimPrefix(src, []byte{0xEF, 0xBB, 0xBF})
	noComments := make([]byte, 0, len(src))
	inStr := false
	escaped := false
	for i := 0; i < len(src); i++ {
		ch := src[i]
		if inStr {
			noComments = append(noComments, ch)
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inStr = false
			}
			continue
		}
		if ch == '"' {
			inStr = true
			noComments = append(noComments, ch)
			continue
		}
		if ch == '/' && i+1 < len(src) {
			if src[i+1] == '/' {
				i += 2
				for i < len(src) && src[i] != '\n' {
					i++
				}
				if i < len(src) && src[i] == '\n' {
					noComments = append(noComments, '\n')
				}
				continue
			}
			if src[i+1] == '*' {
				i += 2
				for i+1 < len(src) && !(src[i] == '*' && src[i+1] == '/') {
					if src[i] == '\n' {
						noComments = append(noComments, '\n')
					}
					i++
				}
				i++ // skip closing '/'
				continue
			}
		}
		noComments = append(noComments, ch)
	}

	// Pass 2: strip trailing commas before '}' or ']'.
	out := make([]byte, 0, len(noComments))
	inStr = false
	escaped = false
	for i := 0; i < len(noComments); i++ {
		ch := noComments[i]
		if inStr {
			out = append(out, ch)
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inStr = false
			}
			continue
		}
		if ch == '"' {
			inStr = true
			out = append(out, ch)
			continue
		}
		if ch == ',' {
			j := i + 1
			for j < len(noComments) && (noComments[j] == ' ' || noComments[j] == '\t' || noComments[j] == '\r' || noComments[j] == '\n') {
				j++
			}
			if j < len(noComments) && (noComments[j] == '}' || noComments[j] == ']') {
				continue
			}
		}
		out = append(out, ch)
	}
	return out
}
