package gotools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// TestRequest configures a structured `go test -json` run.
type TestRequest struct {
	Package     string `json:"package,omitempty"`      // default "./..."
	Run         string `json:"run,omitempty"`          // -run regex
	Race        bool   `json:"race,omitempty"`         // -race
	ModReadonly bool   `json:"mod_readonly,omitempty"` // -mod=readonly
}

// TestCaseResult is the structured result of one Go test.
type TestCaseResult struct {
	Package string  `json:"package"`
	Name    string  `json:"name"`
	Status  string  `json:"status"` // "pass", "fail", "skip"
	Elapsed float64 `json:"elapsed_sec"`
	Output  string  `json:"output,omitempty"`
}

// TestReport summarizes a `go test -json` execution.
type TestReport struct {
	Passed   int              `json:"passed"`
	Failed   int              `json:"failed"`
	Skipped  int              `json:"skipped"`
	BuildErr string           `json:"build_error,omitempty"`
	Cases    []TestCaseResult `json:"cases"`
}

type goTestEvent struct {
	Action  string  `json:"Action"`
	Package string  `json:"Package"`
	Test    string  `json:"Test"`
	Elapsed float64 `json:"Elapsed"`
	Output  string  `json:"Output"`
}

// RunTests executes `go test -json` and returns structured pass/fail results.
func RunTests(ctx context.Context, rootDir string, req TestRequest) (*TestReport, error) {
	pkg := strings.TrimSpace(req.Package)
	if pkg == "" {
		pkg = "./..."
	}
	args := []string{"test", "-json", "-count=1"}
	if req.ModReadonly {
		args = append(args, "-mod=readonly")
	}
	if req.Race {
		args = append(args, "-race")
	}
	if strings.TrimSpace(req.Run) != "" {
		args = append(args, "-run", req.Run)
	}
	args = append(args, pkg)

	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = rootDir
	cmd.Env = os.Environ()

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	_ = cmd.Run() // non-zero exit is expected when tests fail

	report := &TestReport{}
	type key struct{ pkg, test string }
	outputs := make(map[key]*strings.Builder)
	order := make([]key, 0)
	seen := make(map[key]bool)
	results := make(map[key]*TestCaseResult)
	var pkgErrs strings.Builder

	sc := bufio.NewScanner(&stdout)
	sc.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "{") {
			if line != "" {
				pkgErrs.WriteString(line + "\n")
			}
			continue
		}
		var ev goTestEvent
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		if ev.Test == "" {
			if ev.Action == "output" && (strings.Contains(ev.Output, "FAIL") || strings.Contains(ev.Output, "build failed") || strings.Contains(ev.Output, "# ")) {
				pkgErrs.WriteString(ev.Output)
			}
			continue
		}
		k := key{pkg: ev.Package, test: ev.Test}
		if !seen[k] {
			seen[k] = true
			order = append(order, k)
			outputs[k] = &strings.Builder{}
		}
		switch ev.Action {
		case "output":
			outputs[k].WriteString(ev.Output)
		case "pass", "fail", "skip":
			results[k] = &TestCaseResult{
				Package: ev.Package,
				Name:    ev.Test,
				Status:  ev.Action,
				Elapsed: ev.Elapsed,
			}
		}
	}

	for _, k := range order {
		tc, ok := results[k]
		if !ok {
			continue
		}
		switch tc.Status {
		case "pass":
			report.Passed++
		case "fail":
			report.Failed++
			tc.Output = strings.TrimSpace(outputs[k].String())
		case "skip":
			report.Skipped++
		}
		report.Cases = append(report.Cases, *tc)
	}

	errText := strings.TrimSpace(stderr.String())
	if pkgErrs.Len() > 0 {
		if errText != "" {
			errText += "\n"
		}
		errText += strings.TrimSpace(pkgErrs.String())
	}
	if errText != "" && report.Passed == 0 && report.Failed == 0 {
		report.BuildErr = errText
	}
	return report, nil
}

// ProfileRequest configures a CPU or Memory pprof capture.
type ProfileRequest struct {
	Kind        string `json:"kind,omitempty"`         // "cpu" (default) or "mem"
	Package     string `json:"package,omitempty"`      // Go package to benchmark, default "."
	Bench       string `json:"bench,omitempty"`        // -bench regex, default "."
	BenchTime   string `json:"bench_time,omitempty"`   // e.g. "1s" (default "500ms")
	URL         string `json:"url,omitempty"`          // Optional live pprof URL instead of running benchmarks
	ModReadonly bool   `json:"mod_readonly,omitempty"`
}

// ProfileEntry represents one row of `go tool pprof -top -lines`.
type ProfileEntry struct {
	Flat     string `json:"flat"`
	FlatPct  string `json:"flat_pct"`
	SumPct   string `json:"sum_pct"`
	Cum      string `json:"cum"`
	CumPct   string `json:"cum_pct"`
	Function string `json:"function"`
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
}

// ProfileReport holds structured pprof Top-N hotspot results.
type ProfileReport struct {
	Kind    string         `json:"kind"`
	Target  string         `json:"target"`
	Summary string         `json:"summary"`
	Top     []ProfileEntry `json:"top"`
	Raw     string         `json:"raw,omitempty"`
}

// RunProfile captures a pprof profile (via `go test -bench` or live URL) and parses Top-N hotspots.
func RunProfile(ctx context.Context, rootDir string, req ProfileRequest) (*ProfileReport, error) {
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind == "" {
		kind = "cpu"
	}

	var pprofSource string
	var cleanup func()

	if strings.TrimSpace(req.URL) != "" {
		pprofSource = strings.TrimSpace(req.URL)
	} else {
		tmpDir, err := os.MkdirTemp("", "gode-pprof-*")
		if err != nil {
			return nil, err
		}
		cleanup = func() { _ = os.RemoveAll(tmpDir) }
		defer cleanup()

		profFile := filepath.Join(tmpDir, kind+".prof")
		pkg := strings.TrimSpace(req.Package)
		if pkg == "" {
			pkg = "."
		}
		bench := strings.TrimSpace(req.Bench)
		if bench == "" {
			bench = "."
		}
		benchTime := strings.TrimSpace(req.BenchTime)
		if benchTime == "" {
			benchTime = "500ms"
		}

		args := []string{"test"}
		if req.ModReadonly {
			args = append(args, "-mod=readonly")
		}
		switch kind {
		case "mem", "heap":
			args = append(args, "-run=^$", "-bench="+bench, "-benchtime="+benchTime, "-memprofile="+profFile)
		case "goroutine", "block":
			// Real Go goroutine/blocking contention profile across tests & benchmarks!
			args = append(args, "-blockprofile="+profFile, "-blockprofilerate=1")
		case "mutex":
			args = append(args, "-mutexprofile="+profFile, "-mutexprofilefraction=1")
		default:
			args = append(args, "-run=^$", "-bench="+bench, "-benchtime="+benchTime, "-cpuprofile="+profFile)
		}
		args = append(args, pkg)

		cmd := exec.CommandContext(ctx, "go", args...)
		cmd.Dir = rootDir
		cmd.Env = os.Environ()
		out, err := cmd.CombinedOutput()
		if err != nil {
			return nil, fmt.Errorf("profile run failed: %v\n%s", err, strings.TrimSpace(string(out)))
		}
		if _, statErr := os.Stat(profFile); statErr != nil {
			return nil, fmt.Errorf("no profile samples generated for %q in %s\n%s", kind, pkg, strings.TrimSpace(string(out)))
		}
		pprofSource = profFile
	}

	pprofCmd := exec.CommandContext(ctx, "go", "tool", "pprof", "-top", "-lines", "-nodecount=25", pprofSource)
	pprofCmd.Dir = rootDir
	pprofOut, err := pprofCmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("go tool pprof failed: %v\n%s", err, strings.TrimSpace(string(pprofOut)))
	}

	raw := string(pprofOut)
	report := &ProfileReport{
		Kind:   kind,
		Target: pprofSource,
		Raw:    raw,
	}

	var summaryLines []string
	inTable := false
	for _, line := range strings.Split(raw, "\n") {
		trim := strings.TrimSpace(line)
		if trim == "" {
			continue
		}
		if strings.HasPrefix(trim, "flat ") && strings.Contains(trim, "cum%") {
			inTable = true
			continue
		}
		if !inTable {
			summaryLines = append(summaryLines, trim)
			continue
		}
		fields := strings.Fields(trim)
		if len(fields) >= 6 {
			fnRaw := strings.Join(fields[5:], " ")
			fnName, fileRef, lineNum := splitPprofFuncLocation(fnRaw)
			report.Top = append(report.Top, ProfileEntry{
				Flat:     fields[0],
				FlatPct:  fields[1],
				SumPct:   fields[2],
				Cum:      fields[3],
				CumPct:   fields[4],
				Function: fnName,
				File:     fileRef,
				Line:     lineNum,
			})
		}
	}
	report.Summary = strings.Join(summaryLines, " | ")
	return report, nil
}

func splitPprofFuncLocation(raw string) (fn, file string, line int) {
	// With `-lines`, pprof formats the trailing column as: `pkg.Func /abs/or/rel/file.go:123`
	parts := strings.Fields(raw)
	if len(parts) >= 2 {
		loc := parts[len(parts)-1]
		if colon := strings.LastIndexByte(loc, ':'); colon > 0 {
			if n, err := strconv.Atoi(loc[colon+1:]); err == nil && n > 0 {
				return strings.Join(parts[:len(parts)-1], " "), loc[:colon], n
			}
		}
	}
	return raw, "", 0
}
