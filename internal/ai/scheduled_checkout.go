package ai

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"gode/internal/config"
	"gode/internal/engine"
	"gode/internal/git"
	"gode/internal/ipc"
)

// A scheduled run can wrap the window's engine or own an isolated checkout.
// Native agents connect through the same per-run tool gate as direct backends.
type scheduledEnvironment struct {
	service          *scheduledToolService
	server           *ipc.Server
	isolated         bool
	attachRoot       string
	permission       SchedulePermission
	discardUnstarted func() error
}

// A direct backend must explicitly bind every workspace tool to the run's service.
type scheduledDirectBackend interface {
	withScheduledTools(*scheduledToolService) Backend
}

func (b *OpenAICompatBackend) withScheduledTools(service *scheduledToolService) Backend {
	scoped := *b
	scoped.Service = service
	return &scoped
}

func (r *ScheduledRunner) prepareEnvironment(ctx context.Context, task ScheduledTask, run ScheduledRun) (*scheduledEnvironment, error) {
	isolated := task.ExecutionTarget == ScheduleWorktree
	if !isolated && task.ExecutionTarget != "" && task.ExecutionTarget != ScheduleWorkspace {
		return nil, scheduleErrorf("unknown execution target %q", "未知的执行目录类型 %q", task.ExecutionTarget)
	}
	if err := task.applySchedulePermission(); err != nil {
		return nil, err
	}
	native := false
	switch r.manager.Backend(task.BackendID).(type) {
	case *ClaudeCLIBackend, *ACPBackend:
		native = true
	case scheduledDirectBackend:
	default:
		return nil, scheduleErrorf("AI backend %q is unavailable or does not support task permissions", "AI 后端 %q 不可用，或不支持任务执行权限", task.BackendID)
	}

	host := r.manager.eng
	eng := host
	var cleanup func() error
	if isolated {
		var err error
		eng, cleanup, err = r.createCheckout(ctx, task, run)
		if err != nil {
			return nil, err
		}
	} else if eng == nil {
		return nil, scheduleErrorf("scheduled task requires an active workspace engine", "执行定时任务需要打开工作区")
	}

	req := TurnRequest{SessionID: run.SessionID, PrimaryRoot: eng.RootDir(), ScopeRoot: task.ScopeRoot, WorkspaceRoots: eng.WorkspaceRoots(), Mode: task.Mode, Approval: task.Approval, schedulePermission: task.Permission}
	env := &scheduledEnvironment{permission: task.Permission, isolated: isolated, attachRoot: filepath.Join(r.store.dir, "tools", run.ID), discardUnstarted: cleanup}
	if isolated {
		// The selected source repository has already been resolved into this checkout.
		req.ScopeRoot = ""
		env.service = newWorktreeService(eng, r.manager.broker, req, host)
	} else {
		env.service = newWorkspaceTaskService(host, r.manager.broker, req)
	}
	if native {
		var err error
		env.server, err = ipc.Listen(env.attachRoot, env.service)
		if err != nil {
			env.close()
			err = scheduleErrorf("start scheduled task tool server: %w", "启动任务工具服务失败：%w", err)
			if cleanup != nil {
				err = errors.Join(err, cleanup())
			}
			return nil, err
		}
	}
	return env, nil
}

func (r *ScheduledRunner) createCheckout(ctx context.Context, task ScheduledTask, run ScheduledRun) (*engine.Engine, func() error, error) {
	source := r.root
	if task.ScopeRoot != "" {
		if r.manager.eng == nil {
			return nil, nil, scheduleErrorf("workspace root %q is unavailable", "工作区目录 %q 不可用", task.ScopeRoot)
		}
		root, err := r.manager.eng.ResolveWorkspaceRoot(task.ScopeRoot)
		if err != nil {
			return nil, nil, err
		}
		source = root.Dir
	}
	repo := git.NewRepo(source)
	if !repo.IsRepo(ctx) {
		return nil, nil, scheduleErrorf("cannot create a worktree: %s is not a Git working tree", "无法创建工作树，%s 不是 Git 工作区", source)
	}
	if !git.SamePath(source, repo.Root()) {
		return nil, nil, scheduleErrorf("an isolated Git worktree requires a repository root; choose %s or run in the current workspace", "独立 Git 工作树需要仓库根目录。请选择 %s，或改用当前工作区", repo.Root())
	}
	if rel, err := filepath.Rel(git.CanonicalPath(repo.Root()), git.CanonicalPath(run.ExecutionRoot)); err == nil && filepath.IsLocal(rel) {
		return nil, nil, scheduleErrorf("the scheduled worktree directory must be outside %s", "定时任务的工作树目录必须位于 %s 之外", repo.Root())
	}
	if err := os.MkdirAll(filepath.Dir(run.ExecutionRoot), 0700); err != nil {
		return nil, nil, err
	}
	path, err := repo.CreateWorktreeWithOptions(ctx, git.CreateWorktreeOptions{DirPath: run.ExecutionRoot, Base: "HEAD", Detach: true})
	if err != nil {
		return nil, nil, scheduleErrorf("create worktree from HEAD: %w", "基于 HEAD 创建工作树失败：%w", err)
	}
	cleanup := func() error {
		// Cancellation of the run must not interrupt rollback of a just-created
		// checkout. Do not force removal if another actor has modified its files.
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := repo.RemoveWorktree(ctx, path, false); err != nil {
			return scheduleErrorf("remove unstarted worktree %s: %w", "清理未启动任务的工作树 %s 失败：%w", path, err)
		}
		return nil
	}
	eng, err := engine.New(path, "headless")
	if err != nil {
		return nil, nil, errors.Join(err, cleanup())
	}
	cfg := config.Load(config.DefaultPath())
	eng.ConfigureLSPs(cfg.BuildLSPConfigsForWorkspace(path))
	eng.SetAutoStartLSP(true)
	return eng, cleanup, nil
}

func (c *scheduledEnvironment) close() {
	c.service.stop()
	if c.server != nil {
		_ = c.server.Close()
	}
	if c.isolated {
		_ = c.service.Engine.Close()
	}
}
