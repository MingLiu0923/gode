package lsp

import (
	"crypto/sha1"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ServerCandidate represents one executable option for a built-in language preset.
type ServerCandidate struct {
	Name    string
	Command string
	Args    []string
}

// LanguagePreset describes a built-in multi-candidate LSP preset.
type LanguagePreset struct {
	LanguageID  string
	DisplayName string
	LanguageIDs []string
	Extensions  []string
	RootMarkers []string
	Candidates  []ServerCandidate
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
		},
	}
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

// ResolveBinary searches PATH plus common developer tool directories (Go, Cargo,
// Homebrew, Volta, Bun, pnpm, pyenv, Mason, SDKMAN) for command.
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
