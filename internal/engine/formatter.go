package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	goformat "go/format"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"gode/internal/lsp"
)

// ErrNoFormatter is returned by FormatWithExternalTool when no formatter binary
// or built-in formatter is available for the target file's language.
var ErrNoFormatter = errors.New("no formatter available for file")

const defaultExternalFormatTimeout = 15 * time.Second

// EditorConfig holds resolved formatting settings for a file from .editorconfig.
type EditorConfig struct {
	IndentStyle            string `json:"indent_style,omitempty"` // "tab" or "space"
	IndentSize             int    `json:"indent_size,omitempty"`
	TabWidth               int    `json:"tab_width,omitempty"`
	EndOfLine              string `json:"end_of_line,omitempty"` // "lf", "crlf", or "cr"
	TrimTrailingWhitespace *bool  `json:"trim_trailing_whitespace,omitempty"`
	InsertFinalNewline     *bool  `json:"insert_final_newline,omitempty"`
}

func cloneEditorConfig(c EditorConfig) EditorConfig {
	c.TrimTrailingWhitespace = cloneBoolPtr(c.TrimTrailingWhitespace)
	c.InsertFinalNewline = cloneBoolPtr(c.InsertFinalNewline)
	return c
}

// EffectiveTabSize returns the resolved tab/indent width or defaultSize if unset.
func (c EditorConfig) EffectiveTabSize(defaultSize int) int {
	if c.IndentSize > 0 {
		return c.IndentSize
	}
	if c.TabWidth > 0 {
		return c.TabWidth
	}
	return defaultSize
}

// EffectiveInsertSpaces returns whether spaces should be used for indentation,
// falling back to defaultInsertSpaces if indent_style is unset.
func (c EditorConfig) EffectiveInsertSpaces(defaultInsertSpaces bool) bool {
	switch c.IndentStyle {
	case "space":
		return true
	case "tab":
		return false
	default:
		return defaultInsertSpaces
	}
}

// HasNormalization reports whether any text normalization property is configured.
func (c EditorConfig) HasNormalization() bool {
	return c.EndOfLine != "" || c.TrimTrailingWhitespace != nil || c.InsertFinalNewline != nil
}

// LineEndingString returns the literal line-ending sequence ("\n", "\r\n", or
// "\r") configured by EndOfLine, or "" if end_of_line is unset.
func (c EditorConfig) LineEndingString() string {
	switch c.EndOfLine {
	case "lf":
		return "\n"
	case "crlf":
		return "\r\n"
	case "cr":
		return "\r"
	default:
		return ""
	}
}

// ApplyNormalization applies configured end_of_line, trim_trailing_whitespace,
// and insert_final_newline properties to src without touching unconfigured aspects.
func (c EditorConfig) ApplyNormalization(src string) string {
	return ApplyEditorConfig(src, c)
}

// ApplyEditorConfig applies configured .editorconfig EOL, trailing-whitespace,
// and final-newline rules to src.
func ApplyEditorConfig(src string, cfg EditorConfig) string {
	if !cfg.HasNormalization() || src == "" {
		return src
	}

	// Preserve original line ending when end_of_line is not configured.
	origEOL := "\n"
	if strings.Contains(src, "\r\n") {
		origEOL = "\r\n"
	} else if strings.Contains(src, "\r") && !strings.Contains(src, "\n") {
		origEOL = "\r"
	}

	targetEOL := origEOL
	switch cfg.EndOfLine {
	case "lf":
		targetEOL = "\n"
	case "crlf":
		targetEOL = "\r\n"
	case "cr":
		targetEOL = "\r"
	}

	// Normalize internally to LF so line operations are uniform.
	norm := strings.ReplaceAll(src, "\r\n", "\n")
	if origEOL == "\r" || cfg.EndOfLine != "" {
		norm = strings.ReplaceAll(norm, "\r", "\n")
	}

	if cfg.TrimTrailingWhitespace != nil && *cfg.TrimTrailingWhitespace {
		lines := strings.Split(norm, "\n")
		for i, line := range lines {
			lines[i] = strings.TrimRight(line, " \t")
		}
		norm = strings.Join(lines, "\n")
	}

	if cfg.InsertFinalNewline != nil {
		if *cfg.InsertFinalNewline {
			if norm != "" && !strings.HasSuffix(norm, "\n") {
				norm += "\n"
			}
		} else {
			norm = strings.TrimRight(norm, "\n")
		}
	}

	if targetEOL != "\n" {
		norm = strings.ReplaceAll(norm, "\n", targetEOL)
	}
	return norm
}

type ecFileEntry struct {
	dir  string
	data []byte
}

// ParseEditorConfig resolves .editorconfig rules for filePath by walking upward
// from filepath.Dir(filePath) up to root (stopping early at any .editorconfig
// containing `root = true`). Closer .editorconfig files override outer ones.
func ParseEditorConfig(root, filePath string) EditorConfig {
	if strings.TrimSpace(filePath) == "" {
		return EditorConfig{}
	}
	absRoot := ""
	if strings.TrimSpace(root) != "" {
		if a, err := filepath.Abs(root); err == nil {
			absRoot = filepath.Clean(a)
		} else {
			absRoot = filepath.Clean(root)
		}
	}
	absFile := filePath
	if !filepath.IsAbs(absFile) {
		if absRoot != "" {
			absFile = filepath.Join(absRoot, absFile)
		} else if a, err := filepath.Abs(absFile); err == nil {
			absFile = a
		}
	}
	absFile = filepath.Clean(absFile)

	// Walk upward from file's directory up to absRoot (or filesystem root).
	var found []ecFileEntry
	cur := filepath.Dir(absFile)
	for {
		ecPath := filepath.Join(cur, ".editorconfig")
		if data, err := os.ReadFile(ecPath); err == nil {
			found = append(found, ecFileEntry{dir: cur, data: data})
			if editorConfigHasRootTrue(data) {
				break
			}
		}
		if absRoot != "" && cur == absRoot {
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		// Do not walk past absRoot if file is inside absRoot.
		if absRoot != "" && isWithinDir(absFile, absRoot) && !isWithinDir(parent, absRoot) {
			break
		}
		cur = parent
	}

	var cfg EditorConfig
	indentSizeIsTab := false

	// Apply outermost -> innermost so nearer .editorconfig rules take precedence.
	for i := len(found) - 1; i >= 0; i-- {
		ent := found[i]
		rel, err := filepath.Rel(ent.dir, absFile)
		if err != nil {
			continue
		}
		relSlash := filepath.ToSlash(rel)
		applyEditorConfigFile(&cfg, &indentSizeIsTab, relSlash, ent.data)
	}

	if indentSizeIsTab && cfg.TabWidth > 0 {
		cfg.IndentSize = cfg.TabWidth
	}
	if cfg.TabWidth == 0 && cfg.IndentSize > 0 {
		cfg.TabWidth = cfg.IndentSize
	}
	return cfg
}

func isWithinDir(target, dir string) bool {
	target = filepath.Clean(target)
	dir = filepath.Clean(dir)
	if target == dir {
		return true
	}
	rel, err := filepath.Rel(dir, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

func editorConfigHasRootTrue(data []byte) bool {
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(strings.TrimRight(raw, "\r"))
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			// Preamble ended.
			return false
		}
		if eq := strings.IndexByte(line, '='); eq > 0 {
			k := strings.ToLower(strings.TrimSpace(line[:eq]))
			v := strings.ToLower(strings.TrimSpace(line[eq+1:]))
			if k == "root" && v == "true" {
				return true
			}
		}
	}
	return false
}

func applyEditorConfigFile(cfg *EditorConfig, indentSizeIsTab *bool, relSlash string, data []byte) {
	matched := false
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(strings.TrimRight(raw, "\r"))
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			if closeIdx := strings.LastIndexByte(line, ']'); closeIdx > 1 {
				secPat := line[1:closeIdx]
				matched = matchEditorConfigSection(secPat, relSlash)
			} else {
				matched = false
			}
			continue
		}
		if !matched {
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(line[:eq]))
		val := strings.ToLower(strings.TrimSpace(line[eq+1:]))

		switch key {
		case "indent_style":
			switch val {
			case "tab", "space":
				cfg.IndentStyle = val
			case "unset":
				cfg.IndentStyle = ""
			}
		case "indent_size":
			switch val {
			case "tab":
				*indentSizeIsTab = true
				cfg.IndentSize = 0
			case "unset":
				*indentSizeIsTab = false
				cfg.IndentSize = 0
			default:
				if n, err := strconv.Atoi(val); err == nil && n > 0 {
					*indentSizeIsTab = false
					cfg.IndentSize = n
				}
			}
		case "tab_width":
			if val == "unset" {
				cfg.TabWidth = 0
			} else if n, err := strconv.Atoi(val); err == nil && n > 0 {
				cfg.TabWidth = n
			}
		case "end_of_line":
			switch val {
			case "lf", "crlf", "cr":
				cfg.EndOfLine = val
			case "unset":
				cfg.EndOfLine = ""
			}
		case "trim_trailing_whitespace":
			switch val {
			case "true":
				cfg.TrimTrailingWhitespace = BoolPtr(true)
			case "false":
				cfg.TrimTrailingWhitespace = BoolPtr(false)
			case "unset":
				cfg.TrimTrailingWhitespace = nil
			}
		case "insert_final_newline":
			switch val {
			case "true":
				cfg.InsertFinalNewline = BoolPtr(true)
			case "false":
				cfg.InsertFinalNewline = BoolPtr(false)
			case "unset":
				cfg.InsertFinalNewline = nil
			}
		}
	}
}

func matchEditorConfigSection(sectionPat, relSlash string) bool {
	sectionPat = strings.TrimSpace(sectionPat)
	if sectionPat == "" {
		return false
	}
	for _, pat := range expandBraces(sectionPat) {
		if strings.Contains(pat, "/") {
			pat = strings.TrimPrefix(pat, "/")
			if globMatchPath(pat, relSlash) {
				return true
			}
		} else {
			if globMatchSegment(pat, path.Base(relSlash)) || globMatchPath(pat, relSlash) {
				return true
			}
		}
	}
	return false
}

// --- External Formatter Detection & Execution ---

type formatterCandidate struct {
	name            string
	args            []string
	continueOnError bool // try next formatter if this tool doesn't support the file type
}

// FormatterConfig configures per-language formatter selection and import organization.
type FormatterConfig struct {
	// Formatters maps language group ("go", "web", "python", "rust", "java") to:
	//   "auto" (default: LSP first, then best detected CLI tool),
	//   "lsp" / "gopls" (LSP formatting),
	//   "none" (disable formatter),
	//   built-in CLI tool name ("gofmt", "goimports", "gofumpt", "prettier", "biome",
	//   "ruff", "black", "rustfmt", "google-java-format"),
	//   or a custom CLI command string (e.g. "gofumpt -extra" or "prettier --stdin-filepath {file}").
	Formatters      map[string]string
	OrganizeImports bool
}

// FormatterGroupForPath maps a file path and language ID into a canonical
// formatter preference group ("go", "web", "python", "rust", "java", or "").
func FormatterGroupForPath(absPath, langID string) string {
	switch strings.ToLower(strings.TrimSpace(langID)) {
	case "go":
		return "go"
	case "typescript", "typescriptreact", "javascript", "javascriptreact", "json", "jsonc", "css", "scss", "less", "html", "markdown", "yaml":
		return "web"
	case "python":
		return "python"
	case "rust":
		return "rust"
	case "java":
		return "java"
	}
	switch strings.ToLower(filepath.Ext(absPath)) {
	case ".go":
		return "go"
	case ".ts", ".mts", ".cts", ".tsx", ".js", ".mjs", ".cjs", ".jsx", ".json", ".jsonc", ".css", ".scss", ".less", ".html", ".htm", ".md", ".markdown", ".yaml", ".yml":
		return "web"
	case ".py", ".pyi":
		return "python"
	case ".rs":
		return "rust"
	case ".java":
		return "java"
	default:
		return ""
	}
}

type detectFmtCacheEntry struct {
	path      string
	installed bool
	at        time.Time
}

var (
	detectFmtMu    sync.RWMutex
	detectFmtCache = map[string]detectFmtCacheEntry{}
)

// DetectFormatterTool checks whether a built-in formatter binary is installed on PATH
// (or workspace node_modules/.bin) and returns (resolvedPath, installed). Results are
// cached briefly so UI settings rendering never runs repeated filesystem probes per frame.
func DetectFormatterTool(root, toolID string) (string, bool) {
	id := strings.ToLower(strings.TrimSpace(toolID))
	switch id {
	case "", "auto", "none":
		return "", true
	case "lsp":
		return "LSP", true
	}

	cacheKey := root + "\x00" + toolID
	detectFmtMu.RLock()
	if ent, ok := detectFmtCache[cacheKey]; ok && time.Since(ent.at) < 5*time.Second {
		detectFmtMu.RUnlock()
		return ent.path, ent.installed
	}
	detectFmtMu.RUnlock()

	var resolved string
	var installed bool
	switch id {
	case "gopls":
		resolved = resolveFormatterBinary(root, "gopls")
		installed = resolved != ""
	case "gofmt":
		if p := resolveFormatterBinary(root, "gofmt"); p != "" {
			resolved, installed = p, true
		} else {
			resolved, installed = "built-in go/format", true
		}
	case "goimports", "gofumpt", "prettier", "biome", "ruff", "black", "rustfmt", "google-java-format":
		resolved = resolveFormatterBinary(root, id)
		installed = resolved != ""
	default:
		parts := splitCommandLine(toolID)
		if len(parts) > 0 {
			resolved = resolveFormatterBinary(root, parts[0])
			installed = resolved != ""
		}
	}

	detectFmtMu.Lock()
	if len(detectFmtCache) > 128 {
		clear(detectFmtCache)
	}
	detectFmtCache[cacheKey] = detectFmtCacheEntry{path: resolved, installed: installed, at: time.Now()}
	detectFmtMu.Unlock()
	return resolved, installed
}

// FormatWithSelectedTool runs an explicitly chosen external formatter ID or custom
// CLI command string against src (piped via stdin/stdout).
func FormatWithSelectedTool(ctx context.Context, root, absPath, src, tool string) (string, string, error) {
	raw := strings.TrimSpace(tool)
	id := strings.ToLower(raw)
	switch id {
	case "gofmt":
		if bin := resolveFormatterBinary(root, "gofmt"); bin != "" {
			out, err := runStdinFormatter(ctx, root, bin, nil, src)
			return out, "gofmt", err
		}
		b, err := goformat.Source([]byte(src))
		if err != nil {
			return "", "go/format", fmt.Errorf("go/format: %w", err)
		}
		return string(b), "go/format", nil
	case "goimports":
		bin := resolveFormatterBinary(root, "goimports")
		if bin == "" {
			return "", "goimports", fmt.Errorf("goimports not found in PATH")
		}
		out, err := runStdinFormatter(ctx, root, bin, nil, src)
		return out, "goimports", err
	case "gofumpt":
		bin := resolveFormatterBinary(root, "gofumpt")
		if bin == "" {
			return "", "gofumpt", fmt.Errorf("gofumpt not found in PATH")
		}
		out, err := runStdinFormatter(ctx, root, bin, nil, src)
		return out, "gofumpt", err
	case "prettier":
		bin := resolveFormatterBinary(root, "prettier")
		if bin == "" {
			return "", "prettier", fmt.Errorf("prettier not found in PATH or node_modules/.bin")
		}
		out, err := runStdinFormatter(ctx, root, bin, []string{"--stdin-filepath", absPath}, src)
		return out, "prettier", err
	case "biome":
		bin := resolveFormatterBinary(root, "biome")
		if bin == "" {
			return "", "biome", fmt.Errorf("biome not found in PATH or node_modules/.bin")
		}
		out, err := runStdinFormatter(ctx, root, bin, []string{"format", "--stdin-file-path", absPath}, src)
		return out, "biome", err
	case "ruff":
		bin := resolveFormatterBinary(root, "ruff")
		if bin == "" {
			return "", "ruff", fmt.Errorf("ruff not found in PATH")
		}
		out, err := runStdinFormatter(ctx, root, bin, []string{"format", "--stdin-filename", absPath, "-"}, src)
		return out, "ruff", err
	case "black":
		bin := resolveFormatterBinary(root, "black")
		if bin == "" {
			return "", "black", fmt.Errorf("black not found in PATH")
		}
		out, err := runStdinFormatter(ctx, root, bin, []string{"-q", "-"}, src)
		return out, "black", err
	case "rustfmt":
		bin := resolveFormatterBinary(root, "rustfmt")
		if bin == "" {
			return "", "rustfmt", fmt.Errorf("rustfmt not found in PATH")
		}
		out, err := runStdinFormatter(ctx, root, bin, []string{"--emit", "stdout"}, src)
		return out, "rustfmt", err
	case "google-java-format":
		bin := resolveFormatterBinary(root, "google-java-format")
		if bin == "" {
			return "", "google-java-format", fmt.Errorf("google-java-format not found in PATH")
		}
		out, err := runStdinFormatter(ctx, root, bin, []string{"-"}, src)
		return out, "google-java-format", err
	default:
		parts := splitCommandLine(raw)
		if len(parts) == 0 {
			return src, "", ErrNoFormatter
		}
		bin := resolveFormatterBinary(root, parts[0])
		if bin == "" {
			return "", parts[0], fmt.Errorf("formatter %q not found in PATH", parts[0])
		}
		args := make([]string, 0, len(parts)-1)
		for _, a := range parts[1:] {
			a = strings.ReplaceAll(a, "{file}", absPath)
			a = strings.ReplaceAll(a, "$FILE", absPath)
			args = append(args, a)
		}
		out, err := runStdinFormatter(ctx, root, bin, args, src)
		return out, filepath.Base(parts[0]), err
	}
}

func splitCommandLine(cmd string) []string {
	var out []string
	var cur strings.Builder
	var quote rune
	for _, r := range cmd {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote = r
		case r == ' ' || r == '\t':
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// FormatWithExternalTool formats src using the best available external CLI
// formatter detected on PATH (or built-in go/format.Source fallback for Go).
// Returns (formattedSource, toolName, error). Returns ErrNoFormatter when no
// formatter is installed/supported for absPath.
func FormatWithExternalTool(ctx context.Context, root, absPath, src string) (string, string, error) {
	ext := strings.ToLower(filepath.Ext(absPath))

	if ext == ".go" {
		for _, cand := range []formatterCandidate{
			{name: "gofumpt"},
			{name: "goimports"},
			{name: "gofmt"},
		} {
			if bin := resolveFormatterBinary(root, cand.name); bin != "" {
				out, err := runStdinFormatter(ctx, root, bin, cand.args, src)
				if err != nil {
					return "", cand.name, err
				}
				return out, cand.name, nil
			}
		}
		// Built-in pure-Go gofmt fallback.
		b, err := goformat.Source([]byte(src))
		if err != nil {
			return "", "go/format", fmt.Errorf("go/format: %w", err)
		}
		return string(b), "go/format", nil
	}

	candidates := externalFormattersForExt(ext, absPath)
	if len(candidates) == 0 {
		return src, "", ErrNoFormatter
	}

	var lastErr error
	var lastTool string
	for _, cand := range candidates {
		bin := resolveFormatterBinary(root, cand.name)
		if bin == "" {
			continue
		}
		out, err := runStdinFormatter(ctx, root, bin, cand.args, src)
		if err == nil {
			return out, cand.name, nil
		}
		lastErr = err
		lastTool = cand.name
		if !cand.continueOnError {
			return "", cand.name, err
		}
	}
	if lastErr != nil {
		return "", lastTool, lastErr
	}
	return src, "", ErrNoFormatter
}

func externalFormattersForExt(ext, absPath string) []formatterCandidate {
	switch ext {
	case ".ts", ".mts", ".cts", ".tsx", ".js", ".mjs", ".cjs", ".jsx", ".json", ".jsonc", ".css":
		return []formatterCandidate{
			{name: "biome", args: []string{"format", "--stdin-file-path", absPath}, continueOnError: true},
			{name: "prettier", args: []string{"--stdin-filepath", absPath}},
		}
	case ".scss", ".less", ".html", ".htm", ".md", ".markdown":
		return []formatterCandidate{
			{name: "biome", args: []string{"format", "--stdin-file-path", absPath}, continueOnError: true},
			{name: "prettier", args: []string{"--stdin-filepath", absPath}},
		}
	case ".py", ".pyi":
		return []formatterCandidate{
			{name: "ruff", args: []string{"format", "--stdin-filename", absPath, "-"}},
			{name: "black", args: []string{"-q", "-"}},
		}
	case ".rs":
		return []formatterCandidate{
			{name: "rustfmt", args: []string{"--emit", "stdout"}},
		}
	case ".java":
		return []formatterCandidate{
			{name: "google-java-format", args: []string{"-"}},
		}
	default:
		return nil
	}
}

func resolveFormatterBinary(root, name string) string {
	// Check workspace-local node_modules/.bin first for JS/TS tools (biome, prettier).
	if root != "" && (name == "biome" || name == "prettier") {
		localBin := filepath.Join(root, "node_modules", ".bin", name)
		if runtime.GOOS == "windows" {
			if st, err := os.Stat(localBin + ".cmd"); err == nil && !st.IsDir() {
				return localBin + ".cmd"
			}
		}
		if st, err := os.Stat(localBin); err == nil && !st.IsDir() {
			return localBin
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	return lsp.ResolveBinary(name)
}

func runStdinFormatter(ctx context.Context, root, bin string, args []string, src string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultExternalFormatTimeout)
		defer cancel()
	}

	cmd := exec.CommandContext(ctx, bin, args...)
	if root != "" {
		cmd.Dir = root
	}
	cmd.Env = os.Environ()
	cmd.Stdin = strings.NewReader(src)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		errMsg := strings.TrimSpace(stderr.String())
		if errMsg != "" {
			return "", fmt.Errorf("%s failed: %s (%w)", filepath.Base(bin), errMsg, err)
		}
		return "", fmt.Errorf("%s failed: %w", filepath.Base(bin), err)
	}
	return stdout.String(), nil
}
