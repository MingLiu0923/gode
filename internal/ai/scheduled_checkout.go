package ai

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"gode/internal/config"
	"gode/internal/engine"
	"gode/internal/git"
	"gode/internal/ipc"
)

// Each checkout has its own engine and tool server. The parent manager still
// owns cancellation, approvals, and the live conversation seen in the task panel.
type scheduledCheckout struct {
	service *worktreeService
	server  *ipc.Server
}

func (r *ScheduledRunner) openCheckout(ctx context.Context, task ScheduledTask, run ScheduledRun) (*scheduledCheckout, error) {
	source := r.root
	if task.ScopeRoot != "" {
		if r.manager.eng == nil {
			return nil, fmt.Errorf("workspace root %q is unavailable", task.ScopeRoot)
		}
		root, err := r.manager.eng.ResolveWorkspaceRoot(task.ScopeRoot)
		if err != nil {
			return nil, err
		}
		source = root.Dir
	}
	repo := git.NewRepo(source)
	if !repo.IsRepo(ctx) {
		return nil, fmt.Errorf("cannot create a worktree: %s is not a Git working tree", source)
	}
	if rel, err := filepath.Rel(git.CanonicalPath(repo.Root()), git.CanonicalPath(run.ExecutionRoot)); err == nil && filepath.IsLocal(rel) {
		return nil, fmt.Errorf("the scheduled worktree directory must be outside %s", repo.Root())
	}
	if err := os.MkdirAll(filepath.Dir(run.ExecutionRoot), 0700); err != nil {
		return nil, err
	}
	path, err := repo.CreateWorktreeWithOptions(ctx, git.CreateWorktreeOptions{DirPath: run.ExecutionRoot, Base: "HEAD", Detach: true})
	if err != nil {
		return nil, fmt.Errorf("create worktree from HEAD: %w", err)
	}
	eng, err := engine.New(path, "headless")
	if err != nil {
		return nil, err
	}
	cfg := config.Load(config.DefaultPath())
	eng.ConfigureLSPs(cfg.BuildLSPConfigsForWorkspace(path))
	eng.SetAutoStartLSP(true)
	req := TurnRequest{SessionID: run.SessionID, PrimaryRoot: path, WorkspaceRoots: eng.WorkspaceRoots(), Mode: task.Mode, Approval: task.Approval}
	service := newWorktreeService(eng, r.manager.broker, req, r.manager.eng)
	checkout := &scheduledCheckout{service: service}
	switch r.manager.Backend(task.BackendID).(type) {
	case *ClaudeCLIBackend, *ACPBackend:
		checkout.server, err = ipc.Listen(path, service)
		if err != nil {
			service.stop()
			_ = eng.Close()
			return nil, fmt.Errorf("open isolated worktree tool server: %w", err)
		}
	}
	return checkout, nil
}

func (c *scheduledCheckout) close() {
	c.service.stop()
	if c.server != nil {
		_ = c.server.Close()
	}
	_ = c.service.Engine.Close()
}
