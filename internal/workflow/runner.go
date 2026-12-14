package workflow

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gode/internal/ai"
	"gode/internal/engine"
)

// Stage identifies the current phase of a one-click task workflow.
type Stage string

const (
	StagePreparingGit  Stage = "preparing_git"
	StageRunningAI     Stage = "running_ai"
	StageRunningChecks Stage = "running_checks"
	StageAutoFixing    Stage = "auto_fixing"
	StageReviewReady   Stage = "review_ready"
	StageFailed        Stage = "failed"
	StageCanceled      Stage = "canceled"
)

// ProgressEvent reports real-time workflow transitions to the UI progress bar.
type ProgressEvent struct {
	Stage        Stage
	Message      string
	Branch       string
	WorktreePath string
	Attempt      int
	MaxRetries   int
	CheckResult  *CheckResult
	Err          error
}

// AITurnFunc executes one AI coding/fix turn and returns when the turn finishes.
type AITurnFunc func(ctx context.Context, prompt string, attachments []ai.ContextAttachment, workdir string) error

// ChangedFilesFunc optionally returns file paths (relative or absolute) edited
// during the AI turn inside workdir so DetermineTestPackages can narrow `go test`.
type ChangedFilesFunc func(workdir string) []string

// RunSpec configures one complete task workflow run.
type RunSpec struct {
	Title        string
	IssueKey     string
	Prompt       string
	Attachments  []ai.ContextAttachment
	Git          GitPrepOptions
	RunVet       bool
	RunTests     bool
	Race         bool
	TestPackage  string
	MaxFixRounds int // default 2 when RunTests || RunVet
	RunAITurn    AITurnFunc
	ChangedFiles ChangedFilesFunc
	OnProgress   func(ProgressEvent)
	OnTestLine   func(string)
}

// RunResult summarizes the completed workflow execution.
type RunResult struct {
	Stage       Stage
	Git         GitPrepResult
	Check       CheckResult
	FixAttempts int
	Duration    time.Duration
	Summary     string
	Err         error
}

// Run executes the end-to-end task pipeline:
// PrepareGitSpace -> AI coding turn -> go vet / go test -> bounded AI auto-fix retries -> ReviewReady.
func Run(ctx context.Context, svc engine.Service, spec RunSpec) RunResult {
	start := time.Now()
	emit := func(ev ProgressEvent) {
		if spec.OnProgress != nil {
			spec.OnProgress(ev)
		}
	}

	res := RunResult{}
	maxRetries := spec.MaxFixRounds
	if maxRetries < 0 {
		maxRetries = 0
	}

	// 1. Prepare Git branch (default) or isolated Worktree.
	emit(ProgressEvent{Stage: StagePreparingGit, Message: "正在准备 Git 分支与执行环境..."})
	gitRes, err := PrepareGitSpace(ctx, svc, spec.Git)
	if err != nil {
		res.Stage = stageFromErr(err)
		res.Err = err
		res.Duration = time.Since(start)
		res.Summary = err.Error()
		emit(ProgressEvent{Stage: res.Stage, Message: err.Error(), Err: err})
		return res
	}
	res.Git = gitRes

	workdir := gitRes.WorktreePath
	// 2. Initial AI implementation turn.
	if spec.RunAITurn != nil {
		emit(ProgressEvent{
			Stage:        StageRunningAI,
			Message:      fmt.Sprintf("AI 正在执行任务（分支 %s）...", gitRes.Branch),
			Branch:       gitRes.Branch,
			WorktreePath: gitRes.WorktreePath,
		})
		if err := spec.RunAITurn(ctx, spec.Prompt, spec.Attachments, workdir); err != nil {
			res.Stage = stageFromErr(err)
			res.Err = err
			res.Duration = time.Since(start)
			res.Summary = err.Error()
			emit(ProgressEvent{Stage: res.Stage, Message: err.Error(), Branch: gitRes.Branch, WorktreePath: gitRes.WorktreePath, Err: err})
			return res
		}
	}

	// 3. Post-edit automated checks (go vet + go test) + bounded auto-fix loop.
	if !spec.RunVet && !spec.RunTests {
		res.Stage = StageReviewReady
		res.Duration = time.Since(start)
		res.Summary = fmt.Sprintf("任务执行完成（分支 %s），请审阅变更", gitRes.Branch)
		emit(ProgressEvent{Stage: StageReviewReady, Message: res.Summary, Branch: gitRes.Branch, WorktreePath: gitRes.WorktreePath})
		return res
	}

	for attempt := 0; ; attempt++ {
		if ctx.Err() != nil {
			res.Stage = StageCanceled
			res.Err = ctx.Err()
			res.Duration = time.Since(start)
			res.Summary = "任务已取消"
			emit(ProgressEvent{Stage: StageCanceled, Message: res.Summary, Err: ctx.Err()})
			return res
		}

		var changed []string
		if spec.ChangedFiles != nil {
			changed = spec.ChangedFiles(workdir)
		}
		rootForRel := spec.Git.Root
		if workdir != "" {
			rootForRel = workdir
		}
		targetPkg := DetermineTestPackages(changed, rootForRel, spec.TestPackage)

		emit(ProgressEvent{
			Stage:        StageRunningChecks,
			Message:      fmt.Sprintf("正在校验代码与运行测试 (%s)...", targetPkg),
			Branch:       gitRes.Branch,
			WorktreePath: gitRes.WorktreePath,
			Attempt:      attempt,
			MaxRetries:   maxRetries,
		})

		checkRes, err := RunChecks(ctx, svc, CheckRequest{
			RunVet:      spec.RunVet,
			RunTests:    spec.RunTests,
			Race:        spec.Race,
			Package:     targetPkg,
			Root:        spec.Git.Root,
			WorktreeDir: workdir,
			OnTestLine:  spec.OnTestLine,
		})
		if err != nil {
			res.Stage = stageFromErr(err)
			res.Err = err
			res.Duration = time.Since(start)
			res.Summary = err.Error()
			emit(ProgressEvent{Stage: res.Stage, Message: err.Error(), Err: err})
			return res
		}
		res.Check = checkRes

		if checkRes.OK {
			res.Stage = StageReviewReady
			res.Duration = time.Since(start)
			res.Summary = fmt.Sprintf("分支 %s · %s", gitRes.Branch, checkRes.Summary)
			emit(ProgressEvent{
				Stage:        StageReviewReady,
				Message:      res.Summary,
				Branch:       gitRes.Branch,
				WorktreePath: gitRes.WorktreePath,
				CheckResult:  &checkRes,
			})
			return res
		}

		// Failed checks: retry via AI if budget remains.
		if attempt >= maxRetries || spec.RunAITurn == nil {
			res.Stage = StageReviewReady
			res.Duration = time.Since(start)
			res.Summary = fmt.Sprintf("分支 %s · %s（已达自动修复上限 %d 轮，请人工查看）", gitRes.Branch, checkRes.Summary, maxRetries)
			emit(ProgressEvent{
				Stage:        StageReviewReady,
				Message:      res.Summary,
				Branch:       gitRes.Branch,
				WorktreePath: gitRes.WorktreePath,
				Attempt:      attempt,
				MaxRetries:   maxRetries,
				CheckResult:  &checkRes,
			})
			return res
		}

		res.FixAttempts++
		emit(ProgressEvent{
			Stage:        StageAutoFixing,
			Message:      fmt.Sprintf("%s，正在第 %d/%d 轮交回 AI 自动修复...", checkRes.Summary, attempt+1, maxRetries),
			Branch:       gitRes.Branch,
			WorktreePath: gitRes.WorktreePath,
			Attempt:      attempt + 1,
			MaxRetries:   maxRetries,
			CheckResult:  &checkRes,
		})

		fixPrompt := buildAutoFixPrompt(spec.IssueKey, checkRes.FailureLog, attempt+1, maxRetries)
		if err := spec.RunAITurn(ctx, fixPrompt, nil, workdir); err != nil {
			res.Stage = stageFromErr(err)
			res.Err = err
			res.Duration = time.Since(start)
			res.Summary = err.Error()
			emit(ProgressEvent{Stage: res.Stage, Message: err.Error(), Err: err})
			return res
		}
	}
}

func buildAutoFixPrompt(issueKey, failureLog string, round, maxRounds int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "自动验证未通过（第 %d/%d 轮自动修复）。", round, maxRounds)
	if issueKey != "" {
		fmt.Fprintf(&b, "请在不偏离工单 %s 需求的前提下，精准修复以下报错并确保测试全部通过：\n\n", issueKey)
	} else {
		b.WriteString("请精准修复以下报错并确保测试全部通过：\n\n")
	}
	b.WriteString(failureLog)
	return b.String()
}

func stageFromErr(err error) Stage {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return StageCanceled
	}
	return StageFailed
}
