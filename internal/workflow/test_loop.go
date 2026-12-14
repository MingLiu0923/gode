package workflow

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gode/internal/engine"
	"gode/internal/gotools"
)

// CheckRequest configures post-edit automated verification (go vet + go test).
type CheckRequest struct {
	RunVet      bool
	RunTests    bool
	Race        bool
	Package     string // e.g. "./internal/order/..." or "./..."
	Root        string
	WorktreeDir string // when non-empty, runs vet/tests directly inside this isolated worktree
	OnTestLine  func(string)
}

// CheckResult summarizes one verification pass across go vet and go test.
type CheckResult struct {
	OK         bool
	VetResult  *engine.GoCheckResult
	TestReport *gotools.TestReport
	Summary    string
	FailureLog string
}

// DetermineTestPackages infers targeted Go package patterns from edited file
// paths (accepting either relative paths or absolute paths under rootDir).
// An explicit non-default userPkg (anything other than "" or "./...") wins.
func DetermineTestPackages(changedPaths []string, rootDir, userPkg string) string {
	userPkg = strings.TrimSpace(userPkg)
	if userPkg != "" && userPkg != "./..." {
		return userPkg
	}
	seen := map[string]bool{}
	var dirs []string
	for _, raw := range changedPaths {
		if !strings.HasSuffix(raw, ".go") {
			continue
		}
		p := raw
		if filepath.IsAbs(p) && strings.TrimSpace(rootDir) != "" {
			rel, err := filepath.Rel(rootDir, p)
			if err != nil || strings.HasPrefix(rel, "..") {
				continue
			}
			p = rel
		}
		if filepath.IsAbs(p) {
			continue
		}
		dir := filepath.ToSlash(filepath.Dir(p))
		pkg := "."
		if dir != "." && dir != "" {
			pkg = "./" + strings.TrimPrefix(dir, "./")
		}
		if !seen[pkg] {
			seen[pkg] = true
			dirs = append(dirs, pkg)
		}
	}
	if len(dirs) == 0 {
		if userPkg != "" {
			return userPkg
		}
		return "./..."
	}
	sort.Strings(dirs)
	if len(dirs) == 1 {
		return dirs[0]
	}
	return "./..."
}

// RunChecks executes go vet and/or go test (targeting req.WorktreeDir when set,
// otherwise through svc) and formats concise diagnostic feedback for UI & AI self-healing.
func RunChecks(ctx context.Context, svc engine.Service, req CheckRequest) (CheckResult, error) {
	pkg := strings.TrimSpace(req.Package)
	if pkg == "" {
		pkg = "./..."
	}
	res := CheckResult{OK: true}
	var failParts []string

	if req.RunVet {
		var vetRes *engine.GoCheckResult
		var err error
		if strings.TrimSpace(req.WorktreeDir) != "" {
			vetRes, err = runGoVetInDir(ctx, req.WorktreeDir, pkg)
		} else {
			vetRes, err = svc.RunGoCheck(ctx, "vet", pkg, req.Root)
		}
		if err != nil {
			return CheckResult{}, fmt.Errorf("run go vet: %w", err)
		}
		res.VetResult = vetRes
		if vetRes != nil && !vetRes.OK {
			res.OK = false
			failParts = append(failParts, "### go vet 失败\n```\n"+truncateLog(vetRes.Output, 6000)+"\n```")
		}
	}

	if req.RunTests && res.OK {
		var rep *gotools.TestReport
		var err error
		if strings.TrimSpace(req.WorktreeDir) != "" {
			rep, err = gotools.RunTests(ctx, req.WorktreeDir, gotools.TestRequest{
				Package: pkg,
				Race:    req.Race,
				OnLine:  req.OnTestLine,
			})
		} else {
			rep, err = svc.RunTests(ctx, gotools.TestRequest{
				Root:    req.Root,
				Package: pkg,
				Race:    req.Race,
				OnLine:  req.OnTestLine,
			})
		}
		if err != nil {
			return CheckResult{}, fmt.Errorf("run go test: %w", err)
		}
		res.TestReport = rep
		if rep != nil && (rep.Failed > 0 || rep.BuildErr != "") {
			res.OK = false
			failParts = append(failParts, formatTestFailures(rep))
		}
	}

	if res.OK {
		if res.TestReport != nil {
			res.Summary = fmt.Sprintf("检查通过：通过 %d 个测试（跳过 %d）", res.TestReport.Passed, res.TestReport.Skipped)
		} else {
			res.Summary = "go vet 检查通过"
		}
	} else {
		res.FailureLog = strings.Join(failParts, "\n\n")
		if res.TestReport != nil && res.TestReport.Failed > 0 {
			res.Summary = fmt.Sprintf("测试失败：%d 个失败 / %d 个通过", res.TestReport.Failed, res.TestReport.Passed)
		} else if res.TestReport != nil && res.TestReport.BuildErr != "" {
			res.Summary = "测试编译失败"
		} else {
			res.Summary = "go vet 校验未通过"
		}
	}
	return res, nil
}

func formatTestFailures(rep *gotools.TestReport) string {
	var b strings.Builder
	b.WriteString("### go test 失败详情\n")
	if strings.TrimSpace(rep.BuildErr) != "" {
		b.WriteString("编译错误：\n```\n")
		b.WriteString(truncateLog(rep.BuildErr, 5000))
		b.WriteString("\n```\n")
	}
	failedCount := 0
	for _, tc := range rep.Cases {
		if tc.Status != "fail" {
			continue
		}
		failedCount++
		if failedCount > 15 {
			b.WriteString("... (更多失败用例已省略)\n")
			break
		}
		fmt.Fprintf(&b, "- `%s` (%s)\n", tc.Name, tc.Package)
		if out := strings.TrimSpace(tc.Output); out != "" {
			b.WriteString("```\n")
			b.WriteString(truncateLog(out, 1500))
			b.WriteString("\n```\n")
		}
	}
	return b.String()
}

func runGoVetInDir(ctx context.Context, dir, pkg string) (*engine.GoCheckResult, error) {
	if strings.HasPrefix(pkg, "-") {
		return nil, fmt.Errorf("invalid go package pattern %q", pkg)
	}
	start := time.Now()
	cmd := exec.CommandContext(ctx, "go", "vet", pkg)
	cmd.Dir = dir
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	return &engine.GoCheckResult{
		Kind:       "vet",
		Package:    pkg,
		OK:         err == nil,
		Output:     strings.TrimSpace(buf.String()),
		DurationMs: time.Since(start).Milliseconds(),
	}, nil
}

func truncateLog(s string, maxChars int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= maxChars {
		return s
	}
	return string(r[:maxChars]) + "\n... [truncated]"
}
