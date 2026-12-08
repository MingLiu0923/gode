package engine

import (
	"context"

	"gode/internal/dap"
	"gode/internal/git"
	"gode/internal/gotools"
)

// FileEntry represents a file inside the workspace.
type FileEntry struct {
	RelPath  string `json:"rel_path"`
	AbsPath  string `json:"abs_path"`
	Modified bool   `json:"modified,omitempty"`
	Errors   int    `json:"errors,omitempty"`
	Warnings int    `json:"warnings,omitempty"`
}

// DiagnosticInfo is a 1-based line/column diagnostic ready for UI or AI consumption.
type DiagnosticInfo struct {
	Path     string `json:"path"`
	RelPath  string `json:"rel_path"`
	Line     int    `json:"line"`     // 1-based
	Col      int    `json:"col"`      // 1-based
	EndLine  int    `json:"end_line"` // 1-based
	EndCol   int    `json:"end_col"`  // 1-based
	Severity string `json:"severity"` // error, warning, info, hint
	Source   string `json:"source,omitempty"`
	Message  string `json:"message"`
}

// LocationInfo is a 1-based source location returned by definition/references/implementations.
type LocationInfo struct {
	Path    string `json:"path"`
	RelPath string `json:"rel_path"`
	Line    int    `json:"line"` // 1-based
	Col     int    `json:"col"`  // 1-based
	Preview string `json:"preview,omitempty"`
}

// NavChoice is a candidate target for smart jump (implementation vs test/mock vs interface).
type NavChoice struct {
	Location LocationInfo `json:"location"`
	Kind     string       `json:"kind"` // "impl", "test", "interface", "def"
}

// SmartNavResult is returned by SmartDefinitionAtOffset.
type SmartNavResult struct {
	Symbol            string        `json:"symbol,omitempty"`
	Direct            *LocationInfo `json:"direct,omitempty"`
	Choices           []NavChoice   `json:"choices,omitempty"`
	ResolvedToImpl    bool          `json:"resolved_to_impl,omitempty"`
	IsSelfDeclaration bool          `json:"is_self_declaration,omitempty"`
}

// ImplChoicesResult is returned by ImplementationChoicesAtOffset, classifying
// returned LSP implementation targets into production impls, tests, or parent interfaces.
type ImplChoicesResult struct {
	Symbol        string      `json:"symbol,omitempty"`
	IsParentQuery bool        `json:"is_parent_query,omitempty"`
	Choices       []NavChoice `json:"choices,omitempty"`
}

// UsageItem represents a single reference/callsite returned by Find Usages.
type UsageItem struct {
	Location LocationInfo        `json:"location"`
	Kind     string              `json:"kind"` // "call", "test", "decl"
	Preview  []SearchPreviewLine `json:"preview,omitempty"`
}

// UsageResult summarizes all usages of a symbol for GoLand-style Find Usages.
type UsageResult struct {
	Symbol string      `json:"symbol"`
	Items  []UsageItem `json:"items"`
}

// SymbolInfo is a structured symbol in a document.
type SymbolInfo struct {
	Name     string       `json:"name"`
	Kind     string       `json:"kind"`
	Detail   string       `json:"detail,omitempty"`
	Line     int          `json:"line"`     // 1-based
	EndLine  int          `json:"end_line"` // 1-based
	Children []SymbolInfo `json:"children,omitempty"`
}

// HoverInfo holds hover documentation for a symbol.
type HoverInfo struct {
	Text string `json:"text"`
	Line int    `json:"line"`
	Col  int    `json:"col"`
}

// Breakpoint represents a shared breakpoint synchronized between GUI and AI/DAP.
type Breakpoint struct {
	Path      string `json:"path"`
	RelPath   string `json:"rel_path"`
	Line      int    `json:"line"` // 1-based
	Condition string `json:"condition,omitempty"`
	Source    string `json:"source"` // "user" or "ai"
}

// FileMeta summarizes size and content classification for a workspace file.
type FileMeta struct {
	SizeBytes  int64 `json:"size_bytes"`
	LargeFile  bool  `json:"large_file,omitempty"`
	BinaryFile bool  `json:"binary_file,omitempty"`
}

// ReadResult holds live buffer text (including unsaved GUI edits).
type ReadResult struct {
	Path       string `json:"path"`
	RelPath    string `json:"rel_path"`
	Content    string `json:"content"`
	LineCount  int    `json:"line_count"`
	Modified   bool   `json:"modified"`
	Version    uint64 `json:"version"`
	LargeFile  bool   `json:"large_file,omitempty"`
	BinaryFile bool   `json:"binary_file,omitempty"`
	SizeBytes  int64  `json:"size_bytes,omitempty"`
}

// EditRequest describes a live-buffer edit made by an AI agent or tool.
type EditRequest struct {
	Path     string `json:"path"`
	OldText  string `json:"old_text,omitempty"`  // If non-empty, replaces first match of OldText with NewText
	NewText  string `json:"new_text"`            // Replacement text (or full content if OldText is empty and ReplaceAll is true)
	FullFile bool   `json:"full_file,omitempty"` // If true, replaces entire buffer with NewText
	Save     bool   `json:"save,omitempty"`      // If true, writes buffer to disk immediately
}

// EditResult summarizes the result of applying an edit.
type EditResult struct {
	Path      string `json:"path"`
	RelPath   string `json:"rel_path"`
	Modified  bool   `json:"modified"`
	Saved     bool   `json:"saved"`
	Version   uint64 `json:"version"`
	Formatter string `json:"formatter,omitempty"`
}

// EvalResult holds the result of evaluating a Go expression in a paused debug frame.
type EvalResult struct {
	Expression string `json:"expression"`
	Result     string `json:"result"`
	Type       string `json:"type,omitempty"`
}

// ActiveContext describes what the developer is currently looking at in the IDE.
type ActiveContext struct {
	RootDir     string          `json:"root_dir"`
	Roots       []WorkspaceRoot `json:"roots,omitempty"`
	MultiRoot   bool            `json:"multi_root,omitempty"`
	ActiveFile  string          `json:"active_file,omitempty"`
	CursorLine  int             `json:"cursor_line,omitempty"` // 1-based
	CursorCol   int             `json:"cursor_col,omitempty"`  // 1-based
	OpenFiles   []string        `json:"open_files"`
	LSPStatus   string          `json:"lsp_status"`
	Breakpoints []Breakpoint    `json:"breakpoints"`
	Mode        string          `json:"mode"` // "gui" or "headless"
}

// GoCheckResult captures output of `go build` or `go vet`.
type GoCheckResult struct {
	Root       string `json:"root,omitempty"`
	Kind       string `json:"kind"`
	Package    string `json:"package"`
	OK         bool   `json:"ok"`
	Output     string `json:"output,omitempty"`
	DurationMs int64  `json:"duration_ms"`
}

// GitRootStatus pairs one attached workspace root with its Git repository status.
type GitRootStatus struct {
	Name    string             `json:"name"`
	Dir     string             `json:"dir"`
	Primary bool               `json:"primary,omitempty"`
	Status  git.StatusSnapshot `json:"status"`
}

// Service is the unified IDE backend contract implemented by both the local
// Engine and the IPC client proxy (so MCP works identically in headless or
// GUI-attached mode).
type Service interface {
	ListWorkspaceRoots(ctx context.Context) ([]WorkspaceRoot, error)
	ListFiles(ctx context.Context, pattern string) ([]FileEntry, error)
	ActiveContext(ctx context.Context) (*ActiveContext, error)
	OpenFile(ctx context.Context, path string, line, col int) (*ReadResult, error)
	ReadFile(ctx context.Context, path string, startLine, endLine int) (*ReadResult, error)
	EditFile(ctx context.Context, req EditRequest) (*EditResult, error)
	SaveFile(ctx context.Context, path string) error
	CreateWorkspaceFile(ctx context.Context, relPath, content string) (string, error)
	RenameWorkspacePath(ctx context.Context, oldRel, newRel string) (string, error)
	DeleteWorkspacePath(ctx context.Context, relPath string) error

	Diagnostics(ctx context.Context, path string) ([]DiagnosticInfo, error)
	Hover(ctx context.Context, path string, line, col int) (*HoverInfo, error)
	Definition(ctx context.Context, path string, line, col int) ([]LocationInfo, error)
	TypeDefinition(ctx context.Context, path string, line, col int) ([]LocationInfo, error)
	References(ctx context.Context, path string, line, col int, includeDecl bool) ([]LocationInfo, error)
	Implementations(ctx context.Context, path string, line, col int) ([]LocationInfo, error)
	DocumentSymbols(ctx context.Context, path string) ([]SymbolInfo, error)
	WorkspaceSymbols(ctx context.Context, query string) ([]SymbolEntry, error)
	FormatFile(ctx context.Context, path string) (*EditResult, error)
	RenameSymbol(ctx context.Context, path string, line, col int, newName string) ([]string, error)
	CodeActions(ctx context.Context, path string, line, col, endLine, endCol int) ([]CodeActionInfo, error)

	ToggleBreakpoint(ctx context.Context, path string, line int, condition, source string) (added bool, err error)
	ListBreakpoints(ctx context.Context) ([]Breakpoint, error)

	DebugLaunch(ctx context.Context, cfg dap.LaunchConfig) (*dap.Snapshot, error)
	DebugState(ctx context.Context) (*dap.Snapshot, error)
	DebugControl(ctx context.Context, action string) (*dap.Snapshot, error)
	DebugEval(ctx context.Context, expr string, frameID int) (*EvalResult, error)
	DebugSelectFrame(ctx context.Context, frameID int) (*dap.Snapshot, error)

	RunTests(ctx context.Context, req gotools.TestRequest) (*gotools.TestReport, error)
	RunProfile(ctx context.Context, req gotools.ProfileRequest) (*gotools.ProfileReport, error)
	RunGoCheck(ctx context.Context, kind, pkg, root string) (*GoCheckResult, error)

	WorkspaceSearch(ctx context.Context, req SearchRequest) ([]SearchMatch, error)
	GitStatus(ctx context.Context, root string) (*git.StatusSnapshot, error)
	GitStatusAll(ctx context.Context) ([]GitRootStatus, error)
	GitDiff(ctx context.Context, relPath string, staged bool, root string) (*git.FileDiffResult, error)
	GitLog(ctx context.Context, limit int, query, root string) ([]git.Commit, error)
	GitBlame(ctx context.Context, relPath, root string) ([]git.BlameLine, error)
	GitStage(ctx context.Context, paths []string, root string) error
	GitCommit(ctx context.Context, message, root string) error
	RequestMCPPermission(ctx context.Context, tool, risk, argsJSON string) error
	RecordMCPCall(ctx context.Context, rec MCPCallRecord) error
}

// CodeActionApplier is an optional extension interface implemented by Service
// backends that can apply LSP CodeActions directly (including server commands).
type CodeActionApplier interface {
	ApplyCodeAction(ctx context.Context, action CodeActionInfo) ([]string, error)
}
