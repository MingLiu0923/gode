package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gode/internal/theme"
)

func TestBuildLSPConfigsDefaultsIncludeBuiltins(t *testing.T) {
	cfg := Default()
	servers := cfg.BuildLSPConfigs()

	keys := make([]string, 0, len(servers))
	for _, s := range servers {
		keys = append(keys, s.CanonicalKey())
	}
	for _, want := range []string{"go", "typescript", "python", "rust", "java"} {
		if !slices.Contains(keys, want) {
			t.Fatalf("expected built-in LSP %q in %v", want, keys)
		}
	}
}

func TestBuildLSPConfigsCustomOverridesDisableAndPersistence(t *testing.T) {
	disabled := false
	enabled := true

	cfg := Default()
	cfg.LSPServers = map[string]LSPServerSetting{
		"java": {
			Enabled: &disabled,
		},
		"python": {
			Enabled: &enabled,
			Name:    "my-py-lsp",
			Command: "/opt/bin/pyright-langserver",
			Args:    []string{"--stdio"},
			Settings: map[string]any{
				"python": map[string]any{"analysis": map[string]any{"typeCheckingMode": "basic"}},
			},
		},
		"zig": {
			Enabled:    &enabled,
			Command:    "zls",
			Extensions: []string{"zig", ".zon"},
		},
	}

	path := filepath.Join(t.TempDir(), "settings.json")
	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	loaded := Load(path)
	servers := loaded.BuildLSPConfigs()

	byKey := map[string]struct {
		name string
		cmd  string
		args []string
		exts []string
	}{}
	for _, s := range servers {
		byKey[s.CanonicalKey()] = struct {
			name string
			cmd  string
			args []string
			exts []string
		}{s.Name, s.Command, s.Args, s.Extensions}
	}

	if _, ok := byKey["java"]; ok {
		t.Fatalf("expected java LSP to be disabled")
	}
	py, ok := byKey["python"]
	if !ok || py.name != "my-py-lsp" || py.cmd != "/opt/bin/pyright-langserver" || !slices.Equal(py.args, []string{"--stdio"}) {
		t.Fatalf("unexpected python override: %+v", py)
	}
	zig, ok := byKey["zig"]
	if !ok || zig.cmd != "zls" || !slices.Equal(zig.exts, []string{".zig", ".zon"}) {
		t.Fatalf("unexpected custom zig server: %+v", zig)
	}
}

func TestSettingsRoundTripAtomicAndThemeMigration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")

	// 1. Legacy JSON without theme_mode should migrate cleanly into dark + ember.
	if err := os.WriteFile(path, []byte(`{"theme":"ember","font_size":14}`), 0o644); err != nil {
		t.Fatalf("write legacy settings: %v", err)
	}
	legacy := Load(path)
	if legacy.Theme != theme.Ember {
		t.Fatalf("legacy.Theme = %q, want ember", legacy.Theme)
	}
	if legacy.ThemeMode != "dark" || legacy.DarkTheme != "ember" {
		t.Fatalf("legacy theme migration got mode=%q dark=%q, want dark/ember", legacy.ThemeMode, legacy.DarkTheme)
	}
	if got := legacy.EffectiveTheme(false); got != "ember" {
		t.Fatalf("EffectiveTheme(false) = %q, want ember", got)
	}
	if !legacy.HotExit || !legacy.RestoreLastWorkspace || !legacy.RememberWindowBounds || !legacy.TerminalShellIntegration {
		t.Fatalf("expected default-true flags to be enabled for legacy JSON")
	}
	if !legacy.ModuleEnabled("git") || !legacy.ModuleEnabled("terminal") || !legacy.ModuleEnabled("lsp") {
		t.Fatalf("expected all modules enabled by default")
	}

	// 2. Full settings round-trip including turning default-true flags OFF.
	cfg := Default()
	cfg.ThemeMode = "system"
	cfg.LightTheme = "paper"
	cfg.DarkTheme = "tokyo"
	cfg.Locale = "en"
	cfg.AutoSave = true
	cfg.HotExit = false
	cfg.RestoreLastWorkspace = false
	cfg.RememberWindowBounds = false
	cfg.FontThicken = false
	cfg.LineNumbers = "relative"
	cfg.CursorShape = "block"
	cfg.Whitespace = "selection"
	cfg.TabSize = 2
	cfg.InsertSpaces = true
	cfg.DiffStyle = "inline"
	cfg.DiffIgnoreWhitespace = true
	cfg.DefaultShell = "/opt/homebrew/bin/fish"
	cfg.TerminalPrompt = "❯ "
	cfg.TerminalFontWeight = "semibold"
	cfg.TerminalCursorStyle = "underline"
	cfg.TerminalCursorBlink = true
	cfg.TerminalShellIntegration = false
	cfg.SetModuleEnabled("git", false)

	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	// Verify atomic save left no temp files behind.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "settings.json" {
		t.Fatalf("unexpected files in dir after atomic Save: %v", entries)
	}

	got := Load(path)
	if got.EffectiveTheme(false) != "paper" || got.EffectiveTheme(true) != "tokyo" {
		t.Fatalf("EffectiveTheme system pair = (%q, %q), want (paper, tokyo)", got.EffectiveTheme(false), got.EffectiveTheme(true))
	}
	if got.Locale != "en" || !got.AutoSave || got.HotExit || got.RestoreLastWorkspace || got.RememberWindowBounds || got.FontThicken {
		t.Fatalf("unexpected bool/locale fields after reload: %+v", got)
	}
	if got.LineNumbers != "relative" || got.CursorShape != "block" || got.Whitespace != "selection" || got.TabSize != 2 || !got.InsertSpaces {
		t.Fatalf("unexpected editor fields after reload: %+v", got)
	}
	if got.DiffStyle != "inline" || !got.DiffIgnoreWhitespace {
		t.Fatalf("unexpected diff fields after reload: style=%q ignoreWS=%v", got.DiffStyle, got.DiffIgnoreWhitespace)
	}
	if got.DefaultShell != "/opt/homebrew/bin/fish" || got.TerminalPrompt != "❯ " || got.TerminalFontWeight != "semibold" || got.TerminalCursorStyle != "underline" || !got.TerminalCursorBlink || got.TerminalShellIntegration {
		t.Fatalf("unexpected terminal fields after reload: %+v", got)
	}
	if got.ModuleEnabled("git") || !got.ModuleEnabled("terminal") {
		t.Fatalf("unexpected ModuleEnabled state: git=%v terminal=%v", got.ModuleEnabled("git"), got.ModuleEnabled("terminal"))
	}
}

func TestSessionHotExitRoundTrip(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ws := t.TempDir()

	want := WorkspaceSession{
		OpenFiles:           []string{"main.go", "README.md"},
		ActiveFile:          "main.go",
		Cursors:             map[string]CursorPos{"main.go": {Line: 12, Col: 4}},
		UnsavedBuffers:      map[string]string{"main.go": "package main\n// unsaved hot exit"},
		WindowWidth:         1440,
		WindowHeight:        900,
		SidebarWidth:        260,
		TerminalHeight:      280,
		GitLogHeight:        240,
		GitLogOpen:          true,
		TerminalOpen:        true,
		TerminalDockedRight: true,
		SplitRightTabs:      []string{"README.md"},
		ActiveSplitTab:      "README.md",
	}
	if err := SaveSession(ws, want); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
	got := LoadSession(ws)
	if got == nil {
		t.Fatalf("LoadSession returned nil")
	}
	if got.UnsavedBuffers["main.go"] != want.UnsavedBuffers["main.go"] {
		t.Fatalf("UnsavedBuffers mismatch: %+v", got.UnsavedBuffers)
	}
	if got.WindowWidth != 1440 || got.WindowHeight != 900 || got.TerminalHeight != 280 || got.GitLogHeight != 240 {
		t.Fatalf("unexpected bounds: %+v", got)
	}
	if !got.GitLogOpen || !got.TerminalOpen || !got.TerminalDockedRight || got.ActiveSplitTab != "README.md" {
		t.Fatalf("unexpected layout flags: %+v", got)
	}
}

func TestDetectProjectRunConfigsMultiLanguage(t *testing.T) {
	root := t.TempDir()

	// Go project with cmd/api
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module demo\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "cmd", "api"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "cmd", "api", "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Node project with pnpm
	if err := os.WriteFile(filepath.Join(root, "pnpm-lock.yaml"), []byte("lockfileVersion: 9\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"scripts":{"dev":"vite","build":"vite build","test":"vitest"}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Rust project
	if err := os.WriteFile(filepath.Join(root, "Cargo.toml"), []byte("[package]\nname = \"demo\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Python project with uv
	if err := os.WriteFile(filepath.Join(root, "uv.lock"), []byte("version = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pyproject.toml"), []byte("[project]\nname = \"demo\"\n[project.scripts]\nserve = \"demo:main\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Makefile
	if err := os.WriteFile(filepath.Join(root, "Makefile"), []byte(".PHONY: build test\nFOO := bar\nbuild:\n\tgo build ./...\ntest:\n\tgo test ./...\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	detected := DetectProjectRunConfigs(root)
	cmds := make([]string, 0, len(detected))
	for _, rc := range detected {
		if !rc.AutoDetected {
			t.Errorf("expected AutoDetected=true for %+v", rc)
		}
		cmds = append(cmds, rc.ShellCommand())
	}
	joined := strings.Join(cmds, "\n")
	for _, want := range []string{
		"go run ./cmd/api",
		"go test -v ./...",
		"go build ./...",
		"pnpm run dev",
		"cargo run",
		"uv run pytest",
		"uv run serve",
		"make build",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("expected detected command %q in:\n%s", want, joined)
		}
	}

	// Verify generalized RunConfig helpers.
	custom := RunConfig{
		Name:        "Custom Tool",
		Kind:        "command",
		Command:     "mytool",
		CommandArgs: []string{"--flag", "hello world"},
		CommandEnv:  []string{"FOO=bar"},
		WorkingDir:  "sub",
	}
	if custom.EffectiveKind() != "command" || custom.EffectiveWorkDir() != "sub" {
		t.Fatalf("unexpected effective helpers: %+v", custom)
	}
	if got := custom.ShellCommand(); got != `FOO=bar mytool --flag "hello world"` {
		t.Fatalf("ShellCommand = %q", got)
	}
}

func TestAutoSaveAndFormatterSettingsPersistenceAndMigration(t *testing.T) {
	dir := t.TempDir()

	// Legacy config with only auto_save: true migrates cleanly to afterDelay.
	legacyPath := filepath.Join(dir, "legacy.json")
	if err := os.WriteFile(legacyPath, []byte(`{"auto_save": true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	migrated := Load(legacyPath)
	if migrated.EffectiveAutoSaveMode() != "afterDelay" {
		t.Fatalf("expected legacy auto_save=true to migrate to afterDelay, got %q", migrated.EffectiveAutoSaveMode())
	}
	if migrated.EffectiveAutoSaveDelayMs() != 1000 {
		t.Fatalf("expected default delay 1000ms, got %d", migrated.EffectiveAutoSaveDelayMs())
	}
	if !migrated.FmtOnAutoSave || !migrated.FormatOrganizeImports {
		t.Fatalf("expected FmtOnAutoSave and FormatOrganizeImports defaults to be true")
	}

	// Explicit AutoSaveMode + Formatters round-trip cleanly.
	cfgPath := filepath.Join(dir, "settings.json")
	cfg := Default()
	cfg.AutoSaveMode = "onFocusChange"
	cfg.AutoSaveDelayMs = 2000
	cfg.FmtOnAutoSave = false
	cfg.SetFormatter("go", "goimports")
	cfg.SetFormatter("web", "prettier")
	cfg.SetFormatter("python", "auto") // auto removes map entry
	if err := Save(cfgPath, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	got := Load(cfgPath)
	if got.EffectiveAutoSaveMode() != "onFocusChange" || !got.AutoSave {
		t.Fatalf("expected onFocusChange + AutoSave=true, got mode=%q auto=%v", got.AutoSaveMode, got.AutoSave)
	}
	if got.EffectiveAutoSaveDelayMs() != 2000 || got.FmtOnAutoSave {
		t.Fatalf("expected delay=2000 and FmtOnAutoSave=false, got delay=%d fmt=%v", got.AutoSaveDelayMs, got.FmtOnAutoSave)
	}
	if got.FormatterFor("go") != "goimports" || got.FormatterFor("web") != "prettier" || got.FormatterFor("python") != "auto" {
		t.Fatalf("unexpected formatters map: %+v", got.Formatters)
	}
}

func TestGoplsMemoryProfileExcludeAndScopedDirsPersistence(t *testing.T) {
	cfg := Default()
	if cfg.EffectiveGoplsMemoryProfile() != "balanced" {
		t.Fatalf("default GoplsMemoryProfile = %q, want balanced", cfg.EffectiveGoplsMemoryProfile())
	}
	if cfg.EffectiveGoplsMemLimit() != "1GiB" {
		t.Fatalf("default EffectiveGoplsMemLimit = %q, want 1GiB", cfg.EffectiveGoplsMemLimit())
	}

	cases := map[string]string{
		"low":         "768MiB",
		"balanced":    "1GiB",
		"performance": "2GiB",
		"unlimited":   "off",
	}
	for prof, wantLimit := range cases {
		cfg.GoplsMemoryProfile = prof
		if got := cfg.EffectiveGoplsMemLimit(); got != wantLimit {
			t.Fatalf("profile %q -> EffectiveGoplsMemLimit() = %q, want %q", prof, got, wantLimit)
		}
	}

	wsA := filepath.Join(t.TempDir(), "repo-a")
	wsB := filepath.Join(t.TempDir(), "repo-b")
	cfg.GoplsMemoryProfile = "low"
	cfg.GoplsExcludeDirs = []string{"gen", "mock/out"}
	cfg.SetScopedDirsForWorkspace(wsA, []string{"cmd/serve", "app", "./app/", "pkg"})

	cfgPath := filepath.Join(t.TempDir(), "settings.json")
	if err := Save(cfgPath, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	loaded := Load(cfgPath)
	if loaded.EffectiveGoplsMemoryProfile() != "low" || loaded.EffectiveGoplsMemLimit() != "768MiB" {
		t.Fatalf("loaded profile=%q limit=%q", loaded.GoplsMemoryProfile, loaded.EffectiveGoplsMemLimit())
	}
	if !slices.Equal(loaded.GoplsExcludeDirs, []string{"gen", "mock/out"}) {
		t.Fatalf("loaded GoplsExcludeDirs = %v", loaded.GoplsExcludeDirs)
	}
	wantScoped := []string{"app", "cmd/serve", "pkg"}
	if got := loaded.ScopedDirsForWorkspace(wsA); !slices.Equal(got, wantScoped) {
		t.Fatalf("ScopedDirsForWorkspace(wsA) = %v, want %v", got, wantScoped)
	}
	if got := loaded.ScopedDirsForWorkspace(wsB); len(got) != 0 {
		t.Fatalf("ScopedDirsForWorkspace(wsB) = %v, want empty", got)
	}

	var goCfgAFound, goCfgBFound bool
	for _, s := range loaded.BuildLSPConfigsForWorkspace(wsA) {
		if s.CanonicalKey() == "go" {
			goCfgAFound = true
			if s.MemoryLimit != "768MiB" {
				t.Fatalf("go ServerConfig.MemoryLimit = %q, want 768MiB", s.MemoryLimit)
			}
			if !slices.Equal(s.ExtraExcludeDirs, []string{"gen", "mock/out"}) {
				t.Fatalf("go ServerConfig.ExtraExcludeDirs = %v", s.ExtraExcludeDirs)
			}
			if !slices.Equal(s.ScopedDirs, wantScoped) {
				t.Fatalf("go ServerConfig.ScopedDirs = %v, want %v", s.ScopedDirs, wantScoped)
			}
		}
	}
	for _, s := range loaded.BuildLSPConfigsForWorkspace(wsB) {
		if s.CanonicalKey() == "go" {
			goCfgBFound = true
			if len(s.ScopedDirs) != 0 {
				t.Fatalf("wsB go ServerConfig.ScopedDirs = %v, want empty", s.ScopedDirs)
			}
		}
	}
	if !goCfgAFound || !goCfgBFound {
		t.Fatalf("expected built-in go LSP server config in BuildLSPConfigsForWorkspace")
	}
}

func TestGitFavoriteBranchesToggleRenameRemoveAndPersistence(t *testing.T) {
	cfg := Default()
	repoA := t.TempDir()
	repoB := t.TempDir()

	// Star local & remote branches with the same short suffix; must stay separate.
	if !cfg.ToggleFavoriteBranch(repoA, "develop", false) {
		t.Fatalf("expected ToggleFavoriteBranch(develop, local) = true")
	}
	if !cfg.ToggleFavoriteBranch(repoA, "origin/develop", true) {
		t.Fatalf("expected ToggleFavoriteBranch(origin/develop, remote) = true")
	}
	if !cfg.ToggleFavoriteBranch(repoA, "feat/auth/oauth", false) {
		t.Fatalf("expected ToggleFavoriteBranch(feat/auth/oauth, local) = true")
	}

	if !cfg.IsFavoriteBranch(repoA, "develop", false) || cfg.IsFavoriteBranch(repoA, "develop", true) {
		t.Fatalf("expected local develop starred and remote develop unstarred")
	}
	if !cfg.IsFavoriteBranch(repoA, "origin/develop", true) || cfg.IsFavoriteBranch(repoA, "origin/develop", false) {
		t.Fatalf("expected remote origin/develop starred and local origin/develop unstarred")
	}
	if cfg.IsFavoriteBranch(repoB, "develop", false) {
		t.Fatalf("favorites must be scoped per repository")
	}

	// Rename migrates favorite flag cleanly.
	cfg.RenameFavoriteBranch(repoA, "feat/auth/oauth", "feat/auth/oidc")
	if cfg.IsFavoriteBranch(repoA, "feat/auth/oauth", false) || !cfg.IsFavoriteBranch(repoA, "feat/auth/oidc", false) {
		t.Fatalf("expected RenameFavoriteBranch to move star from oauth to oidc")
	}

	// Round-trip save & reload.
	cfgPath := filepath.Join(t.TempDir(), "settings.json")
	if err := Save(cfgPath, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	loaded := Load(cfgPath)
	if !loaded.IsFavoriteBranch(repoA, "develop", false) ||
		!loaded.IsFavoriteBranch(repoA, "origin/develop", true) ||
		!loaded.IsFavoriteBranch(repoA, "feat/auth/oidc", false) {
		t.Fatalf("favorites lost after Save/Load: %+v", loaded.GitFavoriteBranches)
	}

	// Unstar + Remove prunes empty repo key.
	if loaded.ToggleFavoriteBranch(repoA, "develop", false) {
		t.Fatalf("expected second toggle to unstar develop")
	}
	loaded.RemoveFavoriteBranch(repoA, "origin/develop", true)
	loaded.RemoveFavoriteBranch(repoA, "feat/auth/oidc", false)
	if len(loaded.GitFavoriteBranches) != 0 {
		t.Fatalf("expected empty repo favorites map after removing all, got %+v", loaded.GitFavoriteBranches)
	}
}

func TestGoplsBgHibernateSecPersistence(t *testing.T) {
	def := Default()
	if def.EffectiveGoplsBgHibernateSec() != 300 {
		t.Fatalf("default EffectiveGoplsBgHibernateSec = %d, want 300", def.EffectiveGoplsBgHibernateSec())
	}

	// Unset (0) falls back to 300s; -1 disables background hibernation.
	var zero Settings
	if zero.EffectiveGoplsBgHibernateSec() != 300 {
		t.Fatalf("zero EffectiveGoplsBgHibernateSec = %d, want 300", zero.EffectiveGoplsBgHibernateSec())
	}
	def.GoplsBgHibernateSec = -1
	if def.EffectiveGoplsBgHibernateSec() != 0 || def.EffectiveGoplsBgHibernateDuration() != 0 {
		t.Fatalf("expected -1 to disable bg hibernate, got sec=%d dur=%v", def.EffectiveGoplsBgHibernateSec(), def.EffectiveGoplsBgHibernateDuration())
	}

	// Persist disabled (-1) and custom (600) across Save/Load.
	cfgPath := filepath.Join(t.TempDir(), "settings.json")
	if err := Save(cfgPath, def); err != nil {
		t.Fatalf("Save disabled: %v", err)
	}
	if loaded := Load(cfgPath); loaded.EffectiveGoplsBgHibernateSec() != 0 {
		t.Fatalf("expected disabled bg hibernate to survive Save/Load, got %d", loaded.EffectiveGoplsBgHibernateSec())
	}

	def.GoplsBgHibernateSec = 600
	if err := Save(cfgPath, def); err != nil {
		t.Fatalf("Save 600: %v", err)
	}
	if loaded := Load(cfgPath); loaded.EffectiveGoplsBgHibernateSec() != 600 {
		t.Fatalf("expected 600s bg hibernate after Save/Load, got %d", loaded.EffectiveGoplsBgHibernateSec())
	}
}

func TestOpenWindowsSessionSaveLoadAndSanitize(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	dirC := t.TempDir()
	missing := filepath.Join(t.TempDir(), "deleted-repo")

	sessPath := filepath.Join(t.TempDir(), "open_windows.json")
	if err := SaveOpenWindowsTo(sessPath, []string{"/", dirB, dirA, dirB, missing, dirC}); err != nil {
		t.Fatalf("SaveOpenWindowsTo: %v", err)
	}
	got := LoadOpenWindowsFrom(sessPath)
	want := []string{filepath.Clean(dirB), filepath.Clean(dirA), filepath.Clean(dirC)}
	if !slices.Equal(got, want) {
		t.Fatalf("LoadOpenWindowsFrom = %v, want %v", got, want)
	}
}
