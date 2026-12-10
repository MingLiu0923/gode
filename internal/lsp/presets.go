package lsp

import (
	"crypto/sha1"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// ServerCandidate represents one executable option for a built-in language preset.
type ServerCandidate struct {
	Name    string
	Command string
	Args    []string
}

// InstallSpec describes how Gode can install a built-in language server into
// its isolated managed directory (ManagedRootDir) on demand.
type InstallSpec struct {
	Supported  bool
	BinaryName string
	SummaryZh  string
	SummaryEn  string
}

// LanguagePreset describes a built-in multi-candidate LSP preset.
type LanguagePreset struct {
	LanguageID  string
	DisplayName string
	LanguageIDs []string
	Extensions  []string
	RootMarkers []string
	Candidates  []ServerCandidate
	Install     InstallSpec
}

// BuiltinPresets returns the built-in LSP presets supported out of the box:
// Go, TypeScript/JavaScript, Python, Rust, and Java.
func BuiltinPresets() []LanguagePreset {
	return []LanguagePreset{
		{
			LanguageID:  "go",
			DisplayName: "Go",
			LanguageIDs: []string{"go", "go.mod", "go.work"},
			Extensions:  []string{".go", ".mod", ".work"},
			RootMarkers: []string{"go.mod", "go.work"},
			Candidates: []ServerCandidate{
				{Name: "gopls", Command: "gopls", Args: []string{"serve"}},
			},
			Install: InstallSpec{
				Supported:  true,
				BinaryName: "gopls",
				SummaryZh:  "通过 go install 安装 gopls 到 Gode 托管目录",
				SummaryEn:  "Install gopls into Gode's managed directory via go install",
			},
		},
		{
			LanguageID:  "typescript",
			DisplayName: "TypeScript / JavaScript",
			LanguageIDs: []string{"typescript", "typescriptreact", "javascript", "javascriptreact"},
			Extensions:  []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"},
			RootMarkers: []string{"tsconfig.json", "jsconfig.json", "package.json"},
			Candidates: []ServerCandidate{
				{Name: "vtsls", Command: "vtsls", Args: []string{"--stdio"}},
				{Name: "typescript-language-server", Command: "typescript-language-server", Args: []string{"--stdio"}},
			},
			Install: InstallSpec{
				Supported:  true,
				BinaryName: "vtsls",
				SummaryZh:  "在 Gode 托管目录隔离安装 @vtsls/language-server（需本机 npm）",
				SummaryEn:  "Install @vtsls/language-server in Gode's isolated directory (requires npm)",
			},
		},
		{
			LanguageID:  "python",
			DisplayName: "Python",
			LanguageIDs: []string{"python"},
			Extensions:  []string{".py", ".pyi"},
			RootMarkers: []string{"pyproject.toml", "pyrightconfig.json", "setup.py", "requirements.txt"},
			Candidates: []ServerCandidate{
				{Name: "basedpyright", Command: "basedpyright-langserver", Args: []string{"--stdio"}},
				{Name: "pyright", Command: "pyright-langserver", Args: []string{"--stdio"}},
				{Name: "pylsp", Command: "pylsp"},
			},
			Install: InstallSpec{
				Supported:  true,
				BinaryName: "basedpyright-langserver",
				SummaryZh:  "在 Gode 托管目录隔离安装 basedpyright（自动使用 uv / python3 / npm）",
				SummaryEn:  "Install basedpyright in Gode's isolated directory (via uv / python3 / npm)",
			},
		},
		{
			LanguageID:  "rust",
			DisplayName: "Rust",
			LanguageIDs: []string{"rust"},
			Extensions:  []string{".rs"},
			RootMarkers: []string{"Cargo.toml"},
			Candidates: []ServerCandidate{
				{Name: "rust-analyzer", Command: "rust-analyzer"},
			},
			Install: InstallSpec{
				Supported:  true,
				BinaryName: "rust-analyzer",
				SummaryZh:  "从 GitHub Releases 下载预编译 rust-analyzer 到 Gode 托管目录",
				SummaryEn:  "Download prebuilt rust-analyzer from GitHub Releases into Gode's managed directory",
			},
		},
		{
			LanguageID:  "java",
			DisplayName: "Java",
			LanguageIDs: []string{"java"},
			Extensions:  []string{".java"},
			RootMarkers: []string{"pom.xml", "build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts", ".project"},
			Candidates: []ServerCandidate{
				{Name: "jdtls", Command: "jdtls"},
				{Name: "java-language-server", Command: "java-language-server"},
			},
			Install: InstallSpec{
				Supported:  true,
				BinaryName: "jdtls",
				SummaryZh:  "下载 Eclipse jdtls 到 Gode 托管目录（无 JDK 21+ 时自动配置 Temurin JDK 21）",
				SummaryEn:  "Download Eclipse jdtls into Gode's managed directory (auto-provisions Temurin JDK 21 if needed)",
			},
		},
	}
}

// PresetInstallSpec returns the managed install metadata for a built-in language preset.
func PresetInstallSpec(langKey string) (InstallSpec, bool) {
	langKey = strings.ToLower(strings.TrimSpace(langKey))
	for _, pr := range BuiltinPresets() {
		if pr.LanguageID == langKey {
			return pr.Install, pr.Install.Supported
		}
	}
	return InstallSpec{}, false
}

// ManagedRootDir returns Gode's isolated root directory for managed language servers.
// Can be overridden via GODE_LSP_DIR (primarily for custom locations and unit tests).
func ManagedRootDir() string {
	if env := strings.TrimSpace(os.Getenv("GODE_LSP_DIR")); env != "" {
		return filepath.Clean(env)
	}
	if cache, err := os.UserCacheDir(); err == nil && cache != "" {
		return filepath.Join(cache, "gode", "lsp")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".gode", "lsp")
	}
	return filepath.Join(os.TempDir(), "gode-lsp")
}

// ManagedBinDir returns the bin directory containing Gode-managed LSP shims/binaries.
func ManagedBinDir() string {
	return filepath.Join(ManagedRootDir(), "bin")
}

// ManagedBinaryPath returns the full path to a Gode-managed LSP binary if installed.
func ManagedBinaryPath(command string) string {
	command = strings.TrimSpace(command)
	if command == "" || strings.ContainsRune(command, filepath.Separator) {
		return ""
	}
	binDir := ManagedBinDir()
	names := []string{command}
	if runtime.GOOS == "windows" && filepath.Ext(command) == "" {
		names = []string{command + ".exe", command + ".cmd", command + ".bat", command}
	}
	for _, n := range names {
		p := filepath.Join(binDir, n)
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	return ""
}

// IsManagedBinary reports whether command currently resolves to a Gode-managed installation.
func IsManagedBinary(command string) bool {
	return ManagedBinaryPath(command) != ""
}

// BuiltinServerConfigs resolves each built-in language preset to the first installed
// server binary on this machine (falling back to the primary candidate if none are installed).
func BuiltinServerConfigs(autoModReadonly bool) []ServerConfig {
	presets := BuiltinPresets()
	out := make([]ServerConfig, 0, len(presets))
	for _, pr := range presets {
		chosen := pr.Candidates[0]
		for _, cand := range pr.Candidates {
			if ResolveBinary(cand.Command) != "" {
				chosen = cand
				break
			}
		}
		cfg := ServerConfig{
			Name:        chosen.Name,
			Command:     chosen.Command,
			Args:        append([]string(nil), chosen.Args...),
			LanguageID:  pr.LanguageID,
			LanguageIDs: append([]string(nil), pr.LanguageIDs...),
			Extensions:  append([]string(nil), pr.Extensions...),
			RootMarkers: append([]string(nil), pr.RootMarkers...),
		}
		if pr.LanguageID == "go" {
			cfg.DisableAutoModReadonly = !autoModReadonly
		}
		out = append(out, cfg)
	}
	return out
}

// ResolveBinary searches Gode's managed LSP bin directory, PATH, and common
// developer tool directories (Go, Cargo, Homebrew, Volta, nvm, fnm, Bun, pnpm,
// pyenv, Mason, SDKMAN) for command.
func ResolveBinary(command string) string {
	command = strings.TrimSpace(command)
	if command == "" {
		return ""
	}
	if strings.ContainsRune(command, filepath.Separator) {
		if info, err := os.Stat(command); err == nil && !info.IsDir() {
			return command
		}
		return ""
	}
	if managed := ManagedBinaryPath(command); managed != "" {
		return managed
	}
	if p, err := exec.LookPath(command); err == nil {
		return p
	}
	return findToolFallback(command)
}

// jdtlsDataDir returns an isolated Eclipse JDT workspace metadata directory for rootDir
// so launching jdtls never creates clutter inside the user's repository.
func jdtlsDataDir(rootDir string) string {
	sum := sha1.Sum([]byte(filepath.Clean(rootDir)))
	tag := hex.EncodeToString(sum[:8])
	if cache, err := os.UserCacheDir(); err == nil && cache != "" {
		dir := filepath.Join(cache, "gode", "jdtls", tag)
		if err := os.MkdirAll(dir, 0o755); err == nil {
			return dir
		}
	}
	dir := filepath.Join(os.TempDir(), "gode-jdtls", tag)
	_ = os.MkdirAll(dir, 0o755)
	return dir
}
