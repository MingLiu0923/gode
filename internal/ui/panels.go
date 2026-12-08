package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/plugins/loading"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"gode/internal/config"
	"gode/internal/dap"
	"gode/internal/gotools"
	"gode/internal/keymap"
	"gode/internal/theme"
)

const (
	bottomGitLog   = 0
	bottomTerminal = 1
	bottomDebug    = 2
	bottomProblems = 3
	bottomTests    = 4
	bottomProfiler = 5
	bottomMCP      = 6
	bottomUsages   = 7
	bottomLogs     = 8
)

type evalHistoryItem struct {
	Expr   string
	Output string
	IsErr  bool
}

type termSession struct {
	id                 int
	name               string
	shellPath          string
	venvName           string
	term               *terminal.Terminal
	err                string
	appliedTheme       theme.ID
	appliedDark        bool
	appliedFont        string
	appliedSize        float32
	appliedWeight      int
	appliedThicken     bool
	appliedCursorStyle string
	appliedCursorBlink bool
	lastSearchQuery    string
	searchTarget       bool
	viewHandle         ui.Handle
	searchHandle       ui.Handle
}

type shellProfile struct {
	Name string
	Path string
}

type detectedRunConfigsCacheEntry struct {
	configs   []config.RunConfig
	checkedAt time.Time
}

var (
	detectedRunConfigsMu    sync.Mutex
	detectedRunConfigsCache = map[string]detectedRunConfigsCacheEntry{}
)

func terminalFontWeight(weight string) int {
	switch strings.ToLower(strings.TrimSpace(weight)) {
	case "medium":
		return 500
	case "semibold":
		return 600
	case "bold":
		return 700
	default:
		return 400
	}
}

func terminalCursorStyle(style string) terminal.CursorStyle {
	switch strings.ToLower(strings.TrimSpace(style)) {
	case "block":
		return terminal.CursorBlock
	case "underline":
		return terminal.CursorUnderline
	default:
		return terminal.CursorBar
	}
}

func terminalCursorDECSCUSR(style string, blink bool) string {
	var code int
	switch strings.ToLower(strings.TrimSpace(style)) {
	case "block":
		if blink {
			code = 1
		} else {
			code = 2
		}
	case "underline":
		if blink {
			code = 3
		} else {
			code = 4
		}
	default: // "bar"
		if blink {
			code = 5
		} else {
			code = 6
		}
	}
	return fmt.Sprintf("\x1b[%d q", code)
}

func (a *App) terminalFontSpec(p theme.Palette) terminal.Font {
	size := a.cfg.FontSize
	if size < 10 || size > 24 {
		size = 13
	}
	fam := strings.TrimSpace(a.cfg.FontFamily)
	if fam == "" {
		fam = "JetBrains Mono, Menlo, monospace"
	} else if !strings.Contains(strings.ToLower(fam), "monospace") {
		fam += ", Menlo, monospace"
	}
	return terminal.Font{
		Family:     fam,
		Size:       size,
		Weight:     terminalFontWeight(a.cfg.TerminalFontWeight),
		LineHeight: 1.24,
		Thicken:    a.cfg.FontThicken,
	}
}

func (a *App) terminalSpawnPalette() theme.Palette {
	sysDark := true
	if strings.EqualFold(strings.TrimSpace(a.cfg.ThemeMode), "light") {
		sysDark = false
	}
	if a.cfg.Theme != "" && a.cfg.Theme != a.lastSyncedTheme {
		return theme.Resolve(a.cfg.Theme, sysDark)
	}
	return theme.Resolve(theme.ID(a.cfg.EffectiveTheme(sysDark)), sysDark)
}

func (a *App) syncTerminalAppearance(sess *termSession, p theme.Palette) {
	if sess == nil || sess.term == nil {
		return
	}
	if sess.appliedTheme != p.ID || sess.appliedDark != p.Dark {
		tt := p.BuildTerminalTheme()
		sess.term.SetTheme(tt, tt)
		sess.term.SetMinimumContrast(1.25)
		sess.appliedTheme = p.ID
		sess.appliedDark = p.Dark
	}
	font := a.terminalFontSpec(p)
	if sess.appliedFont != font.Family ||
		sess.appliedSize != font.Size ||
		sess.appliedWeight != font.Weight ||
		sess.appliedThicken != font.Thicken {
		sess.term.SetFont(font)
		sess.appliedFont = font.Family
		sess.appliedSize = font.Size
		sess.appliedWeight = font.Weight
		sess.appliedThicken = font.Thicken
	}
	curStyle := strings.ToLower(strings.TrimSpace(a.cfg.TerminalCursorStyle))
	if curStyle == "" {
		curStyle = "bar"
	}
	curBlink := a.cfg.TerminalCursorBlink
	if sess.appliedCursorStyle != curStyle || sess.appliedCursorBlink != curBlink {
		if sess.appliedCursorStyle != "" {
			sess.term.Feed([]byte(terminalCursorDECSCUSR(curStyle, curBlink)))
		}
		sess.appliedCursorStyle = curStyle
		sess.appliedCursorBlink = curBlink
	}
}

func (a *App) openTerminalLink(link, baseDir string) bool {
	raw := strings.TrimSpace(link)
	if raw == "" || strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
		return false
	}
	pathPart := raw
	line, col := 1, 1
	// Parse trailing :line[:col]
	if parts := strings.Split(raw, ":"); len(parts) >= 2 {
		if n, err := strconv.Atoi(parts[len(parts)-1]); err == nil && n > 0 {
			if len(parts) >= 3 {
				if ln, err2 := strconv.Atoi(parts[len(parts)-2]); err2 == nil && ln > 0 {
					pathPart = strings.Join(parts[:len(parts)-2], ":")
					line, col = ln, n
				}
			}
			if pathPart == raw {
				pathPart = strings.Join(parts[:len(parts)-1], ":")
				line = n
			}
		}
	}
	abs := pathPart
	if !filepath.IsAbs(abs) {
		if baseDir != "" {
			abs = filepath.Join(baseDir, pathPart)
		} else if resolved := a.resolveTreeAbsPath(pathPart); resolved != "" {
			if _, err := os.Stat(resolved); err == nil {
				abs = resolved
			} else {
				abs = filepath.Join(a.activeProjectRoot(), pathPart)
			}
		} else {
			abs = filepath.Join(a.activeProjectRoot(), pathPart)
		}
	}
	abs = filepath.Clean(abs)
	if _, err := a.eng.GetOrOpenDocument(abs); err != nil {
		return false
	}
	a.navigateTo(abs, line, col)
	return true
}

func detectAvailableShells(defaultShell string) []shellProfile {
	var candidates []string
	if ds := strings.TrimSpace(defaultShell); ds != "" {
		candidates = append(candidates, ds)
	}
	if envShell := strings.TrimSpace(os.Getenv("SHELL")); envShell != "" {
		candidates = append(candidates, envShell)
	}
	if runtime.GOOS == "windows" {
		for _, bin := range []string{"pwsh.exe", "powershell.exe", "cmd.exe", "nu.exe", "bash.exe"} {
			if p, err := exec.LookPath(bin); err == nil {
				candidates = append(candidates, p)
			}
		}
		if comspec := strings.TrimSpace(os.Getenv("COMSPEC")); comspec != "" {
			candidates = append(candidates, comspec)
		}
	} else {
		candidates = append(candidates,
			"/bin/zsh",
			"/opt/homebrew/bin/zsh",
			"/usr/local/bin/zsh",
			"/bin/bash",
			"/opt/homebrew/bin/bash",
			"/usr/local/bin/bash",
			"/opt/homebrew/bin/fish",
			"/usr/local/bin/fish",
			"/usr/bin/fish",
			"/opt/homebrew/bin/nu",
			"/usr/local/bin/nu",
			"/usr/bin/nu",
			"/opt/homebrew/bin/pwsh",
			"/usr/local/bin/pwsh",
			"/usr/bin/pwsh",
			"/bin/sh",
		)
		for _, bin := range []string{"zsh", "bash", "fish", "nu", "pwsh"} {
			if p, err := exec.LookPath(bin); err == nil {
				candidates = append(candidates, p)
			}
		}
	}

	seenPath := make(map[string]bool, len(candidates))
	out := make([]shellProfile, 0, 8)
	for _, raw := range candidates {
		cleaned := strings.TrimSpace(raw)
		if cleaned == "" {
			continue
		}
		if !filepath.IsAbs(cleaned) {
			if looked, err := exec.LookPath(cleaned); err == nil {
				cleaned = looked
			} else {
				continue
			}
		}
		cleaned = filepath.Clean(cleaned)
		if seenPath[cleaned] {
			continue
		}
		info, err := os.Stat(cleaned)
		if err != nil || info.IsDir() {
			continue
		}
		seenPath[cleaned] = true
		name := strings.TrimSuffix(filepath.Base(cleaned), ".exe")
		out = append(out, shellProfile{Name: name, Path: cleaned})
	}
	return out
}

func detectProjectVenv(dirs ...string) (venvDir, binDir, label string) {
	seen := make(map[string]bool, len(dirs))
	for _, dir := range dirs {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		clean := filepath.Clean(dir)
		if seen[clean] {
			continue
		}
		seen[clean] = true
		for _, name := range []string{".venv", "venv"} {
			cand := filepath.Join(clean, name)
			info, err := os.Stat(cand)
			if err != nil || !info.IsDir() {
				continue
			}
			if runtime.GOOS == "windows" {
				scriptsDir := filepath.Join(cand, "Scripts")
				for _, act := range []string{"activate", "activate.bat", "Activate.ps1"} {
					if fi, err := os.Stat(filepath.Join(scriptsDir, act)); err == nil && !fi.IsDir() {
						return cand, scriptsDir, name
					}
				}
			} else {
				bDir := filepath.Join(cand, "bin")
				if fi, err := os.Stat(filepath.Join(bDir, "activate")); err == nil && !fi.IsDir() {
					return cand, bDir, name
				}
			}
		}
	}
	return "", "", ""
}

func buildVenvEnv(venvDir, binDir string) []string {
	if venvDir == "" || binDir == "" {
		return nil
	}
	sep := string(os.PathListSeparator)
	curPath := os.Getenv("PATH")
	var newPath string
	if curPath == "" {
		newPath = binDir
	} else if strings.HasPrefix(curPath, binDir+sep) || curPath == binDir {
		newPath = curPath
	} else {
		newPath = binDir + sep + curPath
	}
	return []string{
		"VIRTUAL_ENV=" + venvDir,
		"PATH=" + newPath,
	}
}

func resolveShellCommand(shellPath string) (resolved string, cmd []string) {
	raw := strings.TrimSpace(shellPath)
	if raw == "" {
		return "", nil
	}
	if !filepath.IsAbs(raw) {
		if looked, err := exec.LookPath(raw); err == nil {
			raw = looked
		} else {
			return "", nil
		}
	}
	cleaned := filepath.Clean(raw)
	info, err := os.Stat(cleaned)
	if err != nil || info.IsDir() {
		return "", nil
	}
	base := strings.ToLower(strings.TrimSuffix(filepath.Base(cleaned), ".exe"))
	switch base {
	case "zsh", "bash", "fish":
		return cleaned, []string{cleaned, "-l"}
	default:
		return cleaned, []string{cleaned}
	}
}

func (a *App) defaultShellBaseName() string {
	shellPath := strings.TrimSpace(a.cfg.DefaultShell)
	if shellPath == "" {
		shellPath = strings.TrimSpace(os.Getenv("SHELL"))
	}
	if shellPath == "" {
		switch runtime.GOOS {
		case "windows":
			return "pwsh"
		case "darwin":
			return "zsh"
		default:
			return "sh"
		}
	}
	base := strings.TrimSuffix(filepath.Base(shellPath), ".exe")
	if base == "" || base == "." {
		return "zsh"
	}
	return base
}

func (a *App) spawnTerminalSession(name string) *termSession {
	return a.spawnTerminalSessionInDir(name, a.activeProjectRoot())
}

func (a *App) spawnTerminalSessionInDir(name, dir string) *termSession {
	return a.spawnTerminalSessionWithShell(name, dir, "")
}

func (a *App) spawnTerminalSessionWithShell(name, dir, shellPath string) *termSession {
	return a.spawnTerminalSessionOpts(name, dir, shellPath, false)
}

func (a *App) spawnTerminalSessionOpts(name, dir, shellPath string, forceVenv bool) *termSession {
	a.nextTermSeq++
	id := a.nextTermSeq
	rootDir := ""
	if a.eng != nil {
		rootDir = a.activeProjectRoot()
	}
	if dir == "" {
		dir = rootDir
	}

	effectiveShell := strings.TrimSpace(shellPath)
	if effectiveShell == "" {
		effectiveShell = strings.TrimSpace(a.cfg.DefaultShell)
	}
	resolvedShell, cmd := resolveShellCommand(effectiveShell)

	baseName := a.defaultShellBaseName()
	if resolvedShell != "" {
		if b := strings.TrimSuffix(filepath.Base(resolvedShell), ".exe"); b != "" && b != "." {
			baseName = b
		}
	}

	var extraEnv []string
	var venvName string
	if forceVenv || a.cfg.TerminalShellIntegration {
		if venvDir, binDir, vLabel := detectProjectVenv(dir, rootDir); venvDir != "" {
			extraEnv = append(extraEnv, buildVenvEnv(venvDir, binDir)...)
			venvName = vLabel
		}
	}
	if prompt := strings.TrimSpace(a.cfg.TerminalPrompt); prompt != "" {
		extraEnv = append(extraEnv, "PS1="+a.cfg.TerminalPrompt)
	}

	if name == "" {
		if forceVenv && venvName != "" {
			name = baseName + " · " + venvName
		} else {
			exists := false
			for _, s := range a.termSessions {
				if s.name == baseName {
					exists = true
					break
				}
			}
			if !exists {
				name = baseName
			} else {
				name = fmt.Sprintf("%s %d", baseName, id)
			}
		}
	}

	p := a.terminalSpawnPalette()
	termTheme := p.BuildTerminalTheme()
	font := a.terminalFontSpec(p)
	curStyleName := strings.ToLower(strings.TrimSpace(a.cfg.TerminalCursorStyle))
	if curStyleName == "" {
		curStyleName = "bar"
	}
	curBlink := a.cfg.TerminalCursorBlink

	sess := &termSession{
		id:                 id,
		name:               name,
		shellPath:          resolvedShell,
		venvName:           venvName,
		appliedTheme:       p.ID,
		appliedDark:        p.Dark,
		appliedFont:        font.Family,
		appliedSize:        font.Size,
		appliedWeight:      font.Weight,
		appliedThicken:     font.Thicken,
		appliedCursorStyle: curStyleName,
		appliedCursorBlink: curBlink,
	}
	term, err := terminal.New(terminal.Options{
		Command:          cmd,
		Dir:              dir,
		Env:              extraEnv,
		ShellIntegration: a.cfg.TerminalShellIntegration,
		Theme:            termTheme,
		DarkTheme:        termTheme,
		Font:             font,
		Cursor:           terminalCursorStyle(curStyleName),
		NoBlink:          !curBlink,
		OpenLink: func(link string) bool {
			return a.openTerminalLink(link, dir)
		},
		OnSearch: func(terminal.SearchStatus) {
			if a.win != nil {
				a.win.Invalidate()
			}
		},
		OnExit: func(int) {
			if a.win != nil {
				a.win.Update(func() {
					a.closeTerminalSession(id)
				})
			}
		},
	})
	if err != nil {
		sess.err = err.Error()
	} else {
		term.SetMinimumContrast(1.25)
		sess.term = term
	}
	a.termSessions = append(a.termSessions, sess)
	a.activeTermID = id
	return sess
}

func (a *App) findTermSession(id int) *termSession {
	if id == 0 {
		return nil
	}
	for _, s := range a.termSessions {
		if s.id == id {
			return s
		}
	}
	return nil
}

func (a *App) ensureTerminalSession() *termSession {
	if s := a.findTermSession(a.activeTermID); s != nil {
		return s
	}
	if len(a.termSessions) > 0 {
		a.activeTermID = a.termSessions[0].id
		return a.termSessions[0]
	}
	return a.spawnTerminalSession(a.defaultShellBaseName())
}

func (a *App) closeTerminalSession(id int) {
	for i, s := range a.termSessions {
		if s.id == id {
			if s.term != nil {
				_ = s.term.Close()
			}
			a.termSessions = append(a.termSessions[:i], a.termSessions[i+1:]...)
			if a.termSplitID == id {
				a.termSplitID = 0
				a.termSplitOpen = false
			}
			if a.activeTermID == id {
				if a.termSplitOpen && a.termSplitID != 0 && a.findTermSession(a.termSplitID) != nil {
					a.activeTermID = a.termSplitID
					a.termSplitID = 0
					a.termSplitOpen = false
				} else if len(a.termSessions) > 0 {
					a.activeTermID = a.termSessions[len(a.termSessions)-1].id
				} else {
					a.activeTermID = 0
				}
			}
			if len(a.termSessions) < 2 {
				a.termSplitOpen = false
				a.termSplitID = 0
			}
			return
		}
	}
}

func (a *App) closeOtherTerminals(keepID int) {
	var kept []*termSession
	for _, s := range a.termSessions {
		if s.id == keepID {
			kept = append(kept, s)
		} else if s.term != nil {
			_ = s.term.Close()
		}
	}
	a.termSessions = kept
	a.activeTermID = keepID
	a.termSplitOpen = false
	a.termSplitID = 0
}

func (a *App) closeAllTerminals() {
	for _, s := range a.termSessions {
		if s.term != nil {
			_ = s.term.Close()
		}
	}
	a.termSessions = nil
	a.activeTermID = 0
	a.termSplitOpen = false
	a.termSplitID = 0
	a.termSearchOpen = false
	a.termSearchQuery = ""
}

func (a *App) toggleTerminalSplit() {
	if a.termSplitOpen {
		a.termSplitOpen = false
		return
	}
	primary := a.ensureTerminalSession()
	a.termSplitOpen = true
	if primary == nil {
		return
	}
	if sec := a.findTermSession(a.termSplitID); sec != nil && sec.id != primary.id {
		return
	}
	prevActive := primary.id
	sec := a.spawnTerminalSession("")
	a.termSplitID = sec.id
	a.activeTermID = prevActive
}

func (a *App) closeTerminalSearch() {
	a.termSearchOpen = false
	for _, s := range a.termSessions {
		if s.term != nil {
			s.term.EndSearch()
		}
		s.lastSearchQuery = ""
	}
}

func (a *App) cachedDetectedRunConfigs() []config.RunConfig {
	root := ""
	if a.eng != nil {
		root = strings.TrimSpace(a.eng.RootDir())
	}
	if root == "" {
		return nil
	}
	detectedRunConfigsMu.Lock()
	entry, ok := detectedRunConfigsCache[root]
	detectedRunConfigsMu.Unlock()
	if ok && time.Since(entry.checkedAt) < 5*time.Second {
		return entry.configs
	}
	cfgs := config.DetectProjectRunConfigs(root)
	detectedRunConfigsMu.Lock()
	detectedRunConfigsCache[root] = detectedRunConfigsCacheEntry{
		configs:   cfgs,
		checkedAt: time.Now(),
	}
	detectedRunConfigsMu.Unlock()
	return cfgs
}

func (a *App) mergedRunConfigs() []config.RunConfig {
	detected := a.cachedDetectedRunConfigs()
	out := make([]config.RunConfig, 0, len(a.runConfigs.Configs)+len(detected))
	seen := make(map[string]bool, len(a.runConfigs.Configs)+len(detected))
	for _, rc := range a.runConfigs.Configs {
		out = append(out, rc)
		seen[rc.Name] = true
	}
	for _, rc := range detected {
		if !seen[rc.Name] {
			out = append(out, rc)
			seen[rc.Name] = true
		}
	}
	return out
}

func (a *App) selectedTerminalRunConfig(all []config.RunConfig) (config.RunConfig, bool) {
	if len(all) == 0 {
		return config.RunConfig{}, false
	}
	if active := strings.TrimSpace(a.runConfigs.Active); active != "" {
		for _, rc := range all {
			if rc.Name == active {
				return rc, true
			}
		}
	}
	return all[0], true
}

func (a *App) runCommandInTerminal(title, cmdLine, workDir string) *termSession {
	a.showBottom = true
	a.bottomTab = bottomTerminal
	if workDir == "" && a.eng != nil {
		workDir = a.activeProjectRoot()
	}
	if strings.TrimSpace(title) == "" {
		title = "run"
	}
	sess := a.spawnTerminalSessionInDir(title, workDir)
	trimmed := strings.TrimSpace(cmdLine)
	if trimmed != "" && sess != nil && sess.term != nil {
		line := trimmed + "\n"
		go func(t *terminal.Terminal, cmd string) {
			time.Sleep(180 * time.Millisecond)
			t.Send([]byte(cmd))
		}(sess.term, line)
	}
	if trimmed != "" {
		a.statusMsg = a.tr("正在终端运行: ", "Running in terminal: ") + trimmed
	}
	return sess
}

func (a *App) runTaskInTerminal(rc config.RunConfig) {
	workDir := ""
	if a.eng != nil {
		workDir = a.eng.RootDir()
	}
	if wd := rc.EffectiveWorkDir(); wd != "" {
		if filepath.IsAbs(wd) {
			workDir = wd
		} else if workDir != "" {
			workDir = filepath.Join(workDir, wd)
		} else {
			workDir = wd
		}
	}
	rcCopy := rc
	kind := rcCopy.EffectiveKind()
	// Same rule as DebugLaunch: add -mod=readonly for an out-of-sync vendor/ unless the
	// user already chose a -mod= mode, keeping any other build flags.
	if (kind == "go-run" || kind == "go-test" || kind == "go-build") &&
		!strings.Contains(rcCopy.BuildFlags, "-mod=") &&
		a.eng != nil && a.eng.UsesModReadonly() {
		rcCopy.BuildFlags = strings.TrimSpace(strings.TrimSpace(rcCopy.BuildFlags) + " -mod=readonly")
	}
	title := strings.TrimSpace(rc.Name)
	if title == "" {
		title = "run"
	}
	a.runCommandInTerminal(title, rcCopy.ShellCommand(), workDir)
}

func (a *App) terminalSearchTarget(c *ui.Context, primary, secondary *termSession, isSplit bool) *termSession {
	if primary != nil && primary.viewHandle.FocusWithin(c) {
		primary.searchTarget = true
		if secondary != nil {
			secondary.searchTarget = false
		}
	} else if isSplit && secondary != nil && secondary.viewHandle.FocusWithin(c) {
		secondary.searchTarget = true
		if primary != nil {
			primary.searchTarget = false
		}
	}
	if isSplit && secondary != nil && secondary.searchTarget {
		return secondary
	}
	return primary
}

// bottomDrawerView renders Winc's floating Dockable Panel Island Card.
// When Terminal is active, renders Winc's pure minimalist 32px zero-divider
// Terminal Island; secondary tool panels render a refined compact tool header.
func (a *App) bottomDrawerView(c *ui.Context, p theme.Palette) {
	diags, _ := a.eng.Diagnostics(context.Background(), "")
	dbg, _ := a.eng.DebugState(context.Background())

	ui.Column(c.Key("panel-card")).Fill().Background(p.CardBg).Radius(theme.RadiusIsland).
		BorderWidth(1).BorderColor(p.Border).Clip().Children(func() {
		if a.bottomTab == bottomTerminal {
			a.terminalIslandView(c, p, diags, dbg)
			return
		}

		a.toolDrawerHeaderView(c, p, diags, dbg)

		switch a.bottomTab {
		case bottomGitLog:
			a.gitLogPanelView(c, p)
		case bottomDebug:
			a.debugPanelView(c, p, dbg)
		case bottomProblems:
			a.problemsPanelView(c, p, diags)
		case bottomTests:
			a.testsPanelView(c, p)
		case bottomProfiler:
			a.profilerPanelView(c, p)
		case bottomMCP:
			a.mcpPanelView(c, p)
		case bottomUsages:
			a.usagesPanelView(c, p)
		case bottomLogs:
			a.logsPanelView(c, p)
		}
	})
}

func (a *App) resolveSplitSessions() (primary, secondary *termSession, isSplit bool) {
	primary = a.ensureTerminalSession()
	if a.termSplitOpen && primary != nil {
		secondary = a.findTermSession(a.termSplitID)
		if secondary == nil || secondary.id == primary.id {
			for _, s := range a.termSessions {
				if s.id != primary.id {
					secondary = s
					break
				}
			}
		}
		isSplit = secondary != nil && secondary.id != primary.id
	}
	return primary, secondary, isSplit
}

func (a *App) terminalIslandView(c *ui.Context, p theme.Palette, diags []engineDiagnostic, dbg *dap.Snapshot) {
	primary, secondary, isSplit := a.resolveSplitSessions()
	searchTarget := a.terminalSearchTarget(c, primary, secondary, isSplit)

	termRoot := ui.Column(c.Key("term-island-root")).Fill()
	if termRoot.Shortcut(ui.Cmd, ui.KeyF) {
		wasOpen := a.termSearchOpen
		a.termSearchOpen = true
		a.findBarOpen = false
		if searchTarget != nil {
			if wasOpen {
				searchTarget.searchHandle.Focus(c)
				searchTarget.searchHandle.SelectAll(c)
			}
			if searchTarget.term != nil && a.termSearchQuery != "" {
				searchTarget.term.Search(a.termSearchQuery)
				searchTarget.lastSearchQuery = a.termSearchQuery
			}
		}
	}
	if a.termSearchOpen {
		if termRoot.Shortcut(0, ui.KeyEscape) {
			a.closeTerminalSearch()
			if searchTarget != nil && searchTarget.term != nil {
				searchTarget.viewHandle.Focus(c)
			}
		}
		if termRoot.Shortcut(ui.Cmd, ui.KeyG) && searchTarget != nil && searchTarget.term != nil {
			searchTarget.term.SearchNext()
		}
		if termRoot.Shortcut(ui.Cmd|ui.Shift, ui.KeyG) && searchTarget != nil && searchTarget.term != nil {
			searchTarget.term.SearchPrevious()
		}
	}

	termRoot.Children(func() {
		a.terminalHeaderView(c, p, diags, dbg, primary, secondary, isSplit, searchTarget)
		a.terminalPanelView(c, p)
	})
}

func (a *App) terminalHeaderView(c *ui.Context, p theme.Palette, diags []engineDiagnostic, dbg *dap.Snapshot, primary, secondary *termSession, isSplit bool, searchTarget *termSession) {
	allRunConfigs := a.mergedRunConfigs()
	activeRC, hasRC := a.selectedTerminalRunConfig(allRunConfigs)
	errs, warns := a.eng.DiagnosticCounts()
	pendingPerm := a.eng.PendingPermission()
	hasDebugPause := dbg != nil && dbg.State == "paused"
	hasActiveRun := a.testRunning || a.isProfilingActive() || (dbg != nil && dbg.State == "running")

	// Pure Winc 32px Terminal Header with zero bottom divider line (seamless CardBg)
	ui.Row(c.Key("term-hdr")).Height(32).FillWidth().Padding(0, 8).Gap(6).
		AlignItems(ui.Center).Children(func() {
		// Left: Compact terminal session pills + "+" + "⌄" shell profile picker
		ui.ScrollHorizontal(c.Key("term-pills-scroll")).Grow(1).MinWidth(0).FillHeight().
			Gap(3).AlignItems(ui.Center).Children(func() {
			var activateID, closeID, closeOthersID, splitWithID int
			var clearSess *termSession

			for _, s := range a.termSessions {
				sess := s
				isPrimary := sess.id == a.activeTermID
				isSecondary := isSplit && secondary != nil && sess.id == secondary.id

				pill := ui.Row(c.Key(fmt.Sprintf("tpill:%d", sess.id))).Height(24).Shrink(0).
					Gap(5).AlignItems(ui.Center).Radius(6).
					Cursor(ui.CursorPointer).Transition(theme.HoverTransition())

				tip := sess.name
				if sess.term != nil {
					if liveTitle := strings.TrimSpace(sess.term.Title()); liveTitle != "" {
						tip = liveTitle
					}
				}
				if sess.venvName != "" {
					tip += " (" + sess.venvName + ")"
				}
				pill.Label(tip)

				hovered := pill.Hovered()
				showClose := isPrimary || isSecondary || hovered
				if showClose {
					pill.Padding(0, 5, 0, 8)
				} else {
					pill.Padding(0, 8)
				}
				if isPrimary {
					pill.Background(p.TabFill)
					if !p.Dark {
						pill.BorderWidth(1).BorderColor(p.TabEdge.Alpha(0.32))
					}
				} else if isSecondary {
					pill.Background(p.CurrentFile)
				} else if hovered {
					pill.Background(p.Hover)
				}

				var pillClosed bool
				pill.Children(func() {
					icCol := p.TextDim
					if isPrimary {
						icCol = p.Accent
					} else if isSecondary {
						icCol = p.TextMuted
					} else if hovered {
						icCol = p.TextMuted
					}
					theme.DrawIcon(c, theme.IconTerm, 11, icCol)

					lbl := ui.Text(c, sess.name).FontSize(11.5).MaxWidth(136).SingleLine().Ellipsis("…")
					if isPrimary {
						lbl.Bold().TextColor(p.Text)
					} else if isSecondary {
						lbl.TextColor(p.Text)
					} else {
						lbl.TextColor(p.TextMuted)
					}

					if sess.venvName != "" && !strings.Contains(sess.name, sess.venvName) {
						ui.Text(c, sess.venvName).FontSize(9.5).TextColor(p.GitAdd)
					}

					if showClose {
						cb := ui.Row(c.Key(fmt.Sprintf("tpill-close:%d", sess.id))).Width(16).Height(16).
							Center().Radius(4).Cursor(ui.CursorPointer).Transition(theme.HoverTransition())
						cbHovered := cb.Hovered()
						if cbHovered {
							cb.Background(p.Hover)
						}
						cb.Children(func() {
							xCol := p.TextMuted
							if cbHovered {
								xCol = p.Text
							}
							theme.DrawIcon(c, theme.IconClose, 9, xCol)
						})
						if cb.Clicked() {
							pillClosed = true
							closeID = sess.id
						}
					}
				})

				pill.ContextMenu(func(m *ui.Menu) {
					if m.Item(a.tr("新建终端", "New Terminal")).Chosen() {
						a.spawnTerminalSession("")
					}
					if m.Item(a.tr("在拆分窗格中打开", "Open in Split Pane")).Disabled(isSecondary).Chosen() {
						splitWithID = sess.id
					}
					if m.Item(a.tr("清空终端", "Clear Terminal")).Disabled(sess.term == nil).Chosen() {
						clearSess = sess
					}
					m.Separator()
					if m.Item(a.tr("关闭此终端", "Close Terminal")).Danger().Chosen() {
						closeID = sess.id
					}
					if m.Item(a.tr("关闭其他终端", "Close Other Terminals")).Disabled(len(a.termSessions) <= 1).Chosen() {
						closeOthersID = sess.id
					}
				})

				if pill.Clicked() && !pillClosed {
					activateID = sess.id
				}
			}

			if clearSess != nil && clearSess.term != nil {
				clearSess.term.ClearScreen()
				clearSess.term.ClearScrollback()
			}
			if splitWithID > 0 {
				if splitWithID == a.activeTermID {
					a.toggleTerminalSplit()
				} else {
					a.termSplitID = splitWithID
					a.termSplitOpen = true
				}
			}
			if closeOthersID > 0 {
				a.closeOtherTerminals(closeOthersID)
			}
			if closeID > 0 {
				wasLast := len(a.termSessions) <= 1
				a.closeTerminalSession(closeID)
				if wasLast {
					a.showBottom = false
					a.panelMax = false
				}
			} else if activateID > 0 {
				if isSplit && secondary != nil && activateID == secondary.id {
					secondary.viewHandle.Focus(c)
				} else {
					a.activeTermID = activateID
					if s := a.findTermSession(activateID); s != nil && s.term != nil {
						s.viewHandle.Focus(c)
					}
				}
			}

			// Borderless "+" button right beside the last session pill
			if wincIconBtn(c, p, "term-hdr-add", theme.IconPlus, 22, false, false, a.tr("新建终端", "New Terminal")) {
				a.spawnTerminalSession("")
			}

			// Borderless "⌄" Shell Profile Picker (detected system shells + Python .venv)
			shellBtn := ui.Row(c.Key("term-shell-picker")).Width(20).Height(22).Shrink(0).
				Center().Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
				Transition(theme.HoverTransition()).Label(a.tr("选择 Shell 配置文件", "Select Shell Profile"))
			shellFG := p.TextMuted
			if shellBtn.Hovered() {
				shellBtn.Background(p.Hover)
				shellFG = p.Text
			}
			shellBtn.Children(func() {
				theme.DrawIcon(c, theme.IconChevD, 10, shellFG)
			})
			shellBtn.PopoverMenuButton(func(m *ui.Menu) {
				shells := detectAvailableShells(a.cfg.DefaultShell)
				defPath := ""
				if resolved, _ := resolveShellCommand(a.cfg.DefaultShell); resolved != "" {
					defPath = resolved
				} else if resolved, _ := resolveShellCommand(os.Getenv("SHELL")); resolved != "" {
					defPath = resolved
				}
				projRoot := a.activeProjectRoot()
				for _, sh := range shells {
					prof := sh
					it := m.Item(prof.Name).Subtitle(prof.Path)
					if defPath != "" && prof.Path == defPath {
						it.Trailing(a.tr("默认", "Default"))
					}
					if it.Chosen() {
						a.spawnTerminalSessionWithShell(prof.Name, projRoot, prof.Path)
					}
				}
				if venvDir, _, venvLabel := detectProjectVenv(projRoot); venvDir != "" {
					m.Separator()
					if m.Item(fmt.Sprintf("Python (%s)", venvLabel)).
						Subtitle(venvDir).
						Trailing(a.tr("虚拟环境", "venv")).
						Chosen() {
						a.spawnTerminalSessionOpts("", projRoot, "", true)
					}
				}
				m.Separator()
				if m.Item(a.tr("拆分终端", "Split Terminal")).Chosen() {
					a.toggleTerminalSplit()
				}
				if m.Item(a.tr("清空当前终端", "Clear Active Terminal")).
					Disabled(primary == nil || primary.term == nil).Chosen() {
					primary.term.ClearScreen()
					primary.term.ClearScrollback()
				}
			})
		})

		// Right: Compact Run Config chip + green ▶ + Tools ⌄ + Find + Split + Max + Dock + Collapse ⌄
		ui.Row(c.Key("term-hdr-right")).Gap(2).AlignItems(ui.Center).Shrink(0).Children(func() {
			// Compact Run Configuration dropdown chip
			runLabel := a.tr("运行", "Run")
			if hasRC {
				runLabel = activeRC.Name
			}
			rcBtn := ui.Row(c.Key("term-runcfg-picker")).Height(22).Padding(0, 6).Gap(4).
				AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
				Transition(theme.HoverTransition()).Label(a.tr("选择运行配置", "Select Run Configuration"))
			rcFG := p.TextMuted
			if rcBtn.Hovered() {
				rcBtn.Background(p.Hover)
				rcFG = p.Text
			}
			rcBtn.Children(func() {
				ui.Text(c, runLabel).FontSize(11.5).TextColor(rcFG).MaxWidth(132).SingleLine().Ellipsis("…")
				theme.DrawIcon(c, theme.IconChevD, 9.5, p.TextDim)
			})
			rcBtn.PopoverMenuButton(func(m *ui.Menu) {
				// Put Edit / New actions at the very top (GoLand style) so they are
				// always immediately visible even when a repo has many auto-detected targets.
				if hasRC {
					editCurLabel := fmt.Sprintf(a.tr("编辑「%s」…", "Edit %q…"), activeRC.Name)
					if m.Item(editCurLabel).Chosen() {
						a.openRunConfigForEdit(activeRC)
					}
				}
				if m.Item(a.tr("编辑全部运行与调试配置…", "Edit Run / Debug Configurations…")).Chosen() {
					a.openRunConfigModal(nil)
				}
				if m.Item(a.tr("+ 新建运行/调试配置…", "+ New Run / Debug Configuration…")).Chosen() {
					a.newRunConfig()
				}
				m.Separator()
				if len(allRunConfigs) == 0 {
					m.Item(a.tr("未检测到项目任务", "No project tasks detected")).Disabled(true)
				} else {
					for _, item := range allRunConfigs {
						rc := item
						it := m.Item(rc.Name).Subtitle(rc.ShellCommand()).Checked(hasRC && rc.Name == activeRC.Name)
						if rc.AutoDetected {
							it.Trailing(a.tr("自动", "Auto"))
						}
						if it.Chosen() {
							a.runConfigs.Active = rc.Name
							if !rc.AutoDetected {
								a.persistRunConfigs()
							}
						}
					}
				}
			}, ui.PopoverMenuButtonOptions{At: ui.AnchorBottomEnd, Self: ui.AnchorTopEnd})

			// Crisp green ▶ Run button
			runTip := a.tr("运行项目", "Run Project")
			if hasRC {
				runTip = a.tr("运行: ", "Run: ") + activeRC.Name
			}
			if wincColoredIconBtn(c, p, "term-run-play", theme.IconPlay, 22, p.GitAdd, runTip) {
				if hasRC {
					a.runTaskInTerminal(activeRC)
				} else {
					a.runMainInTerminal(".")
				}
			}
			// Crisp Debug button right beside ▶ Run for one-click Delve debugging of active config
			if !hasRC || isDelveDebuggable(activeRC) {
				dbgHint := a.shortcutHint(keymap.ActionDebugProject)
				dbgTip := fmt.Sprintf(a.tr("调试项目 (%s)", "Debug Project (%s)"), dbgHint)
				if hasRC {
					dbgTip = a.tr("调试: ", "Debug: ") + activeRC.Name
				}
				if wincColoredIconBtn(c, p, "term-run-debug", theme.IconDebug, 22, p.Accent, dbgTip) {
					if hasRC && isDelveDebuggable(activeRC) {
						a.debugRunConfig(activeRC)
					} else {
						a.debugDefaultProjectAction(a.currentTab())
					}
				}
			}

			// Compact Tools ("工具 ⌄") dropdown button with subtle status dot / spinner
			toolsBtn := ui.Row(c.Key("term-tools-picker")).Height(22).Padding(0, 6).Gap(4).
				AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
				Transition(theme.HoverTransition()).Label(a.tr("切换开发工具面板", "Switch Tool Panel"))
			toolsFG := p.TextMuted
			if toolsBtn.Hovered() {
				toolsBtn.Background(p.Hover)
				toolsFG = p.Text
			}
			toolsBtn.Children(func() {
				if hasActiveRun {
					loading.Arc(c, loading.Options{Size: 10, Color: p.Accent})
				} else if errs > 0 {
					ui.Box(c).Width(5).Height(5).Radius(2.5).Background(p.Error)
				} else if warns > 0 || hasDebugPause || pendingPerm != nil {
					ui.Box(c).Width(5).Height(5).Radius(2.5).Background(p.Warning)
				}
				ui.Text(c, a.tr("工具", "Tools")).FontSize(11).TextColor(toolsFG)
				theme.DrawIcon(c, theme.IconChevD, 9.5, p.TextDim)
			})
			toolsBtn.PopoverMenuButton(func(m *ui.Menu) {
				dbgItem := m.Item(a.tr("调试 (Debug)", "Debug"))
				if dbg != nil && dbg.State != "" && dbg.State != "idle" && dbg.State != "exited" {
					dbgItem.Trailing(dbg.State)
				}
				if dbgItem.Chosen() {
					a.bottomTab = bottomDebug
				}

				probItem := m.Item(a.tr("问题 (Problems)", "Problems"))
				if len(diags) > 0 {
					probItem.Trailing(fmt.Sprintf("%d", len(diags)))
				}
				if probItem.Chosen() {
					a.bottomTab = bottomProblems
				}

				testsItem := m.Item(a.tr("测试 (Tests)", "Tests"))
				if a.testRunning {
					testsItem.Trailing(a.tr("运行中", "Running"))
				} else if rep := a.eng.LastTestReport(); rep != nil && len(rep.Cases) > 0 {
					testsItem.Trailing(fmt.Sprintf("%d/%d", rep.Passed, len(rep.Cases)))
				}
				if testsItem.Chosen() {
					a.bottomTab = bottomTests
				}

				profItem := m.Item(a.tr("性能 (Profiler)", "Profiler"))
				if a.isProfilingActive() {
					profItem.Trailing(a.tr("采样中", "Profiling"))
				}
				if profItem.Chosen() {
					a.bottomTab = bottomProfiler
				}

				mcpLogs := a.eng.MCPActivity()
				mcpItem := m.Item(a.tr("MCP 网关", "MCP"))
				if pendingPerm != nil {
					mcpItem.Trailing(a.tr("待审批", "Pending"))
				} else if len(mcpLogs) > 0 {
					mcpItem.Trailing(fmt.Sprintf("%d", len(mcpLogs)))
				}
				if mcpItem.Chosen() {
					a.bottomTab = bottomMCP
				}

				usagesItem := m.Item(a.tr("用法 (Usages)", "Usages"))
				if len(a.usagesItems) > 0 {
					usagesItem.Trailing(fmt.Sprintf("%d", len(a.usagesItems)))
				}
				if usagesItem.Chosen() {
					a.bottomTab = bottomUsages
				}

				totalLogErrs, unreadLogErrs := a.eng.ErrorLogCount()
				logsItem := m.Item(a.tr("日志 (Logs)", "Logs"))
				if unreadLogErrs > 0 {
					logsItem.Trailing(fmt.Sprintf("%d", unreadLogErrs))
				} else if totalLogErrs > 0 {
					logsItem.Trailing(fmt.Sprintf("%d", totalLogErrs))
				}
				if logsItem.Chosen() {
					a.openLogsPanel("")
				}

				m.Separator()
				gitItem := m.Item(a.tr("Git 日志", "Git Log"))
				if len(a.gitCommits) > 0 {
					gitItem.Trailing(fmt.Sprintf("%d", len(a.gitCommits)))
				}
				if gitItem.Chosen() {
					a.bottomTab = bottomGitLog
					a.refreshGit()
				}
			}, ui.PopoverMenuButtonOptions{At: ui.AnchorBottomEnd, Self: ui.AnchorTopEnd})

			wincSep(c, p)

			// Terminal Find toggle
			if wincIconBtn(c, p, "term-find-btn", theme.IconSearch, 22, a.termSearchOpen, false, a.withShortcutHint(a.tr("在终端中查找", "Find in Terminal"), keymap.ActionFind)) {
				if a.termSearchOpen {
					a.closeTerminalSearch()
					if searchTarget != nil && searchTarget.term != nil {
						searchTarget.viewHandle.Focus(c)
					}
				} else {
					a.termSearchOpen = true
					a.findBarOpen = false
					if searchTarget != nil && searchTarget.term != nil && a.termSearchQuery != "" {
						searchTarget.term.Search(a.termSearchQuery)
						searchTarget.lastSearchQuery = a.termSearchQuery
					}
				}
			}

			// Split Terminal Pane toggle (◫)
			if wincIconBtn(c, p, "term-split-btn", theme.IconSplit, 22, a.termSplitOpen, false, a.tr("拆分终端窗格", "Split Terminal Pane")) {
				a.toggleTerminalSplit()
			}

			// Maximize / Restore
			if wincIconBtn(c, p, "term-panel-max", theme.IconMax, 22, a.panelMax, false, a.tr("最大化 / 还原面板", "Maximize / Restore Panel")) {
				a.panelMax = !a.panelMax
			}

			// Dock Bottom / Dock Right
			dockIc := theme.IconDockR
			if a.cfg.PanelDockRight {
				dockIc = theme.IconPanel
			}
			if wincIconBtn(c, p, "term-panel-dock", dockIc, 22, a.cfg.PanelDockRight, false, a.tr("切换停靠：底部 ↔ 右侧", "Toggle Dock: Bottom ↔ Right")) {
				a.cfg.PanelDockRight = !a.cfg.PanelDockRight
				a.persistSettings()
			}

			// Collapse ⌄
			if wincIconBtn(c, p, "term-panel-collapse", theme.IconChevD, 22, false, false, a.withShortcutHint(a.tr("折叠终端面板", "Collapse Panel"), keymap.ActionToggleBottomPanel)) {
				a.showBottom = false
				a.panelMax = false
			}
		})
	})
}

// toolDrawerHeaderView renders the refined single-row header for secondary tool
// panels (Debug, Problems, Tests, Profiler, MCP, Usages, and legacy Git Log).
func (a *App) toolDrawerHeaderView(c *ui.Context, p theme.Palette, diags []engineDiagnostic, dbg *dap.Snapshot) {
	ui.Row(c.Key("tool-hdr")).Height(34).FillWidth().Padding(0, 8, 0, 8).Gap(6).
		AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		// Quick back-to-Terminal button (>_ 终端)
		backBtn := ui.Row(c.Key("tool-back-term")).Height(22).Shrink(0).Padding(0, 7).Gap(4).
			AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
			Transition(theme.HoverTransition()).Label(a.tr("返回终端", "Back to Terminal"))
		if backBtn.Hovered() {
			backBtn.Background(p.CurrentFile)
		} else {
			backBtn.Background(p.Hover)
		}
		backBtn.Children(func() {
			theme.DrawIcon(c, theme.IconTerm, 11.5, p.GitAdd)
			ui.Text(c, a.tr("终端", "Terminal")).FontSize(11).Bold().TextColor(p.Text)
		})
		if backBtn.Clicked() {
			a.bottomTab = bottomTerminal
		}

		wincSep(c, p)

		// Tool tabs with matched-geometry sliding pill (.ZIndex(-1)) & live loading.Arc spinners
		ui.ScrollHorizontal(c.Key("tool-tabs-scroll")).Grow(1).MinWidth(0).FillHeight().
			Gap(2).AlignItems(ui.Center).Children(func() {
			tabBtn := func(idx int, key string, ic theme.IconSpec, label, badge string, badgeCol ui.Color, spinning bool) {
				active := a.bottomTab == idx
				b := ui.Row(c.Key("ptab:"+key)).Height(24).Shrink(0).Padding(0, 8).Gap(5).
					Radius(theme.RadiusRow).AlignItems(ui.Center).Cursor(ui.CursorPointer).
					Transition(theme.HoverTransition())
				if !active && b.Hovered() {
					b.Background(p.Hover)
				}
				b.Children(func() {
					if active {
						pill := ui.Box(c.Key("ptab-pill")).Absolute().Fill().ZIndex(-1).Radius(theme.RadiusRow).
							Background(p.CurrentFile).BorderWidth(1).BorderColor(p.Border).
							Transition(theme.PillMatchTransition(segPillMatch{Key: "tool-panel-tab"}))
						if !p.Dark {
							pill.Background(p.CardBg).Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.06))
						}
					}
					if spinning {
						loading.Arc(c, loading.Options{Size: 11, Color: p.Accent})
					} else {
						icCol := p.TextMuted
						if active {
							icCol = p.Accent
						}
						theme.DrawIcon(c, ic, 12, icCol)
					}
					txt := ui.Text(c, label).FontSize(11.5)
					if active {
						txt.Bold().TextColor(p.Text)
					} else {
						txt.TextColor(p.TextMuted)
					}
					if badge != "" {
						ui.Row(c).Height(15).Padding(0, 5).Center().Radius(7.5).
							Background(badgeCol.Alpha(0.16)).Children(func() {
							ui.Text(c, badge).FontSize(9.5).Bold().TextColor(badgeCol)
						})
					}
				})
				if b.Clicked() {
					a.bottomTab = idx
				}
			}

			if a.bottomTab == bottomGitLog {
				gitBadge := ""
				if len(a.gitCommits) > 0 {
					gitBadge = fmt.Sprintf("%d", len(a.gitCommits))
				}
				tabBtn(bottomGitLog, "git", theme.IconGit, a.tr("Git 日志", "Git Log"), gitBadge, p.TextMuted, false)
			}

			dbgBadge := ""
			dbgBadgeCol := p.Accent
			dbgSpinning := false
			if dbg != nil {
				switch dbg.State {
				case "starting":
					dbgBadge = a.tr("启动中", "starting")
					dbgBadgeCol = p.Accent
					dbgSpinning = true
				case "running":
					dbgBadge = a.tr("运行中", "running")
					dbgBadgeCol = p.Success
					dbgSpinning = true
				case "paused":
					dbgBadge = a.tr("已暂停", "paused")
					dbgBadgeCol = p.Warning
				case "error":
					dbgBadge = a.tr("失败", "error")
					dbgBadgeCol = p.Error
				}
			}
			tabBtn(bottomDebug, "dbg", theme.IconDebug, a.tr("调试", "Debug"), dbgBadge, dbgBadgeCol, dbgSpinning)

			probBadge := ""
			probCol := p.Warning
			if len(diags) > 0 {
				probBadge = fmt.Sprintf("%d", len(diags))
				errs, _ := a.eng.DiagnosticCounts()
				if errs > 0 {
					probCol = p.Error
				}
			}
			tabBtn(bottomProblems, "prob", theme.IconAlert, a.tr("问题", "Problems"), probBadge, probCol, false)

			testsBadge := ""
			testsCol := p.GitAdd
			if rep := a.eng.LastTestReport(); rep != nil && len(rep.Cases) > 0 {
				testsBadge = fmt.Sprintf("%d/%d", rep.Passed, len(rep.Cases))
				if rep.Failed > 0 {
					testsCol = p.Error
				}
			}
			tabBtn(bottomTests, "tests", theme.IconTest, a.tr("测试", "Tests"), testsBadge, testsCol, a.testRunning)

			tabBtn(bottomProfiler, "prof", theme.IconProfiler, a.tr("性能", "Profiler"), "", p.TextMuted, a.isProfilingActive())

			mcpLogs := a.eng.MCPActivity()
			mcpBadge := ""
			mcpCol := p.AIViolet
			if a.eng.PendingPermission() != nil {
				mcpBadge = "!"
				mcpCol = p.Warning
			} else if len(mcpLogs) > 0 {
				mcpBadge = fmt.Sprintf("%d", len(mcpLogs))
			}
			tabBtn(bottomMCP, "mcp", theme.IconAI, "MCP", mcpBadge, mcpCol, false)

			if len(a.usagesItems) > 0 || a.bottomTab == bottomUsages {
				tabBtn(bottomUsages, "usages", theme.IconSearch, a.tr("用法", "Usages"), fmt.Sprintf("%d", len(a.usagesItems)), p.Accent, false)
			}

			totalLogErrs, unreadLogErrs := a.eng.ErrorLogCount()
			logsBadge := ""
			logsCol := p.TextDim
			if unreadLogErrs > 0 {
				logsBadge = fmt.Sprintf("%d", unreadLogErrs)
				logsCol = p.Error
			} else if totalLogErrs > 0 {
				logsBadge = fmt.Sprintf("%d", totalLogErrs)
				logsCol = p.Warning
			}
			tabBtn(bottomLogs, "logs", theme.IconInfo, a.tr("日志", "Logs"), logsBadge, logsCol, false)
		})

		// Contextual actions + dock/max/collapse controls
		ui.Row(c.Key("tool-hdr-right")).Gap(3).AlignItems(ui.Center).Shrink(0).Children(func() {
			if a.bottomTab == bottomGitLog && a.gitStatus.IsRepo {
				if wincIconBtn(c, p, "gitlog-bt-toggle", theme.IconSidebar, 22, a.branchTreeOpen, false, a.tr("展开/折叠分支树", "Toggle Branch Tree")) {
					a.branchTreeOpen = !a.branchTreeOpen
				}
				if wincIconBtn(c, p, "gitlog-new-br", theme.IconPlus, 22, false, false, a.tr("新建分支", "New Branch")) {
					a.openNewBranchForm(false)
				}
				if wincIconBtn(c, p, "gitlog-refresh", theme.IconClock, 22, false, false, a.tr("刷新提交历史", "Refresh Git Log")) {
					a.refreshGit()
				}
				wincSep(c, p)
			}
			dockIc := theme.IconDockR
			if a.cfg.PanelDockRight {
				dockIc = theme.IconPanel
			}
			if wincIconBtn(c, p, "panel-dock", dockIc, 22, a.cfg.PanelDockRight, false, a.tr("切换停靠：底部 ↔ 右侧", "Toggle Dock: Bottom ↔ Right")) {
				a.cfg.PanelDockRight = !a.cfg.PanelDockRight
				a.persistSettings()
			}
			if wincIconBtn(c, p, "panel-max", theme.IconMax, 22, a.panelMax, false, a.tr("最大化 / 还原面板", "Maximize / Restore Panel")) {
				a.panelMax = !a.panelMax
			}
			if wincIconBtn(c, p, "panel-collapse", theme.IconChevD, 22, false, false, a.withShortcutHint(a.tr("折叠面板", "Collapse Panel"), keymap.ActionToggleBottomPanel)) {
				a.showBottom = false
				a.panelMax = false
			}
		})
	})
}

func (a *App) activeTerminalSession() *termSession {
	if s := a.findTermSession(a.activeTermID); s != nil {
		return s
	}
	if len(a.termSessions) > 0 {
		return a.termSessions[0]
	}
	return nil
}

func (a *App) terminalPanelView(c *ui.Context, p theme.Palette) {
	primary, secondary, isSplit := a.resolveSplitSessions()
	a.syncTerminalAppearance(primary, p)
	if isSplit {
		a.syncTerminalAppearance(secondary, p)
	}
	searchTarget := a.terminalSearchTarget(c, primary, secondary, isSplit)

	ui.Column(c.Key("term-body")).Grow(1).FillWidth().MinHeight(0).Children(func() {
		// Sleek 28px In-Terminal Find Strip (⌘F / 🔍)
		if a.termSearchOpen {
			a.terminalSearchStrip(c, p, searchTarget, isSplit)
		}

		// Live Ghostty Terminal Stage (single pane or horizontal split side-by-side)
		ui.Row(c.Key("term-stage")).Grow(1).FillWidth().MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			a.renderTerminalPane(c, p, primary, "term-pane-primary", isSplit)
			if isSplit {
				ui.Box(c.Key("term-split-div")).Width(1).Shrink(0).FillHeight().Background(p.Border)
				a.renderTerminalPane(c, p, secondary, "term-pane-split", true)
			}
		})
	})
}

func (a *App) terminalSearchStrip(c *ui.Context, p theme.Palette, target *termSession, isSplit bool) {
	if target != nil && target.term != nil && a.termSearchQuery != target.lastSearchQuery {
		target.lastSearchQuery = a.termSearchQuery
		if a.termSearchQuery == "" {
			target.term.EndSearch()
		} else {
			target.term.Search(a.termSearchQuery)
		}
	}

	var st terminal.SearchStatus
	if target != nil && target.term != nil {
		st = target.term.SearchStatus()
	}

	ui.Row(c.Key("term-search-strip")).Height(28).FillWidth().Padding(0, 8).Gap(6).
		AlignItems(ui.Center).Background(p.GroupBg).
		BorderWidth(1, 0, 1, 0).BorderColor(p.Border).Children(func() {
		theme.DrawIcon(c, theme.IconSearch, 11.5, p.TextDim)

		if isSplit && target != nil {
			ui.Row(c).Height(18).Padding(0, 5).Center().Radius(4).Background(p.Hover).Children(func() {
				ui.Text(c, target.name).FontSize(10).TextColor(p.TextMuted).MaxWidth(76).SingleLine().Ellipsis("…")
			})
		}

		inp := ui.TextInput(c.Key("term-search-input"), &a.termSearchQuery).
			AutoFocus().Grow(1).MinWidth(80).Height(22).
			Placeholder(a.tr("在终端输出中查找...", "Find in terminal..."))
		if target != nil {
			inp.Bind(&target.searchHandle)
		}
		if inp.Shortcut(ui.Shift, ui.KeyEnter) && target != nil && target.term != nil && a.termSearchQuery != "" {
			target.term.SearchPrevious()
		} else if inp.Submitted() && target != nil && target.term != nil && a.termSearchQuery != "" {
			target.term.SearchNext()
		}

		if a.termSearchQuery != "" {
			if st.Searching {
				ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
					loading.Arc(c, loading.Options{Size: 10, Color: p.Accent})
					ui.Textf(c, "%d…", st.Total).FontSize(10.5).TextColor(p.TextDim)
				})
			} else if st.Total > 0 {
				ui.Textf(c, "%d / %d", st.Selected, st.Total).FontSize(10.5).TextColor(p.TextMuted)
			} else {
				ui.Text(c, a.tr("无匹配", "No matches")).FontSize(10.5).TextColor(p.Error.Alpha(0.85))
			}
		}

		noMatches := target == nil || target.term == nil || st.Total == 0
		if wincIconBtn(c, p, "term-search-prev", theme.IconPush, 20, false, noMatches, a.withShortcutHint(a.tr("上一个匹配", "Previous Match"), keymap.ActionFindPrev)) {
			target.term.SearchPrevious()
		}
		if wincIconBtn(c, p, "term-search-next", theme.IconPull, 20, false, noMatches, a.withShortcutHint(a.tr("下一个匹配", "Next Match"), keymap.ActionFindNext)) {
			target.term.SearchNext()
		}
		if wincIconBtn(c, p, "term-search-close", theme.IconClose, 20, false, false, a.tr("关闭查找 (Esc)", "Close Find (Esc)")) {
			a.closeTerminalSearch()
			if target != nil && target.term != nil {
				target.viewHandle.Focus(c)
			}
		}
	})
}

func (a *App) renderTerminalPane(c *ui.Context, p theme.Palette, sess *termSession, keyPrefix string, isSplit bool) {
	pane := ui.Box(c.Key(keyPrefix)).Grow(1).MinWidth(0).FillHeight().Background(p.CardBg)
	hovered := pane.Hovered()
	focused := sess != nil && sess.viewHandle.FocusWithin(c)

	var closeSplit bool
	pane.Children(func() {
		if sess == nil || sess.err != "" {
			msg := a.tr("终端暂不可用", "Terminal unavailable")
			if sess != nil && sess.err != "" {
				msg = sess.err
			}
			ui.Column(c).Fill().Center().Gap(6).Children(func() {
				theme.DrawIcon(c, theme.IconTerm, 20, p.TextDim)
				ui.Text(c, a.tr("终端暂不可用", "Terminal Unavailable")).FontSize(12.5).Bold().TextColor(p.Text)
				ui.Text(c, msg).FontSize(11.5).TextColor(p.TextMuted)
			})
		} else if sess.term != nil {
			ui.Box(c.Key(keyPrefix+":inner")).Fill().Padding(4, 10, 8, 10).Children(func() {
				terminal.View(c.Key(fmt.Sprintf("term-view-%d", sess.id)), sess.term).
					Bind(&sess.viewHandle).Fill()
			})
		}

		// Subtle top focus accent hairline in split mode
		if isSplit {
			barCol := ui.Transparent
			if focused {
				barCol = p.Accent.Alpha(0.60)
			}
			ui.Box(c.Key(keyPrefix + ":focusbar")).Absolute().Top(0).Left(0).Right(0).Height(1.5).
				Background(barCol).Transition(theme.HoverTransition())
		}

		// Tiny hover × button to close the split pane cleanly
		if isSplit && sess != nil && hovered {
			cb := ui.Row(c.Key(keyPrefix + ":close")).Absolute().Top(4).Right(6).
				Width(18).Height(18).Center().Radius(4).Cursor(ui.CursorPointer).
				Transition(theme.HoverTransition()).Label(a.tr("关闭此拆分终端", "Close Split Pane"))
			cbHover := cb.Hovered()
			if cbHover {
				cb.Background(p.Hover)
			} else {
				cb.Background(p.GroupBg.Alpha(0.85))
			}
			cb.Children(func() {
				col := p.TextMuted
				if cbHover {
					col = p.Text
				}
				theme.DrawIcon(c, theme.IconClose, 9.5, col)
			})
			if cb.Clicked() {
				closeSplit = true
			}
		}
	})

	if closeSplit && sess != nil {
		a.closeTerminalSession(sess.id)
		return
	}
	if pane.Clicked() && sess != nil && sess.term != nil {
		sess.viewHandle.Focus(c)
	}
}

func (a *App) debugPanelView(c *ui.Context, p theme.Palette, dbg *dap.Snapshot) {
	state := "idle"
	if dbg != nil && dbg.State != "" {
		state = dbg.State
	}

	ui.Column(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
		// Persistent top Debug Control Bar — always visible so users can restart,
		// cancel a slow build, edit run configs, or return to target picker from any state.
		a.debugToolbarView(c, p, dbg, state)

		switch state {
		case "idle":
			a.debugIdleView(c, p)
			return
		case "starting":
			a.debugStartingView(c, p, dbg)
			return
		case "error":
			a.debugErrorView(c, p, dbg)
			return
		}

		// Active / Paused / Exited 3-column debugger layout
		ui.Row(c).Grow(1).FillWidth().MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			// Column 1: Goroutines + Call Stack
			ui.Column(c).Width(296).Shrink(0).BorderWidth(0, 1, 0, 0).BorderColor(p.Border).Children(func() {
				// Goroutines selector chips (when present)
				if len(dbg.Goroutines) > 0 {
					ui.Column(c).FillWidth().Padding(6, 8).Gap(4).Background(p.GroupBg).
						BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
						ui.Textf(c, "Goroutines (%d)", len(dbg.Goroutines)).FontSize(10.5).Bold().TextColor(p.TextDim)
						ui.Row(c).Gap(4).Wrap().Children(func() {
							limit := len(dbg.Goroutines)
							if limit > 8 {
								limit = 8
							}
							for i := 0; i < limit; i++ {
								g := dbg.Goroutines[i]
								active := g.ID == dbg.StoppedThreadID || (a.selectedGoroutineID != 0 && g.ID == a.selectedGoroutineID)
								chip := ui.Row(c.Key(fmt.Sprintf("gor-%d", g.ID))).Height(20).Padding(0, 6).
									AlignItems(ui.Center).Radius(4)
								if active {
									chip.Background(p.Selected)
								} else if chip.Hovered() {
									chip.Background(p.Hover)
								} else {
									chip.Background(p.CardBg)
								}
								chip.Children(func() {
									lbl := fmt.Sprintf("G%d", g.ID)
									if g.Name != "" {
										short := g.Name
										if len(short) > 18 {
											short = short[:18] + "…"
										}
										lbl = fmt.Sprintf("G%d · %s", g.ID, short)
									}
									txt := ui.Text(c, lbl).FontSize(10)
									if active {
										txt.Bold().TextColor(p.Accent)
									} else {
										txt.TextColor(p.TextMuted)
									}
								})
								if chip.Clicked() {
									gid := g.ID
									gname := g.Name
									a.selectedGoroutineID = gid
									a.selectedFrameID = 0
									a.expandedVars = make(map[int]bool)
									a.varChildren = make(map[int][]dap.Variable)
									a.statusMsg = fmt.Sprintf("正在切换至 Goroutine #%d (%s)...", gid, gname)
									go func() {
										ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
										defer cancel()
										_, err := a.eng.DebugSelectThread(ctx, gid)
										if a.win != nil {
											a.win.Update(func() {
												if err != nil {
													a.statusMsg = "切换 Goroutine 失败: " + err.Error()
												} else {
													a.statusMsg = fmt.Sprintf("已聚焦 Goroutine #%d (%s)", gid, gname)
												}
											})
										}
									}()
								}
							}
						})
					})
				}

				ui.Row(c).Height(26).Padding(0, 10).AlignItems(ui.Center).Background(p.GroupBg).
					BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
					ui.Textf(c, "Call Stack (%d)", len(dbg.Stack)).FontSize(11).Bold().TextColor(p.TextMuted)
				})
				ui.Scroll(c).Grow(1).FillWidth().Children(func() {
					ui.Column(c).Padding(4, 6).Gap(2).Children(func() {
						for i, f := range dbg.Stack {
							row := ui.Row(c.Key(fmt.Sprintf("frame-%d-%d", f.ID, i))).Padding(4, 6).Gap(6).Radius(theme.RadiusRow)
							if f.Path == dbg.CurrentPath && f.Line == dbg.CurrentLine {
								row.Background(p.Selected)
							} else if row.Hovered() {
								row.Background(p.Hover)
							}
							row.Children(func() {
								ui.Text(c, f.Name).FontSize(11).Bold().TextColor(p.Text).Grow(1)
								if f.RelPath != "" {
									ui.Textf(c, "%s:%d", filepath.Base(f.RelPath), f.Line).FontSize(11).TextColor(p.TextMuted)
								}
							})
							row.ContextMenu(func(m *ui.Menu) {
								fr := f
								if m.Item("跳转到此栈帧源码").Disabled(fr.Path == "").Chosen() {
									a.pushHistory()
									a.navigateTo(fr.Path, fr.Line, 1)
								}
								if m.Item("复制函数名").Chosen() {
									c.WriteClipboard(fr.Name)
									a.statusMsg = "已复制 " + fr.Name
								}
								if m.Item("复制栈帧位置").Disabled(fr.RelPath == "").Chosen() {
									ref := fmt.Sprintf("%s:%d", fr.RelPath, fr.Line)
									c.WriteClipboard(ref)
									a.statusMsg = "已复制 " + ref
								}
							})
							if row.Clicked() {
								fr := f
								frameID := fr.ID
								a.selectedFrameID = frameID
								a.expandedVars = make(map[int]bool)
								a.varChildren = make(map[int][]dap.Variable)
								if fr.Path != "" && fr.Line > 0 {
									a.pushHistory()
									a.navigateTo(fr.Path, fr.Line, 1)
								}
								go func() {
									ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
									defer cancel()
									_, _ = a.eng.DebugSelectFrame(ctx, frameID)
								}()
							}
						}
					})
				})
			})

			// Column 2: Local Variables & Return Values
			ui.Column(c).Grow(1).MinWidth(0).BorderWidth(0, 1, 0, 0).BorderColor(p.Border).Children(func() {
				ui.Row(c).Height(28).Padding(0, 10).AlignItems(ui.Center).Background(p.GroupBg).
					BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
					ui.Textf(c, "Variables & Return Values (%d)", len(dbg.Variables)).FontSize(11).Bold().TextColor(p.TextMuted)
				})
				ui.Scroll(c).Grow(1).FillWidth().Children(func() {
					ui.Column(c).Padding(4, 8).Gap(2).Children(func() {
						var drawVar func(v dap.Variable, depth int, keyPrefix string)
						drawVar = func(v dap.Variable, depth int, keyPrefix string) {
							isRet := strings.HasPrefix(v.Name, "~r")
							expandable := v.Ref > 0
							expanded := expandable && a.expandedVars[v.Ref]
							indent := float32(4 + depth*14)
							row := ui.Row(c.Key(keyPrefix)).Padding(2, 4, 2, indent).Gap(6).AlignItems(ui.Center).Radius(theme.RadiusRow)
							if expandable && row.Hovered() {
								row.Background(p.Hover)
							}
							row.Children(func() {
								if expandable {
									chev := theme.IconChevR
									if expanded {
										chev = theme.IconChevD
									}
									theme.DrawIcon(c, chev, 9, p.TextDim)
								} else {
									ui.Box(c).Width(9)
								}
								nameCol := p.Accent
								if isRet {
									nameCol = p.Success
									ui.Text(c, "↩").FontSize(10.5).Bold().TextColor(p.Success)
								}
								ui.Text(c, v.Name).FontSize(11).Bold().TextColor(nameCol)
								ui.Text(c, v.Value).FontSize(11).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
								if v.Type != "" {
									ui.Text(c, v.Type).FontSize(10).TextColor(p.TextDim)
								}
							})
							if expandable && row.Clicked() {
								ref := v.Ref
								if a.expandedVars[ref] {
									delete(a.expandedVars, ref)
								} else {
									a.expandedVars[ref] = true
									if _, loaded := a.varChildren[ref]; !loaded {
										go func() {
											ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
											defer cancel()
											children, err := a.eng.DebugExpandVariable(ctx, ref)
											if a.win != nil {
												a.win.Update(func() {
													if err == nil {
														a.varChildren[ref] = children
													}
												})
											}
										}()
									}
								}
							}
							if expanded && depth < 4 {
								children := a.varChildren[v.Ref]
								if len(children) == 0 {
									ui.Text(c, "…").FontSize(10.5).TextColor(p.TextDim).Padding(1, 4, 1, indent+16)
								} else {
									for ci, ch := range children {
										drawVar(ch, depth+1, fmt.Sprintf("%s.%d", keyPrefix, ci))
									}
								}
							}
						}
						for i, v := range dbg.Variables {
							drawVar(v, 0, fmt.Sprintf("var-%d-%s", i, v.Name))
						}
					})
				})
			})

			// Column 3: Eval REPL History & Console Output
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				ui.Row(c).Height(32).Padding(0, 8).Gap(6).AlignItems(ui.Center).Background(p.GroupBg).
					BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
					evInp := ui.TextInput(c, &a.evalInput).Grow(1).Placeholder("输入 Go 表达式求值 (Enter)...")
					if (wincPillBtn(c, p, "dbg-eval-btn", "求值", true) || evInp.Submitted()) && strings.TrimSpace(a.evalInput) != "" {
						expr := strings.TrimSpace(a.evalInput)
						a.evalInput = ""
						a.runDebugEval(expr)
					}
					if len(dbg.Output) > 0 {
						if wincPillBtn(c, p, "dbg-copy-log", a.tr("复制日志", "Copy Log"), false) {
							c.WriteClipboard(strings.Join(dbg.Output, "\n"))
							a.notifyToast(a.tr("已复制调试日志", "Debug Log Copied"), fmt.Sprintf("%d lines", len(dbg.Output)), "info")
						}
					}
				})
				ui.Scroll(c).Grow(1).FillWidth().Children(func() {
					ui.Column(c).Padding(6, 10).Gap(3).FillWidth().Children(func() {
						for i, item := range a.evalHistory {
							ui.Row(c.Key(fmt.Sprintf("evh-%d", i))).Gap(6).Children(func() {
								ui.Text(c, "> "+item.Expr).FontSize(11).Bold().TextColor(p.Accent)
								outCol := p.GitAdd
								if item.IsErr {
									outCol = p.Error
								}
								ui.Text(c, "=> "+item.Output).FontSize(11).TextColor(outCol).Grow(1)
							})
						}
						if a.evalOutput != "" && len(a.evalHistory) == 0 {
							ui.Text(c, a.evalOutput).FontSize(11).TextColor(p.GitAdd)
						}
						for i, line := range dbg.Output {
							a.debugOutputLine(c, p, fmt.Sprintf("dout-%d", i), line)
						}
					})
				})
			})
		})
	})
}

func (a *App) debugToolbarView(c *ui.Context, p theme.Palette, dbg *dap.Snapshot, state string) {
	ui.Row(c.Key("dbg-toolbar")).Height(32).FillWidth().Padding(0, 10).Gap(6).AlignItems(ui.Center).
		Background(p.GroupBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		// Status dot / spinner
		switch state {
		case "starting":
			loading.Arc(c, loading.Options{Size: 12, Color: p.Accent})
			ui.Text(c, a.tr("正在编译并启动 Delve...", "Building & Starting Delve...")).FontSize(11).Bold().TextColor(p.Accent)
		case "running":
			loading.Arc(c, loading.Options{Size: 12, Color: p.Success})
			ui.Text(c, a.tr("运行中", "Running")).FontSize(11).Bold().TextColor(p.Success)
		case "paused":
			ui.Box(c).Width(8).Height(8).Radius(4).Background(p.Warning)
			lbl := a.tr("已暂停", "Paused")
			if dbg != nil && dbg.StopReason != "" {
				lbl += " (" + dbg.StopReason + ")"
			}
			ui.Text(c, lbl).FontSize(11).Bold().TextColor(p.Warning)
		case "error":
			ui.Box(c).Width(8).Height(8).Radius(4).Background(p.Error)
			ui.Text(c, a.tr("启动失败", "Launch Failed")).FontSize(11).Bold().TextColor(p.Error)
		case "exited":
			ui.Box(c).Width(8).Height(8).Radius(4).Background(p.TextDim)
			ui.Text(c, a.tr("已退出", "Exited")).FontSize(11).Bold().TextColor(p.TextMuted)
		default:
			ui.Box(c).Width(8).Height(8).Radius(4).Background(p.Success)
			ui.Text(c, a.tr("Delve 就绪", "Delve Ready")).FontSize(11).Bold().TextColor(p.Text)
		}

		if dbg != nil && (dbg.Program != "" || dbg.Mode != "") && state != "idle" {
			target := dbg.Program
			if dbg.Mode != "" {
				if target != "" {
					target = dbg.Mode + " · " + target
				} else {
					target = dbg.Mode
				}
			}
			ui.Text(c, target).FontSize(11).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
		}

		ui.Box(c).Grow(1)

		// View All Breakpoints button (GoLand ⇧⌘F8)
		bps, _ := a.eng.ListBreakpoints(context.Background())
		bpLbl := a.tr("断点", "Breakpoints")
		if len(bps) > 0 {
			bpLbl = fmt.Sprintf("%s (%d)", bpLbl, len(bps))
		}
		if wincPillBtn(c, p, "dbg-tb-bps", bpLbl, false) {
			a.openBreakpointsModal()
		}

		switch state {
		case "starting":
			if wincDangerBtn(c, p, "dbg-tb-cancel", a.tr("取消启动", "Cancel")) {
				a.controlDebug("stop")
			}
		case "paused":
			if wincColoredIconBtn(c, p, "dbg-tb-cont", theme.IconPlay, 22, p.Success, a.withShortcutHint(a.tr("继续", "Continue"), keymap.ActionResume)) {
				a.controlDebug("continue")
			}
			if wincColoredIconBtn(c, p, "dbg-tb-over", theme.IconStepOvr, 22, p.Warning, a.withShortcutHint(a.tr("步过", "Step Over"), keymap.ActionStepOver)) {
				a.controlDebug("step_over")
			}
			if wincIconBtn(c, p, "dbg-tb-in", theme.IconStepIn, 22, false, false, a.withShortcutHint(a.tr("步入", "Step In"), keymap.ActionStepInto)) {
				a.controlDebug("step_in")
			}
			if wincColoredIconBtn(c, p, "dbg-tb-smart", theme.IconSmartStep, 22, p.AIViolet, a.withShortcutHint(a.tr("智能步入", "Smart Step Into"), keymap.ActionSmartStepInto)) {
				a.triggerSmartStepInto()
			}
			if wincPillBtn(c, p, "dbg-tb-out", a.tr("步出", "Step Out"), false) {
				a.controlDebug("step_out")
			}
			if a.lastDebugCfg != nil {
				if wincPillBtn(c, p, "dbg-tb-rerun-p", a.tr("重启", "Rerun"), false) {
					cfgCopy := *a.lastDebugCfg
					a.launchDebugConfig(a.lastDebugLabel, cfgCopy)
				}
			}
			if wincDangerBtn(c, p, "dbg-tb-stop-p", a.tr("停止", "Stop")) {
				a.controlDebug("stop")
			}
		case "running":
			if wincPillBtn(c, p, "dbg-tb-pause", a.tr("暂停", "Pause"), false) {
				a.controlDebug("pause")
			}
			if a.lastDebugCfg != nil {
				if wincPillBtn(c, p, "dbg-tb-rerun-r", a.tr("重启", "Rerun"), false) {
					cfgCopy := *a.lastDebugCfg
					a.launchDebugConfig(a.lastDebugLabel, cfgCopy)
				}
			}
			if wincDangerBtn(c, p, "dbg-tb-stop-r", a.tr("停止", "Stop")) {
				a.controlDebug("stop")
			}
		case "exited", "error":
			if a.lastDebugCfg != nil {
				if wincPillBtn(c, p, "dbg-tb-retry", a.tr("重新调试", "Rerun"), true) {
					cfgCopy := *a.lastDebugCfg
					a.launchDebugConfig(a.lastDebugLabel, cfgCopy)
				}
			}
			if wincPillBtn(c, p, "dbg-tb-cfg", a.tr("运行配置…", "Run Configs…"), false) {
				a.openRunConfigModal(nil)
			}
			if wincPillBtn(c, p, "dbg-tb-home", a.tr("返回启动页", "Targets"), false) {
				a.eng.DebugClear()
			}
		default:
			if wincPillBtn(c, p, "dbg-tb-cfg-idle", a.tr("运行与调试配置…", "Run / Debug Configs…"), false) {
				a.openRunConfigModal(nil)
			}
		}
	})
}

func (a *App) debugIdleView(c *ui.Context, p theme.Palette) {
	mains := a.workspaceMainPackages()
	curPkg := a.currentPkgPattern()
	curHasTests := a.eng != nil && a.eng.PackageHasTests(curPkg)
	// Read the run picker's choice without mutating it (this view renders every frame).
	var activeRC *config.RunConfig
	if rc, ok := a.pickedRunConfig(); ok && isDelveDebuggable(rc) {
		activeRC = &rc
	}

	ui.Scroll(c).Grow(1).FillWidth().Children(func() {
		ui.Column(c).Grow(1).FillWidth().Padding(14, 18).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, a.tr("Delve 调试器已就绪（与 MCP 实时共享）", "Delve Debugger Ready (Shared with MCP)")).FontSize(13).Bold().TextColor(p.Text)
			ui.Text(c, a.tr("点击行号设置断点，选择下方目标启动调试，或点击代码行旁绿色 ▶ 图标单独调试 main / Test。", "Click a line gutter to set breakpoints, pick a target below, or click the green ▶ icon beside main / Test.")).
				FontSize(11.5).TextColor(p.TextMuted)

			// Primary launch actions: Active RunConfig, discovered main packages, and current package test
			ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
				if activeRC != nil {
					rc := *activeRC
					if wincPillBtn(c, p, "dbg-active-rc", fmt.Sprintf("调试配置: %s", rc.Name), true) {
						a.debugRunConfig(rc)
					}
				}
				testLabel := fmt.Sprintf(a.tr("调试当前包测试 (%s)", "Debug Package Tests (%s)"), curPkg)
				if !curHasTests {
					testLabel = fmt.Sprintf(a.tr("调试当前包测试 (%s · 无测试文件)", "Debug Package Tests (%s · no tests)"), curPkg)
				}
				if wincPillBtn(c, p, "dbg-pkg-test", testLabel, activeRC == nil && curHasTests) {
					a.launchDebugCurrentPkg("test")
				}
				if len(mains) == 0 {
					if wincPillBtn(c, p, "dbg-pkg-main", a.tr("调试工作区主程序 (debug)", "Debug Workspace Main (debug)"), false) {
						a.launchDebugCurrentPkg("debug")
					}
				} else {
					limit := len(mains)
					if limit > 6 {
						limit = 6
					}
					for i := 0; i < limit; i++ {
						mp := mains[i]
						isPrimary := activeRC == nil && !curHasTests && i == 0
						if wincPillBtn(c, p, fmt.Sprintf("dbg-main-%d", i), fmt.Sprintf(a.tr("调试主程序 %s", "Debug %s"), mp), isPrimary) {
							if rc := a.findMatchingRunConfig(mp, "debug"); rc != nil {
								a.debugRunConfig(*rc)
							} else {
								a.launchDebugPackage("debug", mp)
							}
						}
					}
				}
			})

			ui.Row(c).Gap(6).AlignItems(ui.Center).Padding(2, 0, 0, 0).Children(func() {
				pidInp := ui.TextInput(c, &a.attachPIDInput).Width(140).Placeholder("Attach PID...")
				if (wincPillBtn(c, p, "dbg-attach-pid", a.tr("Attach 进程", "Attach PID"), false) || pidInp.Submitted()) && strings.TrimSpace(a.attachPIDInput) != "" {
					if pid, err := strconv.Atoi(strings.TrimSpace(a.attachPIDInput)); err == nil && pid > 0 {
						a.attachDebugPID(pid)
					} else {
						a.notifyToast(a.tr("无效 PID", "Invalid PID"), a.tr("请输入有效的数字进程 ID", "Please enter a valid numeric process ID"), "warning")
					}
				}
			})
		})
	})
}

func (a *App) debugStartingView(c *ui.Context, p theme.Palette, dbg *dap.Snapshot) {
	ui.Column(c).Grow(1).FillWidth().Padding(14, 16).Gap(10).Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Center).Padding(10, 12).Radius(theme.RadiusRow).
			Background(p.Accent.Alpha(0.08)).BorderWidth(1).BorderColor(p.Accent.Alpha(0.25)).Children(func() {
			loading.Arc(c, loading.Options{Size: 16, Color: p.Accent})
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				title := a.tr("正在编译并启动 Delve 调试器...", "Building & launching Delve debugger...")
				if dbg != nil && dbg.Program != "" {
					title = fmt.Sprintf(a.tr("正在编译并启动 %s (%s)...", "Building & launching %s (%s)..."), dbg.Program, dbg.Mode)
				}
				ui.Text(c, title).FontSize(12).Bold().TextColor(p.Text)
				ui.Text(c, a.tr("大型 Go 仓库首次带调试符号编译 (-gcflags=\"all=-N -l\") 可能需要 10~40 秒，请稍候。",
					"First unoptimized build (-gcflags=\"all=-N -l\") on large Go repos may take 10-40s.")).
					FontSize(11).TextColor(p.TextMuted)
			})
		})
		if dbg != nil && len(dbg.Output) > 0 {
			ui.Scroll(c).Grow(1).FillWidth().Children(func() {
				ui.Column(c).Padding(4, 6).Gap(2).FillWidth().Children(func() {
					for i, line := range dbg.Output {
						a.debugOutputLine(c, p, fmt.Sprintf("dstart-%d", i), line)
					}
				})
			})
		}
	})
}

func (a *App) debugErrorView(c *ui.Context, p theme.Palette, dbg *dap.Snapshot) {
	errHeadline := a.tr("未知调试启动错误", "Unknown debug launch error")
	if dbg != nil && strings.TrimSpace(dbg.Error) != "" {
		errHeadline = dbg.Error
	}
	ui.Column(c).Grow(1).FillWidth().Padding(12, 14).Gap(8).Children(func() {
		ui.Column(c).FillWidth().Padding(10, 12).Gap(6).Radius(theme.RadiusRow).
			Background(p.Error.Alpha(0.10)).BorderWidth(1).BorderColor(p.Error.Alpha(0.32)).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).FillWidth().Children(func() {
				theme.DrawIcon(c, theme.IconAlert, 13, p.Error)
				ui.Text(c, a.tr("Delve 调试启动失败", "Delve Debug Launch Failed")).FontSize(12).Bold().TextColor(p.Error).Grow(1)
				if wincPillBtn(c, p, "dbg-err-copy", a.tr("复制错误", "Copy Error"), false) {
					full := errHeadline
					if dbg != nil && len(dbg.Output) > 0 {
						full = strings.Join(dbg.Output, "\n")
					}
					c.WriteClipboard(full)
					a.notifyToast(a.tr("已复制调试错误", "Debug Error Copied"), "", "info")
				}
			})
			ui.Text(c, errHeadline).FontSize(11.5).TextColor(p.Text)
		})

		if dbg != nil && len(dbg.Output) > 0 {
			ui.Scroll(c).Grow(1).FillWidth().BorderWidth(1).BorderColor(p.Border).Radius(theme.RadiusRow).
				Background(p.GroupBg).Children(func() {
				ui.Column(c).Padding(8, 10).Gap(2).FillWidth().Children(func() {
					for i, line := range dbg.Output {
						a.debugOutputLine(c, p, fmt.Sprintf("derr-%d", i), line)
					}
				})
			})
		}
	})
}

func (a *App) debugOutputLine(c *ui.Context, p theme.Palette, key, line string) {
	col := p.Text
	lower := strings.ToLower(line)
	switch {
	case strings.Contains(line, "Build Error:") || strings.HasPrefix(line, "错误:") ||
		strings.Contains(lower, "panic:") || strings.Contains(lower, "fatal:") ||
		strings.Contains(lower, "inconsistent vendoring") || strings.Contains(line, "--- FAIL:") ||
		strings.HasPrefix(strings.TrimSpace(line), "FAIL"):
		col = p.Error
	case strings.HasPrefix(line, "WARNING:") || strings.Contains(lower, "warning:"):
		col = p.Warning
	case strings.Contains(line, "--- PASS:") || strings.TrimSpace(line) == "PASS":
		col = p.Success
	case strings.HasPrefix(line, "Type 'dlv help'") || strings.HasPrefix(line, "Detaching") || strings.HasPrefix(line, "Process "):
		col = p.TextDim
	}
	ui.Text(c.Key(key), line).FontSize(11).TextColor(col)
}

func (a *App) problemsPanelView(c *ui.Context, p theme.Palette, diags []engineDiagnostic) {
	if len(diags) == 0 {
		ui.Column(c).Grow(1).Center().Children(func() {
			ui.Text(c, "工作区无诊断问题 ✓").FontSize(12).TextColor(p.TextMuted)
		})
		return
	}
	ui.Scroll(c).Grow(1).FillWidth().Children(func() {
		ui.Column(c).Padding(4, 8).Gap(2).Children(func() {
			for i, d := range diags {
				row := ui.Row(c.Key(i)).Padding(4, 8).Gap(8).AlignItems(ui.Center).Radius(theme.RadiusRow)
				if row.Hovered() {
					row.Background(p.Hover)
				}
				row.Children(func() {
					sevColor := p.TextMuted
					switch d.Severity {
					case "error":
						sevColor = p.Error
					case "warning":
						sevColor = p.Warning
					}
					ui.Text(c, strings.ToUpper(d.Severity)).FontSize(10).Bold().TextColor(sevColor)
					ui.Textf(c, "%s:%d:%d", d.RelPath, d.Line, d.Col).FontSize(11).TextColor(p.TextMuted)
					ui.Text(c, d.Message).FontSize(12).TextColor(p.Text).Grow(1)
				})
				row.ContextMenu(func(m *ui.Menu) {
					diag := d
					if m.Item("跳转到问题位置").Chosen() {
						a.pushHistory()
						a.navigateTo(diag.Path, diag.Line, diag.Col)
					}
					if m.Item("快速修复 / 自动导包").Chosen() {
						a.pushHistory()
						a.navigateTo(diag.Path, diag.Line, diag.Col)
						if tab := a.currentTab(); tab != nil {
							a.openQuickFix(tab.doc, tab.editor.Cursor())
						}
					}
					m.Separator()
					if m.Item("复制诊断信息").Chosen() {
						c.WriteClipboard(diag.Message)
						a.statusMsg = "已复制诊断信息"
					}
					if m.Item("复制 文件:行号").Chosen() {
						ref := fmt.Sprintf("%s:%d", diag.RelPath, diag.Line)
						c.WriteClipboard(ref)
						a.statusMsg = "已复制 " + ref
					}
				})
				if row.Clicked() {
					a.pushHistory()
					a.navigateTo(d.Path, d.Line, d.Col)
				}
			}
		})
	})
}

func (a *App) openQuickOpen() {
	a.quickOpen = true
	a.quickQuery = ""
	a.quickSelIdx = 0
}

func (a *App) quickOpenModal(c *ui.Context, p theme.Palette) {
	wincFloatingCard(c, p, &a.quickOpen, 560, func() {
		ui.Column(c).Height(390).FillWidth().Children(func() {
			var submitted bool
			ui.Row(c).Padding(10, 12).Gap(8).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				prevQ := a.quickQuery
				sf := ui.SearchField(c, &a.quickQuery).Grow(1).AutoFocus().Placeholder("快速打开文件 (支持 文件名:行号)...")
				if sf.Submitted() {
					submitted = true
				}
				if a.quickQuery != prevQ {
					a.quickSelIdx = 0
				}
				ui.Text(c, "ESC").FontSize(10).TextColor(p.TextDim)
			})

			rawQ := strings.TrimSpace(a.quickQuery)
			qPart := rawQ
			jumpLine := 0
			if colon := strings.LastIndexByte(rawQ, ':'); colon > 0 {
				var ln int
				if _, err := fmt.Sscanf(rawQ[colon+1:], "%d", &ln); err == nil && ln > 0 {
					qPart = rawQ[:colon]
					jumpLine = ln
				}
			}
			q := strings.ToLower(qPart)
			matches := make([]string, 0, 30)
			absMap := make(map[string]string, 30)
			for _, f := range a.files {
				if q == "" || fuzzyMatchSubseq(strings.ToLower(f.RelPath), q) {
					matches = append(matches, f.RelPath)
					absMap[f.RelPath] = f.AbsPath
					if len(matches) >= 50 {
						break
					}
				}
			}

			if len(matches) == 0 {
				a.quickSelIdx = 0
			} else if a.quickSelIdx >= len(matches) {
				a.quickSelIdx = 0
			} else if a.quickSelIdx < 0 {
				a.quickSelIdx = len(matches) - 1
			}

			if len(matches) > 0 {
				if c.Shortcut(0, ui.KeyDown) {
					a.quickSelIdx = (a.quickSelIdx + 1) % len(matches)
				}
				if c.Shortcut(0, ui.KeyUp) {
					a.quickSelIdx = (a.quickSelIdx - 1 + len(matches)) % len(matches)
				}
				if submitted || c.Shortcut(0, ui.KeyEnter) {
					target := absMap[matches[a.quickSelIdx]]
					a.quickOpen = false
					a.quickQuery = ""
					a.pushHistory()
					if jumpLine > 0 {
						a.navigateTo(target, jumpLine, 1)
					} else {
						a.openFileTab(target)
					}
					return
				}
			}

			ui.Scroll(c).Grow(1).FillWidth().Children(func() {
				ui.Column(c).Padding(6).Gap(2).Children(func() {
					if len(matches) == 0 {
						ui.Text(c, "未找到匹配文件").FontSize(12).TextColor(p.TextMuted).Padding(12, 10)
						return
					}
					for i, rel := range matches {
						idx := i
						sel := idx == a.quickSelIdx
						row := ui.Row(c.Key(rel)).Height(30).Padding(0, 10).Gap(8).AlignItems(ui.Center).Radius(theme.RadiusRow)
						if sel {
							row.Background(p.Selected)
						} else if row.Hovered() {
							row.Background(p.Hover)
						}
						row.Children(func() {
							theme.DrawFileIcon(c, filepath.Base(rel), p)
							ui.Text(c, filepath.Base(rel)).FontSize(12).Bold().TextColor(p.Text)
							ui.Text(c, filepath.ToSlash(filepath.Dir(rel))).FontSize(11).TextColor(p.TextDim).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							if jumpLine > 0 && sel {
								ui.Textf(c, ":%d", jumpLine).FontSize(10.5).Bold().TextColor(p.Accent)
							}
						})
						if row.Clicked() {
							a.quickOpen = false
							a.quickQuery = ""
							a.pushHistory()
							if jumpLine > 0 {
								a.navigateTo(absMap[rel], jumpLine, 1)
							} else {
								a.openFileTab(absMap[rel])
							}
						}
					}
				})
			})
		})
	})
}

func fuzzyMatchSubseq(text, query string) bool {
	if strings.Contains(text, query) {
		return true
	}
	qi := 0
	for i := 0; i < len(text) && qi < len(query); i++ {
		if text[i] == query[qi] {
			qi++
		}
	}
	return qi == len(query)
}

func (a *App) runMainInTerminal(pkg string) {
	if pkg == "" {
		pkg = "."
	}
	projRoot := a.activeProjectRoot()
	label := "run · " + filepath.Base(pkg)
	if pkg == "." {
		label = "run · " + filepath.Base(projRoot)
	}
	cmd := "go run "
	if a.eng != nil && a.eng.UsesModReadonly() {
		cmd += "-mod=readonly "
	}
	cmd += pkg
	a.runCommandInTerminal(label, cmd, projRoot)
}

func (a *App) launchDebugCurrentPkg(mode string) {
	if mode == "debug" {
		if tab := a.currentTab(); tab != nil && isPackageMainFile(tab) {
			pkg := "."
			_, localRel := a.gitRepoPathFor(tab.doc.AbsPath)
			if dir := filepath.ToSlash(filepath.Dir(filepath.ToSlash(localRel))); dir != "." && dir != "" {
				pkg = "./" + dir
			}
			if rc := a.findMatchingRunConfig(pkg, "debug"); rc != nil {
				a.debugRunConfig(*rc)
				return
			}
			a.launchDebugPackage("debug", pkg)
			return
		}
		if rc, ok := a.pickedRunConfig(); ok && isDelveDebuggable(rc) && rc.EffectiveKind() == "go-run" {
			a.debugRunConfig(rc)
			return
		}
		if mains := a.workspaceMainPackages(); len(mains) > 0 {
			if rc := a.findMatchingRunConfig(mains[0], "debug"); rc != nil {
				a.debugRunConfig(*rc)
				return
			}
			a.launchDebugPackage("debug", mains[0])
			return
		}
	}

	pkg := "."
	if tab := a.currentTab(); tab != nil && tab.doc.RelPath != "" && !strings.HasPrefix(tab.doc.RelPath, "..") {
		dir := filepath.ToSlash(filepath.Dir(filepath.ToSlash(tab.doc.RelPath)))
		if dir != "." && dir != "" {
			pkg = "./" + dir
		}
	}
	a.launchDebugPackage(mode, pkg)
}

func (a *App) launchDebugPackage(mode, pkg string) {
	if pkg == "" {
		pkg = "."
	}
	a.launchDebugConfig(pkg, dap.LaunchConfig{
		Mode:    mode,
		Program: pkg,
	})
}

func (a *App) attachDebugPID(pid int) {
	a.launchDebugConfig(fmt.Sprintf("PID %d", pid), dap.LaunchConfig{
		Mode:      "attach",
		ProcessID: pid,
	})
}

// launchDebugConfig is the unified debug launcher used by the Debug panel,
// gutter ▶ popups, Run Configurations, Tests panel, and ⌃D shortcut.
func (a *App) launchDebugConfig(label string, cfg dap.LaunchConfig) {
	if cfg.Mode == "" {
		cfg.Mode = "debug"
	}
	if cfg.Mode != "attach" && cfg.ProcessID <= 0 && strings.TrimSpace(cfg.Program) == "" {
		cfg.Program = "."
	}
	if label == "" {
		label = cfg.Program
	}
	cfgCopy := cfg
	a.lastDebugCfg = &cfgCopy
	a.lastDebugLabel = label
	a.selectedFrameID = 0
	a.selectedGoroutineID = 0
	a.expandedVars = make(map[int]bool)
	a.varChildren = make(map[int][]dap.Variable)
	a.evalOutput = ""
	a.showBottom = true
	a.bottomTab = bottomDebug
	a.statusMsg = fmt.Sprintf(a.tr("正在编译并启动 Delve (%s)...", "Launching Delve (%s)..."), label)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		_, err := a.eng.DebugLaunch(ctx, cfg)
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			if err != nil {
				if errors.Is(err, context.Canceled) {
					a.statusMsg = a.tr("已取消调试启动", "Debug launch cancelled")
					return
				}
				shortErr := strings.TrimSpace(err.Error())
				if nl := strings.IndexByte(shortErr, '\n'); nl > 0 {
					shortErr = strings.TrimSpace(shortErr[:nl]) + " — " + strings.TrimSpace(shortErr[nl+1:])
				}
				if len(shortErr) > 160 {
					shortErr = shortErr[:160] + "…"
				}
				a.statusMsg = a.tr("启动调试失败: ", "Debug launch failed: ") + shortErr
				a.notifyToast(a.tr("启动调试失败", "Debug Launch Failed"), shortErr, "error")
			} else {
				a.statusMsg = fmt.Sprintf(a.tr("正在调试 %s (%s)", "Debugging %s (%s)"), label, cfg.Mode)
			}
		})
	}()
}

func (a *App) controlDebug(action string) {
	a.selectedFrameID = 0
	a.expandedVars = make(map[int]bool)
	a.varChildren = make(map[int][]dap.Variable)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := a.eng.DebugControl(ctx, action)
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			if err != nil {
				a.statusMsg = "Debug " + action + ": " + err.Error()
			}
		})
	}()
}

func (a *App) triggerSmartStepInto() {
	frameID := a.selectedFrameID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		targets, err := a.eng.DebugStepInTargets(ctx, frameID)
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			if err != nil || len(targets) <= 1 {
				if len(targets) == 1 {
					tid := targets[0].ID
					go func() {
						ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
						defer cancel2()
						_, _ = a.eng.DebugStepInTarget(ctx2, tid)
					}()
				} else {
					a.controlDebug("step_in")
				}
				return
			}
			a.smartStepTargets = targets
			a.smartStepOpen = true
		})
	}()
}

func (a *App) smartStepModal(c *ui.Context, p theme.Palette) {
	if !a.smartStepOpen || len(a.smartStepTargets) == 0 {
		return
	}
	wincFloatingCard(c, p, &a.smartStepOpen, 400, func() {
		ui.Column(c).FillWidth().Padding(10, 12).Gap(6).Children(func() {
			ui.Text(c, fmt.Sprintf("智能步入目标 (Smart Step Into · %s)", a.shortcutHint(keymap.ActionSmartStepInto))).FontSize(12).Bold().TextColor(p.Text)
			for i, tgt := range a.smartStepTargets {
				t := tgt
				row := ui.Row(c.Key(fmt.Sprintf("sst-%d-%d", i, t.ID))).Height(26).Padding(0, 8).Gap(8).
					AlignItems(ui.Center).Radius(theme.RadiusRow)
				if row.Hovered() {
					row.Background(p.Hover)
				}
				row.Children(func() {
					theme.DrawIcon(c, theme.IconSmartStep, 12, p.AIViolet)
					ui.Text(c, t.Label).FontSize(12).TextColor(p.Text).Grow(1)
				})
				if row.Clicked() {
					a.smartStepOpen = false
					a.selectedFrameID = 0
					a.expandedVars = make(map[int]bool)
					a.varChildren = make(map[int][]dap.Variable)
					go func() {
						ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
						defer cancel()
						_, _ = a.eng.DebugStepInTarget(ctx, t.ID)
					}()
				}
			}
		})
	})
}

func (a *App) runDebugEval(expr string) {
	frameID := a.selectedFrameID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		res, err := a.eng.DebugEval(ctx, expr, frameID)
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			if err != nil {
				a.evalOutput = "err: " + err.Error()
				a.evalHistory = append([]evalHistoryItem{{Expr: expr, Output: err.Error(), IsErr: true}}, a.evalHistory...)
			} else {
				out := res.Result
				if res.Type != "" {
					out = fmt.Sprintf("%s (%s)", res.Result, res.Type)
				}
				a.evalOutput = fmt.Sprintf("%s => %s", res.Expression, out)
				a.evalHistory = append([]evalHistoryItem{{Expr: res.Expression, Output: out}}, a.evalHistory...)
			}
			if len(a.evalHistory) > 30 {
				a.evalHistory = a.evalHistory[:30]
			}
		})
	}()
}

func (a *App) runCurrentPkgTests() {
	pkg := "./..."
	if tab := a.currentTab(); tab != nil && tab.doc.RelPath != "" && !strings.HasPrefix(tab.doc.RelPath, "..") {
		dir := filepath.ToSlash(filepath.Dir(tab.doc.RelPath))
		if dir != "." && dir != "" {
			pkg = "./" + dir
		}
	}
	a.showBottom = true
	a.bottomTab = bottomTests
	a.testRunning = true
	a.statusMsg = fmt.Sprintf(a.tr("正在运行 go test %s...", "Running go test %s..."), pkg)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		rep, err := a.eng.RunTests(ctx, gotools.TestRequest{Package: pkg})
		if a.win == nil {
			a.testRunning = false
			return
		}
		a.win.Update(func() {
			a.testRunning = false
			if err != nil {
				a.statusMsg = a.tr("测试运行失败: ", "Tests failed: ") + err.Error()
			} else {
				a.statusMsg = fmt.Sprintf(a.tr("Tests %s: %d 通过, %d 失败", "Tests %s: %d passed, %d failed"), pkg, rep.Passed, rep.Failed)
			}
		})
	}()
}

func (a *App) runCurrentPkgProfile(kind string) {
	pkg := "."
	if tab := a.currentTab(); tab != nil && tab.doc.RelPath != "" && !strings.HasPrefix(tab.doc.RelPath, "..") {
		dir := filepath.ToSlash(filepath.Dir(tab.doc.RelPath))
		if dir != "." && dir != "" {
			pkg = "./" + dir
		}
	}
	a.showBottom = true
	a.bottomTab = bottomProfiler
	a.statusMsg = fmt.Sprintf(a.tr("正在采集 %s (%s)...", "Profiling %s (%s)..."), pkg, kind)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		_, err := a.eng.RunProfile(ctx, gotools.ProfileRequest{Kind: kind, Package: pkg})
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			if err != nil {
				a.statusMsg = "Profile: " + err.Error()
			} else {
				a.statusMsg = a.tr("性能采样完成: ", "Profile complete: ") + pkg
			}
		})
	}()
}
