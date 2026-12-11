package ai

import (
	"context"

	"gode/internal/dap"
	"gode/internal/engine"
	"gode/internal/git"
)

// Read operations must cease with the run even if a client still holds the
// service. The child context also cancels in-flight language-server requests.
func scheduleRead[T any](s *scheduledToolService, ctx context.Context, read func(context.Context) (T, error)) (T, error) {
	var zero T
	if err := s.life.Err(); err != nil {
		return zero, err
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	ctx, cancel := context.WithCancel(ctx)
	unwatch := context.AfterFunc(s.life, cancel)
	defer func() { unwatch(); cancel() }()
	result, err := read(ctx)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return zero, ctxErr
	}
	if err := s.life.Err(); err != nil {
		return zero, err
	}
	return result, err
}

func (s *scheduledToolService) ListWorkspaceRoots(ctx context.Context) ([]engine.WorkspaceRoot, error) {
	return scheduleRead(s, ctx, s.Engine.ListWorkspaceRoots)
}

func (s *scheduledToolService) ListFiles(ctx context.Context, pattern string) ([]engine.FileEntry, error) {
	return scheduleRead(s, ctx, func(ctx context.Context) ([]engine.FileEntry, error) { return s.Engine.ListFiles(ctx, pattern) })
}

func (s *scheduledToolService) ActiveContext(ctx context.Context) (*engine.ActiveContext, error) {
	return scheduleRead(s, ctx, s.Engine.ActiveContext)
}

func (s *scheduledToolService) OpenFile(ctx context.Context, path string, line, col int) (*engine.ReadResult, error) {
	if !s.isolated {
		// Opening a file for a background task must not navigate the foreground editor.
		return s.ReadFile(ctx, path, 0, 0)
	}
	return scheduleRead(s, ctx, func(ctx context.Context) (*engine.ReadResult, error) { return s.Engine.OpenFile(ctx, path, line, col) })
}

func (s *scheduledToolService) ReadFile(ctx context.Context, path string, startLine, endLine int) (*engine.ReadResult, error) {
	return scheduleRead(s, ctx, func(ctx context.Context) (*engine.ReadResult, error) {
		return s.Engine.ReadFile(ctx, path, startLine, endLine)
	})
}

func (s *scheduledToolService) Diagnostics(ctx context.Context, path string) ([]engine.DiagnosticInfo, error) {
	return scheduleRead(s, ctx, func(ctx context.Context) ([]engine.DiagnosticInfo, error) { return s.Engine.Diagnostics(ctx, path) })
}

func (s *scheduledToolService) Hover(ctx context.Context, path string, line, col int) (*engine.HoverInfo, error) {
	return scheduleRead(s, ctx, func(ctx context.Context) (*engine.HoverInfo, error) { return s.Engine.Hover(ctx, path, line, col) })
}

func (s *scheduledToolService) Definition(ctx context.Context, path string, line, col int) ([]engine.LocationInfo, error) {
	return scheduleRead(s, ctx, func(ctx context.Context) ([]engine.LocationInfo, error) {
		return s.Engine.Definition(ctx, path, line, col)
	})
}

func (s *scheduledToolService) TypeDefinition(ctx context.Context, path string, line, col int) ([]engine.LocationInfo, error) {
	return scheduleRead(s, ctx, func(ctx context.Context) ([]engine.LocationInfo, error) {
		return s.Engine.TypeDefinition(ctx, path, line, col)
	})
}

func (s *scheduledToolService) References(ctx context.Context, path string, line, col int, includeDecl bool) ([]engine.LocationInfo, error) {
	return scheduleRead(s, ctx, func(ctx context.Context) ([]engine.LocationInfo, error) {
		return s.Engine.References(ctx, path, line, col, includeDecl)
	})
}

func (s *scheduledToolService) Implementations(ctx context.Context, path string, line, col int) ([]engine.LocationInfo, error) {
	return scheduleRead(s, ctx, func(ctx context.Context) ([]engine.LocationInfo, error) {
		return s.Engine.Implementations(ctx, path, line, col)
	})
}

func (s *scheduledToolService) DocumentSymbols(ctx context.Context, path string) ([]engine.SymbolInfo, error) {
	return scheduleRead(s, ctx, func(ctx context.Context) ([]engine.SymbolInfo, error) { return s.Engine.DocumentSymbols(ctx, path) })
}

func (s *scheduledToolService) WorkspaceSymbols(ctx context.Context, query string) ([]engine.SymbolEntry, error) {
	return scheduleRead(s, ctx, func(ctx context.Context) ([]engine.SymbolEntry, error) { return s.Engine.WorkspaceSymbols(ctx, query) })
}

func (s *scheduledToolService) CodeActions(ctx context.Context, path string, line, col, endLine, endCol int) ([]engine.CodeActionInfo, error) {
	return scheduleRead(s, ctx, func(ctx context.Context) ([]engine.CodeActionInfo, error) {
		return s.Engine.CodeActions(ctx, path, line, col, endLine, endCol)
	})
}

func (s *scheduledToolService) ListBreakpoints(ctx context.Context) ([]engine.Breakpoint, error) {
	return scheduleRead(s, ctx, s.Engine.ListBreakpoints)
}

func (s *scheduledToolService) DebugState(ctx context.Context) (*dap.Snapshot, error) {
	return scheduleRead(s, ctx, s.Engine.DebugState)
}

func (s *scheduledToolService) WorkspaceSearch(ctx context.Context, req engine.SearchRequest) ([]engine.SearchMatch, error) {
	return scheduleRead(s, ctx, func(ctx context.Context) ([]engine.SearchMatch, error) { return s.Engine.WorkspaceSearch(ctx, req) })
}

func (s *scheduledToolService) GitStatus(ctx context.Context, root string) (*git.StatusSnapshot, error) {
	return scheduleRead(s, ctx, func(ctx context.Context) (*git.StatusSnapshot, error) { return s.Engine.GitStatus(ctx, root) })
}

func (s *scheduledToolService) GitStatusAll(ctx context.Context) ([]engine.GitRootStatus, error) {
	return scheduleRead(s, ctx, s.Engine.GitStatusAll)
}

func (s *scheduledToolService) GitDiff(ctx context.Context, relPath string, staged bool, root string) (*git.FileDiffResult, error) {
	return scheduleRead(s, ctx, func(ctx context.Context) (*git.FileDiffResult, error) {
		return s.Engine.GitDiff(ctx, relPath, staged, root)
	})
}

func (s *scheduledToolService) GitLog(ctx context.Context, limit int, query, root string) ([]git.Commit, error) {
	return scheduleRead(s, ctx, func(ctx context.Context) ([]git.Commit, error) { return s.Engine.GitLog(ctx, limit, query, root) })
}

func (s *scheduledToolService) GitBlame(ctx context.Context, relPath, root string) ([]git.BlameLine, error) {
	return scheduleRead(s, ctx, func(ctx context.Context) ([]git.BlameLine, error) { return s.Engine.GitBlame(ctx, relPath, root) })
}
