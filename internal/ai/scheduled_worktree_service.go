package ai

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"

	"gode/internal/dap"
	"gode/internal/engine"
	"gode/internal/git"
	"gode/internal/gotools"
	"gode/internal/lsp"
)

// Both scheduled services authorize actual operations against the task session.
// Only an isolated checkout persists edits that would normally stay in the UI.
type scheduledToolService struct {
	*engine.Engine
	host       *engine.Engine
	broker     *ApprovalBroker
	req        TurnRequest
	prompts    chan struct{}
	life       context.Context
	stop       context.CancelFunc
	isolated   bool
	checkpoint atomic.Pointer[string] // bound once, after the scheduler has claimed the turn
}

func (s *scheduledToolService) editContext(ctx context.Context) context.Context {
	if id := s.checkpoint.Load(); id != nil {
		return engine.WithCheckpointTurn(ctx, *id)
	}
	return engine.WithCheckpointTurn(ctx, "")
}

func newWorktreeService(eng *engine.Engine, broker *ApprovalBroker, req TurnRequest, host *engine.Engine) *scheduledToolService {
	life, stop := context.WithCancel(context.Background())
	return &scheduledToolService{Engine: eng, host: host, broker: broker, req: req, prompts: make(chan struct{}, 1), life: life, stop: stop, isolated: true}
}

func newWorkspaceTaskService(host *engine.Engine, broker *ApprovalBroker, req TurnRequest) *scheduledToolService {
	s := newWorktreeService(host, broker, req, host)
	s.isolated = false
	return s
}

var _ engine.Service = (*scheduledToolService)(nil)
var _ engine.CodeActionApplier = (*scheduledToolService)(nil)

// Both native MCP clients and direct model tools belong to the run that owns this service.
func (s *scheduledToolService) RecordMCPCall(ctx context.Context, rec engine.MCPCallRecord) error {
	if err := s.life.Err(); err != nil {
		return err
	}
	rec.Source = "builtin-scheduled"
	return s.Engine.RecordMCPCall(ctx, rec)
}

// MCP permission preflight and execution are separate IPC requests. Enforce the
// interactive decision at the actual operation so direct calls receive it too.
func (s *scheduledToolService) RequestMCPPermission(ctx context.Context, tool, risk, argsJSON string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.life.Err(); err != nil {
		return err
	}
	if risk != "" && (s.req.schedulePermission == ScheduleReadOnly || s.req.Mode == ModePlan || s.req.Mode == ModeAsk || s.req.Approval == ApprovalReadOnly) {
		return scheduleErrorf("scheduled task is read-only, denied %s", "定时任务使用只读权限，已拒绝 %s", tool)
	}
	if risk == "pr_review" {
		if s.host != nil {
			return s.host.RequestMCPPermission(ctx, tool, risk, argsJSON)
		}
		return scheduleErrorf("PR action %s requires interactive confirmation", "PR 操作 %s 必须由人工交互确认", tool)
	}
	return nil
}

func (s *scheduledToolService) authorize(ctx context.Context, name string, args any, paths ...string) error {
	if err := s.RequestMCPPermission(ctx, name, "write", ""); err != nil {
		return err
	}
	permission := (ScheduledTask{Permission: s.req.schedulePermission, Mode: s.req.Mode, Approval: s.req.Approval}).EffectivePermission()
	if permission != ScheduleRequireApproval && permission != ScheduleAutomatic {
		return scheduleErrorf("scheduled task permission %q does not permit %s", "定时任务权限 %q 不允许执行 %s", permission, name)
	}
	inScope := s.targetsInScope(paths)
	hostAuto := s.host != nil && (strings.EqualFold(s.host.MCPMode(), "Auto") || s.host.MCPSessionAllowed())
	if hostAuto && inScope && permission == ScheduleAutomatic {
		return nil
	}
	if s.broker == nil || s.req.SessionID == "" {
		return scheduleErrorf("no approval session available for scheduled tool %s", "没有可以审批定时任务工具 %s 的对话", name)
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return err
	}
	meta := ClassifyTool(name, string(raw))
	reason := fmt.Sprintf("定时任务正在 %s 中执行", s.RootDir())
	reasonEN := fmt.Sprintf("This task is running in %s.", s.RootDir())
	if !inScope {
		reason = "目标超出或无法确定在任务工作区内，需要确认"
		reasonEN = "Approval is required because the target could not be verified within the task workspace."
		if s.req.ScopeRoot != "" {
			reason = fmt.Sprintf("目标超出或无法确定在任务目录 %s 内，需要确认", s.req.ScopeRoot)
			reasonEN = fmt.Sprintf("Approval is required because the target could not be verified within %s.", s.req.ScopeRoot)
		}
		// An in-scope session grant must never silently authorize a different
		// root. Keep grants for such requests bound to the operation and target.
		meta.Category += ":scope:" + name + ":" + strings.Join(paths, "\n")
		if slices.Contains(paths, "") {
			meta.Category += fmt.Sprintf(":%x", sha256.Sum256(raw))
		}
	}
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
		Reason: reason, ReasonEN: reasonEN, InputJSON: string(raw), Preview: formatApprovalPreview(meta, string(raw)),
	})
	if err != nil {
		return err
	}
	return s.life.Err()
}

// Check both the virtual path's owning root and its physical target. For
// newly created files CanonicalPath resolves the nearest existing parent.
func (s *scheduledToolService) targetsInScope(paths []string) bool {
	if len(paths) == 0 {
		return s.req.ScopeRoot == ""
	}
	for _, path := range paths {
		abs, _, err := s.ResolvePath(path)
		if err != nil {
			return false
		}
		owner, _, ok := s.RootForAbsPath(abs)
		if !ok || (s.req.ScopeRoot != "" && owner.Name != s.req.ScopeRoot) {
			return false
		}
		if len(s.req.WorkspaceRoots) != 0 && !slices.ContainsFunc(s.req.WorkspaceRoots, func(root engine.WorkspaceRoot) bool {
			return root.Name == owner.Name && root.Dir == owner.Dir
		}) {
			return false // roots attached after this turn started need approval
		}
		rel, err := filepath.Rel(git.CanonicalPath(owner.Dir), git.CanonicalPath(abs))
		if err != nil || !filepath.IsLocal(rel) {
			return false
		}
	}
	return true
}

func (s *scheduledToolService) packageTarget(root, pkg string) string {
	target, local, err := s.ResolveRootAndPackage(root, pkg)
	if err != nil {
		return ""
	}
	if filepath.IsAbs(local) {
		return local
	}
	if local == "" || local == "." || strings.HasPrefix(local, "./") || strings.HasPrefix(local, "../") {
		return filepath.Join(target.Dir, filepath.FromSlash(local))
	}
	return "" // a Go import path can refer to a package outside this workspace
}

func (s *scheduledToolService) EditFile(ctx context.Context, req engine.EditRequest) (*engine.EditResult, error) {
	if s.isolated {
		req.Save = true
	}
	if err := s.authorize(ctx, "editor_edit", req, req.Path); err != nil {
		return nil, err
	}
	if err := s.CheckWorkspaceFileWrite(req.Path); err != nil {
		return nil, err
	}
	return s.Engine.EditFile(s.editContext(ctx), req)
}

func (s *scheduledToolService) SaveFile(ctx context.Context, path string) error {
	if err := s.authorize(ctx, "editor_save", map[string]string{"path": path}, path); err != nil {
		return err
	}
	if err := s.CheckWorkspaceFileWrite(path); err != nil {
		return err
	}
	return s.Engine.SaveFile(s.editContext(ctx), path)
}

func (s *scheduledToolService) FormatFile(ctx context.Context, path string) (*engine.EditResult, error) {
	if err := s.authorize(ctx, "lsp_format", map[string]string{"path": path}, path); err != nil {
		return nil, err
	}
	if err := s.CheckWorkspaceFileWrite(path); err != nil {
		return nil, err
	}
	result, err := s.Engine.FormatFile(s.editContext(ctx), path)
	if err != nil || !s.isolated || !result.Modified {
		return result, err
	}
	if err := s.Engine.SaveFile(s.editContext(ctx), path); err != nil {
		return result, err
	}
	result.Modified, result.Saved = false, true
	return result, nil
}

// LSP commands may send workspace/applyEdit callbacks in addition to inline
// WorkspaceEdits, so include every still-dirty open document in the flush.
func (s *scheduledToolService) saveRefactor(ctx context.Context, files []string, editErr error) ([]string, error) {
	if !s.isolated {
		return files, editErr
	}
	state, err := s.Engine.ActiveContext(ctx)
	if err != nil {
		return files, errors.Join(editErr, err)
	}
	for _, path := range state.OpenFiles {
		doc, err := s.Engine.GetOrOpenDocument(path)
		if err == nil && doc.Buffer.Modified() {
			if err = s.CheckWorkspaceFileWrite(path); err == nil {
				err = s.Engine.SaveFile(s.editContext(ctx), path)
			}
		}
		editErr = errors.Join(editErr, err)
	}
	return files, editErr
}

func (s *scheduledToolService) RenameSymbol(ctx context.Context, path string, line, col int, newName string) ([]string, error) {
	paths := []string{path}
	if s.req.ScopeRoot != "" && len(s.WorkspaceRoots()) > 1 {
		paths = append(paths, "") // the language server discovers cross-file edits after the request
	}
	if err := s.authorize(ctx, "lsp_rename", map[string]any{"path": path, "line": line, "col": col, "new_name": newName}, paths...); err != nil {
		return nil, err
	}
	if err := s.CheckWorkspaceFileWrite(path); err != nil {
		return nil, err
	}
	files, err := s.Engine.RenameSymbol(s.editContext(ctx), path, line, col, newName)
	return s.saveRefactor(ctx, files, err)
}

func (s *scheduledToolService) ApplyCodeAction(ctx context.Context, action engine.CodeActionInfo) ([]string, error) {
	var paths []string
	if action.Edit != nil {
		for uri := range action.Edit.FileEdits() {
			paths = append(paths, lsp.URIToPath(uri))
		}
	}
	slices.Sort(paths)
	if action.Command != nil || len(paths) == 0 {
		paths = append(paths, "")
	}
	if err := s.authorize(ctx, "lsp_apply_code_action", action, paths...); err != nil {
		return nil, err
	}
	files, err := s.Engine.ApplyCodeAction(s.editContext(ctx), action)
	return s.saveRefactor(ctx, files, err)
}

func (s *scheduledToolService) CreateWorkspaceFile(ctx context.Context, path, content string) (string, error) {
	if err := s.authorize(ctx, "workspace_create_file", map[string]string{"path": path, "content": content}, path); err != nil {
		return "", err
	}
	return s.Engine.CreateWorkspaceFile(s.editContext(ctx), path, content)
}

func (s *scheduledToolService) RenameWorkspacePath(ctx context.Context, oldPath, newPath string) (string, error) {
	if err := s.authorize(ctx, "workspace_rename_path", map[string]string{"old_path": oldPath, "new_path": newPath}, oldPath, newPath); err != nil {
		return "", err
	}
	return s.Engine.RenameWorkspacePath(s.editContext(ctx), oldPath, newPath)
}

func (s *scheduledToolService) DeleteWorkspacePath(ctx context.Context, path string) error {
	if err := s.authorize(ctx, "workspace_delete_path", map[string]string{"path": path}, path); err != nil {
		return err
	}
	return s.Engine.DeleteWorkspacePath(s.editContext(ctx), path)
}

func (s *scheduledToolService) ToggleBreakpoint(ctx context.Context, path string, line int, condition, source string) (bool, error) {
	if err := s.authorize(ctx, "debug_toggle_breakpoint", map[string]any{"path": path, "line": line, "condition": condition}, path); err != nil {
		return false, err
	}
	return s.Engine.ToggleBreakpoint(ctx, path, line, condition, source)
}

func (s *scheduledToolService) DebugLaunch(ctx context.Context, cfg dap.LaunchConfig) (*dap.Snapshot, error) {
	paths := []string{s.packageTarget(cfg.WorkDir, cfg.Program)}
	if cfg.WorkDir != "" {
		wd := cfg.WorkDir
		if root, err := s.ResolveWorkspaceRoot(wd); err == nil && strings.EqualFold(root.Name, wd) {
			wd = root.Dir
		}
		paths = append(paths, wd)
	}
	if cfg.Mode == "attach" || cfg.ProcessID > 0 {
		paths = append(paths, "")
	}
	if err := s.authorize(ctx, "debug_launch", cfg, paths...); err != nil {
		return nil, err
	}
	return s.Engine.DebugLaunch(ctx, cfg)
}

func (s *scheduledToolService) DebugControl(ctx context.Context, action string) (*dap.Snapshot, error) {
	if err := s.authorize(ctx, "debug_control", map[string]string{"action": action}); err != nil {
		return nil, err
	}
	return s.Engine.DebugControl(ctx, action)
}

func (s *scheduledToolService) DebugEval(ctx context.Context, expr string, frameID int) (*engine.EvalResult, error) {
	if err := s.authorize(ctx, "debug_eval", map[string]any{"expression": expr, "frame_id": frameID}); err != nil {
		return nil, err
	}
	return s.Engine.DebugEval(ctx, expr, frameID)
}

func (s *scheduledToolService) DebugSelectFrame(ctx context.Context, frameID int) (*dap.Snapshot, error) {
	if s.req.schedulePermission != "" {
		if err := s.authorize(ctx, "debug_select_frame", map[string]int{"frame_id": frameID}); err != nil {
			return nil, err
		}
	}
	return s.Engine.DebugSelectFrame(ctx, frameID)
}

func (s *scheduledToolService) RunTests(ctx context.Context, req gotools.TestRequest) (*gotools.TestReport, error) {
	if err := s.authorize(ctx, "go_test_run", req, s.packageTarget(req.Root, req.Package)); err != nil {
		return nil, err
	}
	return s.Engine.RunTests(ctx, req)
}

func (s *scheduledToolService) RunProfile(ctx context.Context, req gotools.ProfileRequest) (*gotools.ProfileReport, error) {
	path := s.packageTarget(req.Root, req.Package)
	if req.URL != "" {
		path = ""
	}
	if err := s.authorize(ctx, "go_profile", req, path); err != nil {
		return nil, err
	}
	return s.Engine.RunProfile(ctx, req)
}

func (s *scheduledToolService) RunGoCheck(ctx context.Context, kind, pkg, root string) (*engine.GoCheckResult, error) {
	if err := s.authorize(ctx, "go_"+kind, map[string]string{"package": pkg, "root": root}, s.packageTarget(root, pkg)); err != nil {
		return nil, err
	}
	return s.Engine.RunGoCheck(ctx, kind, pkg, root)
}

func (s *scheduledToolService) GitStage(ctx context.Context, paths []string, root string) error {
	if err := s.RequestMCPPermission(ctx, "git_stage", "write", ""); err != nil {
		return err
	}
	var targets []string
	repos := make(map[string]string)
	for _, path := range paths {
		target, rel, err := s.ResolveGitTarget(root, path)
		if err != nil {
			return err
		}
		dir, ok := repos[target.Dir]
		if !ok {
			dir = git.NewRepo(target.Dir).Root()
			repos[target.Dir] = dir
		}
		targets = append(targets, filepath.Join(dir, filepath.FromSlash(rel)))
	}
	if err := s.authorize(ctx, "git_stage", map[string]any{"paths": paths, "root": root}, targets...); err != nil {
		return err
	}
	return s.Engine.GitStage(ctx, paths, root)
}

func (s *scheduledToolService) GitCommit(ctx context.Context, msg, root string) error {
	if err := s.RequestMCPPermission(ctx, "git_commit", "write", ""); err != nil {
		return err
	}
	target, err := s.ResolveWorkspaceRoot(root)
	if err != nil {
		return err
	}
	if err := s.authorize(ctx, "git_commit", map[string]string{"message": msg, "root": root}, git.NewRepo(target.Dir).Root()); err != nil {
		return err
	}
	return s.Engine.GitCommit(ctx, msg, root)
}
