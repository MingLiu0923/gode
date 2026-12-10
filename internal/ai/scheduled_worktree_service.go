package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gode/internal/dap"
	"gode/internal/engine"
	"gode/internal/gotools"
)

// The isolated IDE engine has no window. Route approvals to its originating
// conversation and persist authorized edits so other worktree tools see them.
type worktreeService struct {
	*engine.Engine
	host    *engine.Engine
	broker  *ApprovalBroker
	req     TurnRequest
	prompts chan struct{}
	life    context.Context
	stop    context.CancelFunc
}

func newWorktreeService(eng *engine.Engine, broker *ApprovalBroker, req TurnRequest, host *engine.Engine) *worktreeService {
	life, stop := context.WithCancel(context.Background())
	return &worktreeService{Engine: eng, host: host, broker: broker, req: req, prompts: make(chan struct{}, 1), life: life, stop: stop}
}

var _ engine.Service = (*worktreeService)(nil)
var _ engine.CodeActionApplier = (*worktreeService)(nil)

// MCP permission preflight and execution are separate IPC requests. Enforce the
// interactive decision at the actual operation so direct calls receive it too.
func (s *worktreeService) RequestMCPPermission(ctx context.Context, tool, risk, argsJSON string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.life.Err(); err != nil {
		return err
	}
	if risk != "" && (s.req.Mode == ModePlan || s.req.Mode == ModeAsk || s.req.Approval == ApprovalReadOnly) {
		return fmt.Errorf("scheduled worktree is read-only, denied %s", tool)
	}
	return nil
}

func (s *worktreeService) authorize(ctx context.Context, name string, args any) error {
	if err := s.RequestMCPPermission(ctx, name, "write", ""); err != nil {
		return err
	}
	// A review-mode edit here writes to disk immediately. It therefore needs
	// approval even for operations normally left in the GUI's edit buffer.
	hostAuto := s.host != nil && (strings.EqualFold(s.host.MCPMode(), "Auto") || s.host.MCPSessionAllowed())
	if hostAuto && (s.req.Approval == ApprovalAuto || s.req.Approval == ApprovalBypass) {
		return nil
	}
	if s.broker == nil || s.req.SessionID == "" {
		return fmt.Errorf("no approval session available for worktree tool %s", name)
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return err
	}
	meta := ClassifyTool(name, string(raw))
	// HTTP clients can outlive the scheduled conversation. Releasing the
	// checkout must also cancel requests waiting for their approval card.
	ctx, cancel := context.WithCancel(ctx)
	unwatch := context.AfterFunc(s.life, cancel)
	defer func() { unwatch(); cancel() }()
	select {
	case s.prompts <- struct{}{}:
		defer func() { <-s.prompts }()
	case <-ctx.Done():
		return ctx.Err()
	}
	err = s.broker.Request(ctx, PendingApproval{
		SessionID: s.req.SessionID, ToolName: name, Category: meta.Category, Verb: meta.Verb, Target: meta.Target,
		Reason: fmt.Sprintf("在独立工作树 %s 中执行", s.RootDir()), InputJSON: string(raw), Preview: formatApprovalPreview(meta, string(raw)),
	})
	if err != nil {
		return err
	}
	return s.life.Err()
}

func (s *worktreeService) EditFile(ctx context.Context, req engine.EditRequest) (*engine.EditResult, error) {
	req.Save = true
	if err := s.authorize(ctx, "editor_edit", req); err != nil {
		return nil, err
	}
	if err := s.CheckWorkspaceFileWrite(req.Path); err != nil {
		return nil, err
	}
	return s.Engine.EditFile(ctx, req)
}

func (s *worktreeService) SaveFile(ctx context.Context, path string) error {
	if err := s.authorize(ctx, "editor_save", map[string]string{"path": path}); err != nil {
		return err
	}
	if err := s.CheckWorkspaceFileWrite(path); err != nil {
		return err
	}
	return s.Engine.SaveFile(ctx, path)
}

func (s *worktreeService) FormatFile(ctx context.Context, path string) (*engine.EditResult, error) {
	if err := s.authorize(ctx, "lsp_format", map[string]string{"path": path}); err != nil {
		return nil, err
	}
	if err := s.CheckWorkspaceFileWrite(path); err != nil {
		return nil, err
	}
	result, err := s.Engine.FormatFile(ctx, path)
	if err != nil || !result.Modified {
		return result, err
	}
	if err := s.Engine.SaveFile(ctx, path); err != nil {
		return result, err
	}
	result.Modified, result.Saved = false, true
	return result, nil
}

// LSP commands may send workspace/applyEdit callbacks in addition to inline
// WorkspaceEdits, so include every still-dirty open document in the flush.
func (s *worktreeService) saveRefactor(ctx context.Context, files []string, editErr error) ([]string, error) {
	state, err := s.Engine.ActiveContext(ctx)
	if err != nil {
		return files, errors.Join(editErr, err)
	}
	for _, path := range state.OpenFiles {
		doc, err := s.Engine.GetOrOpenDocument(path)
		if err == nil && doc.Buffer.Modified() {
			if err = s.CheckWorkspaceFileWrite(path); err == nil {
				err = s.Engine.SaveFile(ctx, path)
			}
		}
		editErr = errors.Join(editErr, err)
	}
	return files, editErr
}

func (s *worktreeService) RenameSymbol(ctx context.Context, path string, line, col int, newName string) ([]string, error) {
	if err := s.authorize(ctx, "lsp_rename", map[string]any{"path": path, "line": line, "col": col, "new_name": newName}); err != nil {
		return nil, err
	}
	if err := s.CheckWorkspaceFileWrite(path); err != nil {
		return nil, err
	}
	files, err := s.Engine.RenameSymbol(ctx, path, line, col, newName)
	return s.saveRefactor(ctx, files, err)
}

func (s *worktreeService) ApplyCodeAction(ctx context.Context, action engine.CodeActionInfo) ([]string, error) {
	if err := s.authorize(ctx, "lsp_apply_code_action", action); err != nil {
		return nil, err
	}
	files, err := s.Engine.ApplyCodeAction(ctx, action)
	return s.saveRefactor(ctx, files, err)
}

func (s *worktreeService) CreateWorkspaceFile(ctx context.Context, path, content string) (string, error) {
	if err := s.authorize(ctx, "workspace_create_file", map[string]string{"path": path, "content": content}); err != nil {
		return "", err
	}
	return s.Engine.CreateWorkspaceFile(ctx, path, content)
}

func (s *worktreeService) RenameWorkspacePath(ctx context.Context, oldPath, newPath string) (string, error) {
	if err := s.authorize(ctx, "workspace_rename_path", map[string]string{"old_path": oldPath, "new_path": newPath}); err != nil {
		return "", err
	}
	return s.Engine.RenameWorkspacePath(ctx, oldPath, newPath)
}

func (s *worktreeService) DeleteWorkspacePath(ctx context.Context, path string) error {
	if err := s.authorize(ctx, "workspace_delete_path", map[string]string{"path": path}); err != nil {
		return err
	}
	return s.Engine.DeleteWorkspacePath(ctx, path)
}

func (s *worktreeService) ToggleBreakpoint(ctx context.Context, path string, line int, condition, source string) (bool, error) {
	if err := s.authorize(ctx, "debug_toggle_breakpoint", map[string]any{"path": path, "line": line, "condition": condition}); err != nil {
		return false, err
	}
	return s.Engine.ToggleBreakpoint(ctx, path, line, condition, source)
}

func (s *worktreeService) DebugLaunch(ctx context.Context, cfg dap.LaunchConfig) (*dap.Snapshot, error) {
	if err := s.authorize(ctx, "debug_launch", cfg); err != nil {
		return nil, err
	}
	return s.Engine.DebugLaunch(ctx, cfg)
}

func (s *worktreeService) DebugControl(ctx context.Context, action string) (*dap.Snapshot, error) {
	if err := s.authorize(ctx, "debug_control", map[string]string{"action": action}); err != nil {
		return nil, err
	}
	return s.Engine.DebugControl(ctx, action)
}

func (s *worktreeService) DebugEval(ctx context.Context, expr string, frameID int) (*engine.EvalResult, error) {
	if err := s.authorize(ctx, "debug_eval", map[string]any{"expression": expr, "frame_id": frameID}); err != nil {
		return nil, err
	}
	return s.Engine.DebugEval(ctx, expr, frameID)
}

func (s *worktreeService) RunTests(ctx context.Context, req gotools.TestRequest) (*gotools.TestReport, error) {
	if err := s.authorize(ctx, "go_test_run", req); err != nil {
		return nil, err
	}
	return s.Engine.RunTests(ctx, req)
}

func (s *worktreeService) RunProfile(ctx context.Context, req gotools.ProfileRequest) (*gotools.ProfileReport, error) {
	if err := s.authorize(ctx, "go_profile", req); err != nil {
		return nil, err
	}
	return s.Engine.RunProfile(ctx, req)
}

func (s *worktreeService) RunGoCheck(ctx context.Context, kind, pkg, root string) (*engine.GoCheckResult, error) {
	if err := s.authorize(ctx, "go_"+kind, map[string]string{"package": pkg, "root": root}); err != nil {
		return nil, err
	}
	return s.Engine.RunGoCheck(ctx, kind, pkg, root)
}

func (s *worktreeService) GitStage(ctx context.Context, paths []string, root string) error {
	if err := s.authorize(ctx, "git_stage", map[string]any{"paths": paths, "root": root}); err != nil {
		return err
	}
	return s.Engine.GitStage(ctx, paths, root)
}

func (s *worktreeService) GitCommit(ctx context.Context, msg, root string) error {
	if err := s.authorize(ctx, "git_commit", map[string]string{"message": msg, "root": root}); err != nil {
		return err
	}
	return s.Engine.GitCommit(ctx, msg, root)
}
