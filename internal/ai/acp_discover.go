package ai

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"gode/internal/config"
)

// DiscoveredACP describes one auto-discovered or user-configured Agent Client
// Protocol (ACP) CLI executable that speaks JSON-RPC 2.0 over stdio.
type DiscoveredACP struct {
	ID      string            `json:"id"`     // stable backend ID, e.g. "acp:antigravity", "acp:cursor", "acp:codex-acp"
	Name    string            `json:"name"`   // friendly display label, e.g. "Antigravity", "Cursor Agent"
	Binary  string            `json:"binary"` // binary basename, e.g. "agy"
	Path    string            `json:"path"`   // resolved absolute path
	Args    []string          `json:"args"`   // CLI arguments to enter ACP stdio mode
	Env     map[string]string `json:"env,omitempty"`
	Source  string            `json:"source"`  // "catalog", "wildcard", "custom"
	Enabled bool              `json:"enabled"` // false if explicitly disabled in settings
}

// DiscoverACPOptions configures ACP CLI auto-discovery. Zero value searches
// PATH plus standard user binary locations and probes ambiguous binaries.
type DiscoverACPOptions struct {
	SearchDirs       []string                 // extra/override directories to scan
	SkipDefaultPaths bool                     // test-only: scan only SearchDirs, skip PATH & standard dirs
	SkipProbe        bool                     // test-only: skip running `--help` verification probes
	CustomACPs       []config.CustomACPConfig // user-configured custom ACP CLIs
	DisabledCLIs     map[string]bool          // backend IDs marked disabled in settings
}

type acpCatalogEntry struct {
	ID          string
	Name        string
	Binaries    []string // executable basenames to try in priority order
	Args        []string // arguments to start ACP stdio mode
	ProbeHelp   bool     // if true, verify `--help` mentions "acp" to avoid false positives (e.g. pressly/goose)
	ProbeNeedle string   // optional substring override (default "acp")
}

// curatedACPCatalog lists well-known coding agent CLIs that support ACP over stdio.
// Note: Claude Code CLI is intentionally excluded because Gode has a native
// ClaudeCLIBackend with first-class MCP, effort, fast mode, and checkpoint integration.
var curatedACPCatalog = []acpCatalogEntry{
	{
		ID:       "acp:antigravity",
		Name:     "Antigravity",
		Binaries: []string{"agy"},
		Args:     []string{"acp", "--stdio"},
	},
	{
		ID:       "acp:cursor",
		Name:     "Cursor Agent",
		Binaries: []string{"cursor-agent"},
		Args:     []string{"acp"},
	},
	{
		ID:       "acp:codex-acp",
		Name:     "Codex (ACP)",
		Binaries: []string{"codex-acp"},
		Args:     nil,
	},
	{
		ID:       "acp:opencode",
		Name:     "OpenCode",
		Binaries: []string{"opencode"},
		Args:     []string{"acp"},
	},
	{
		ID:        "acp:gemini",
		Name:      "Gemini CLI",
		Binaries:  []string{"gemini"},
		Args:      []string{"--experimental-acp"},
		ProbeHelp: true,
	},
	{
		ID:        "acp:goose",
		Name:      "Goose",
		Binaries:  []string{"goose"},
		Args:      []string{"acp"},
		ProbeHelp: true, // avoids matching Go's pressly/goose SQL migration tool
	},
	{
		ID:        "acp:kimi",
		Name:      "Kimi CLI",
		Binaries:  []string{"kimi"},
		Args:      []string{"acp"},
		ProbeHelp: true,
	},
	{
		ID:        "acp:qwen",
		Name:      "Qwen Code",
		Binaries:  []string{"qwen"},
		Args:      []string{"--acp"},
		ProbeHelp: true,
	},
	{
		ID:       "acp:kiro",
		Name:     "Kiro",
		Binaries: []string{"kiro-cli"},
		Args:     []string{"acp"},
	},
	{
		ID:        "acp:copilot",
		Name:      "GitHub Copilot",
		Binaries:  []string{"copilot"},
		Args:      []string{"--acp"},
		ProbeHelp: true,
	},
	{
		ID:       "acp:auggie",
		Name:     "Augment Code",
		Binaries: []string{"auggie"},
		Args:     []string{"--acp"},
	},
	{
		ID:       "acp:zcode",
		Name:     "Zcode",
		Binaries: []string{"zcode"},
		Args:     []string{"acp"},
	},
	{
		ID:       "acp:atomcode",
		Name:     "AtomCode",
		Binaries: []string{"atomcode"},
		Args:     []string{"--acp"},
	},
	{
		ID:        "acp:amp",
		Name:      "Amp",
		Binaries:  []string{"amp"},
		Args:      []string{"acp"},
		ProbeHelp: true,
	},
	{
		ID:        "acp:droid",
		Name:      "Factory Droid",
		Binaries:  []string{"droid"},
		Args:      []string{"acp"},
		ProbeHelp: true,
	},
}

// redundantACPBinaries lists wrappers for CLIs that Gode already supports natively.
var redundantACPBinaries = map[string]bool{
	"claude-acp":       true,
	"claude-code-acp":  true,
	"claude-agent-acp": true,
}

// DiscoverACPCLIs scans PATH, common user binary directories, and custom ACP
// settings to return all installed ACP-capable coding agent CLIs in deterministic order.
func DiscoverACPCLIs(ctx context.Context, opts DiscoverACPOptions) []DiscoveredACP {
	if ctx == nil {
		ctx = context.Background()
	}
	dirs := collectACPSearchDirs(opts)

	var (
		results      []DiscoveredACP
		seenIDs      = make(map[string]bool)
		seenRealPath = make(map[string]bool)
	)

	// 1. Curated catalog entries (in stable priority order, probing ambiguous ones concurrently).
	type catalogCandidate struct {
		idx   int
		entry acpCatalogEntry
		bin   string
		path  string
	}
	var candidates []catalogCandidate
	for idx, entry := range curatedACPCatalog {
		for _, bin := range entry.Binaries {
			if p := findExecutableInDirs(bin, dirs); p != "" {
				candidates = append(candidates, catalogCandidate{
					idx:   idx,
					entry: entry,
					bin:   bin,
					path:  p,
				})
				break
			}
		}
	}

	probeOK := make([]bool, len(candidates))
	var wg sync.WaitGroup
	for i, cand := range candidates {
		if opts.SkipProbe || !cand.entry.ProbeHelp {
			probeOK[i] = true
			continue
		}
		wg.Add(1)
		go func(i int, c catalogCandidate) {
			defer wg.Done()
			needle := c.entry.ProbeNeedle
			if needle == "" {
				needle = "acp"
			}
			probeOK[i] = probeBinaryHelp(ctx, c.path, needle)
		}(i, cand)
	}
	wg.Wait()

	for i, cand := range candidates {
		if !probeOK[i] {
			continue
		}
		rp := canonicalRealPath(cand.path)
		if seenIDs[cand.entry.ID] || (rp != "" && seenRealPath[rp]) {
			continue
		}
		seenIDs[cand.entry.ID] = true
		if rp != "" {
			seenRealPath[rp] = true
		}
		results = append(results, DiscoveredACP{
			ID:      cand.entry.ID,
			Name:    cand.entry.Name,
			Binary:  cand.bin,
			Path:    cand.path,
			Args:    append([]string(nil), cand.entry.Args...),
			Source:  "catalog",
			Enabled: !opts.DisabledCLIs[cand.entry.ID],
		})
	}

	// 2. Wildcard scan for third-party `*-acp` / `*-acp-server` executables.
	var wildcards []DiscoveredACP
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			if ent.IsDir() {
				continue
			}
			rawName := ent.Name()
			base := stripExeSuffix(rawName)
			low := strings.ToLower(base)
			if !strings.HasSuffix(low, "-acp") && !strings.HasSuffix(low, "-acp-server") {
				continue
			}
			if redundantACPBinaries[low] {
				continue
			}
			full := filepath.Join(dir, rawName)
			if !isExecutableFile(full) {
				continue
			}
			rp := canonicalRealPath(full)
			id := "acp:" + sanitizeACPID(low)
			if seenIDs[id] || (rp != "" && seenRealPath[rp]) {
				continue
			}
			seenIDs[id] = true
			if rp != "" {
				seenRealPath[rp] = true
			}
			wildcards = append(wildcards, DiscoveredACP{
				ID:      id,
				Name:    prettyACPName(base),
				Binary:  base,
				Path:    full,
				Source:  "wildcard",
				Enabled: !opts.DisabledCLIs[id],
			})
		}
	}
	sort.Slice(wildcards, func(i, j int) bool {
		return wildcards[i].Name < wildcards[j].Name
	})
	results = append(results, wildcards...)

	// 3. User-defined custom ACP CLIs from settings.
	for _, custom := range opts.CustomACPs {
		cmdStr := strings.TrimSpace(custom.Command)
		if cmdStr == "" {
			continue
		}
		id := strings.TrimSpace(custom.ID)
		if id == "" {
			id = "acp:custom:" + sanitizeACPID(filepath.Base(cmdStr))
		} else if !strings.HasPrefix(id, "acp:") {
			id = "acp:custom:" + sanitizeACPID(id)
		}
		if seenIDs[id] {
			continue
		}
		resolved := resolveCustomExecutable(cmdStr, dirs)
		if resolved == "" {
			resolved = cmdStr
		}
		name := strings.TrimSpace(custom.Name)
		if name == "" {
			name = prettyACPName(stripExeSuffix(filepath.Base(cmdStr)))
		}
		seenIDs[id] = true
		var envCopy map[string]string
		if len(custom.Env) > 0 {
			envCopy = make(map[string]string, len(custom.Env))
			for k, v := range custom.Env {
				envCopy[k] = v
			}
		}
		results = append(results, DiscoveredACP{
			ID:      id,
			Name:    name,
			Binary:  stripExeSuffix(filepath.Base(cmdStr)),
			Path:    resolved,
			Args:    append([]string(nil), custom.Args...),
			Env:     envCopy,
			Source:  "custom",
			Enabled: !opts.DisabledCLIs[id],
		})
	}

	return results
}

func collectACPSearchDirs(opts DiscoverACPOptions) []string {
	seen := make(map[string]bool)
	var dirs []string
	add := func(d string) {
		d = strings.TrimSpace(d)
		if d == "" {
			return
		}
		d = filepath.Clean(d)
		if seen[d] {
			return
		}
		if info, err := os.Stat(d); err == nil && info.IsDir() {
			seen[d] = true
			dirs = append(dirs, d)
		}
	}

	for _, d := range opts.SearchDirs {
		add(d)
	}
	if opts.SkipDefaultPaths {
		return dirs
	}

	// PATH directories first (respects user's preferred installations).
	for _, d := range filepath.SplitList(os.Getenv("PATH")) {
		add(d)
	}

	// Standard macOS/Linux/Windows user tool locations (important when launched
	// from Finder/Dock where login shell PATH may be incomplete).
	home, _ := os.UserHomeDir()
	if home != "" {
		add(filepath.Join(home, ".local", "bin"))
		add(filepath.Join(home, "bin"))
		add(filepath.Join(home, "go", "bin"))
		add(filepath.Join(home, ".cargo", "bin"))
		add(filepath.Join(home, ".npm-global", "bin"))
		add(filepath.Join(home, ".bun", "bin"))
		add(filepath.Join(home, ".volta", "bin"))
		add(filepath.Join(home, ".antigravity", "bin"))
	}
	if runtime.GOOS != "windows" {
		add("/opt/homebrew/bin")
		add("/usr/local/bin")
	}
	return dirs
}

func findExecutableInDirs(name string, dirs []string) string {
	candidates := []string{name}
	if runtime.GOOS == "windows" && filepath.Ext(name) == "" {
		candidates = []string{name + ".exe", name + ".cmd", name + ".bat", name}
	}
	for _, dir := range dirs {
		for _, c := range candidates {
			full := filepath.Join(dir, c)
			if isExecutableFile(full) {
				return full
			}
		}
	}
	return ""
}

func resolveCustomExecutable(cmdStr string, dirs []string) string {
	if filepath.IsAbs(cmdStr) || strings.ContainsRune(cmdStr, filepath.Separator) {
		if isExecutableFile(cmdStr) {
			return cmdStr
		}
		return ""
	}
	if found := findExecutableInDirs(cmdStr, dirs); found != "" {
		return found
	}
	if found, err := exec.LookPath(cmdStr); err == nil {
		return found
	}
	return ""
}

func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		ext := strings.ToLower(filepath.Ext(path))
		return ext == ".exe" || ext == ".cmd" || ext == ".bat" || ext == ".ps1" || ext == ""
	}
	return info.Mode().Perm()&0o111 != 0
}

func canonicalRealPath(path string) string {
	rp, err := filepath.EvalSymlinks(path)
	if err != nil {
		return filepath.Clean(path)
	}
	return filepath.Clean(rp)
}

func probeBinaryHelp(ctx context.Context, binPath, needle string) bool {
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pctx, binPath, "--help")
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	_ = cmd.Run()
	return strings.Contains(strings.ToLower(buf.String()), strings.ToLower(needle))
}

func stripExeSuffix(name string) string {
	if runtime.GOOS == "windows" {
		lower := strings.ToLower(name)
		for _, ext := range []string{".exe", ".cmd", ".bat", ".ps1"} {
			if strings.HasSuffix(lower, ext) {
				return name[:len(name)-len(ext)]
			}
		}
	}
	return name
}

func sanitizeACPID(s string) string {
	var sb strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			sb.WriteRune(r)
		} else {
			sb.WriteByte('-')
		}
	}
	out := strings.Trim(sb.String(), "-")
	if out == "" {
		return "agent"
	}
	return out
}

func prettyACPName(bin string) string {
	trimmed := strings.TrimSuffix(strings.TrimSuffix(bin, "-acp-server"), "-acp")
	if trimmed == "" {
		trimmed = bin
	}
	parts := strings.FieldsFunc(trimmed, func(r rune) bool { return r == '-' || r == '_' })
	for i, p := range parts {
		if p != "" {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	if len(parts) == 0 {
		return bin
	}
	return strings.Join(parts, " ") + " (ACP)"
}
