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

// A scheduled run can wrap the window's engine or own an isolated checkout.
// Native agents connect through the same per-run tool gate as direct backends.
type scheduledEnvironment struct {
	service    *scheduledToolService
	server     *ipc.Server
	isolated   bool
	attachRoot string
	permission SchedulePermission
}

func (r *ScheduledRunner) prepareEnvironment(ctx context.Context, task ScheduledTask, run ScheduledRun) (*scheduledEnvironment, error) {
	isolated := task.ExecutionTarget == ScheduleWorktree
	if !isolated && task.ExecutionTarget != "" && task.ExecutionTarget != ScheduleWorkspace {
		return nil, fmt.Errorf("unknown execution target %q", task.ExecutionTarget)
	}
	if !isolated && task.Permission == "" {
		return nil, nil
	}

	host := r.manager.eng
	eng := host
	if isolated {
		var err error
		eng, err = r.createCheckout(ctx, task, run)
		if err != nil {
			return nil, err
		}
	} else if eng == nil {
		return nil, fmt.Errorf("scheduled task requires an active workspace engine")
	}

	req := TurnRequest{SessionID: run.SessionID, PrimaryRoot: eng.RootDir(), ScopeRoot: task.ScopeRoot, WorkspaceRoots: eng.WorkspaceRoots(), Mode: task.Mode, Approval: task.Approval, schedulePermission: task.Permission}
	env := &scheduledEnvironment{permission: task.Permission, isolated: isolated, attachRoot: filepath.Join(r.store.dir, "tools", run.ID)}
	if isolated {
		// The selected source repository has already been resolved into this checkout.
		req.ScopeRoot = ""
		env.service = newWorktreeService(eng, r.manager.broker, req, host)
	} else {
		env.service = newWorkspaceTaskService(host, r.manager.broker, req)
	}
	switch r.manager.Backend(task.BackendID).(type) {
	case *ClaudeCLIBackend, *ACPBackend:
		var err error
		env.server, err = ipc.Listen(env.attachRoot, env.service)
		if err != nil {
			env.close()
			return nil, fmt.Errorf("start scheduled task tool server: %w", err)
		}
	case *OpenAICompatBackend: // Invokes env.service directly.
	default:
		if task.Permission != "" {
			env.close()
			return nil, fmt.Errorf("AI backend %q is unavailable or does not support task permissions", task.BackendID)
		}
	}
	return env, nil
}

func (r *ScheduledRunner) createCheckout(ctx context.Context, task ScheduledTask, run ScheduledRun) (*engine.Engine, error) {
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
	return eng, nil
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
