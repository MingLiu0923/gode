package ui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"gode/internal/engine"
	"gode/internal/keymap"
	"gode/internal/theme"
)

func TestDiffViewUndoAfterRevertToZeroDiff(t *testing.T) {
	ws := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", ws}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "core.autocrlf", "false")
	runGit("config", "user.name", "tester")
	runGit("config", "user.email", "tester@gode.dev")
	demoAbs := filepath.Join(ws, "demo.go")
	orig := "package demo\n\nfunc Hello() string {\n\treturn \"v1\"\n}\n"
	if err := os.WriteFile(demoAbs, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "demo.go")
	runGit("commit", "-m", "init")

	edited := "package demo\n\nfunc Hello() string {\n\treturn \"v2\"\n}\n"
	if err := os.WriteFile(demoAbs, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}

	eng, err := engine.New(ws, "gui")
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	app := NewApp(eng, "Ask", filepath.Join(t.TempDir(), "settings.json"))
	app.cfg.Locale = "zh-Hans"
	app.openFileTab(demoAbs)
	app.openDiffTab("demo.go", false)
	dt := app.activeDiffTab()
	if dt == nil || dt.Result == nil || len(dt.Result.Hunks) != 1 {
		t.Fatalf("expected 1 hunk in diff tab, got dt=%+v", dt)
	}

	// Simulate clicking » Revert hunk
	hCopy := dt.Result.Hunks[0]
	app.runDiffGitOp(dt, "demo.go", "还原改动块", func(ctx context.Context) error {
		return app.gitRepo.RevertHunk(ctx, "demo.go", hCopy)
	})
	if dt.Result != nil && len(dt.Result.Hunks) != 0 {
		t.Fatalf("expected 0 hunks after revert, got %d", len(dt.Result.Hunks))
	}

	// Render the empty diff screen and verify Undo button is visible!
	p := theme.Resolve(theme.Dark, true)
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			app.diffTabView(c, p, dt)
		})
	}, 1100, 520)
	tt.Frame()
	if !tt.HasText("与 HEAD 相比无差异") {
		t.Fatalf("expected zero-diff screen after reverting last hunk")
	}
	wantUndo := fmt.Sprintf("↩ 撤回「还原改动块」(%s)", keymap.DisplayStroke("⌘Z"))
	if !tt.HasText(wantUndo) {
		t.Fatalf("expected Undo CTA button %q on zero-diff screen", wantUndo)
	}

	// Trigger Undo -> diff and working file + open editor buffer must all be restored!
	app.undoDiffOp(dt)
	if dt.Result == nil || len(dt.Result.Hunks) != 1 {
		t.Fatalf("expected 1 hunk restored after undo, got %+v", dt.Result)
	}
	gotDisk, _ := os.ReadFile(demoAbs)
	if string(gotDisk) != edited {
		t.Fatalf("expected disk restored to %q, got %q", edited, string(gotDisk))
	}
	if gotBuf := app.tabs[demoAbs].doc.Buffer.String(); gotBuf != edited {
		t.Fatalf("expected open editor buffer synced to %q, got %q", edited, gotBuf)
	}

	// Trigger Redo -> back to zero diff!
	app.redoDiffOp(dt)
	if dt.Result != nil && len(dt.Result.Hunks) != 0 {
		t.Fatalf("expected 0 hunks after redo, got %d", len(dt.Result.Hunks))
	}
}

func TestBreakpointsModalAndCodeNavigationMap(t *testing.T) {
	ws := t.TempDir()
	codeAbs := filepath.Join(ws, "service.go")
	src := `package svc

type OrderService struct {
	ID string
}

func (s *OrderService) CreateOrder() int {
	x := 10
	y := x + 32
	return y
}

func ValidateOrder() bool {
	return true
}
`
	if err := os.WriteFile(filepath.Join(ws, "go.mod"), []byte("module example.com/svc\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(codeAbs, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	eng, err := engine.New(ws, "gui")
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	_, err = eng.ToggleBreakpoint(context.Background(), codeAbs, 8, "", "user")
	if err != nil {
		t.Fatal(err)
	}
	_, err = eng.ToggleBreakpoint(context.Background(), codeAbs, 14, "x > 0", "ai")
	if err != nil {
		t.Fatal(err)
	}

	app := NewApp(eng, "Ask", filepath.Join(t.TempDir(), "settings.json"))
	app.cfg.Locale = "zh-Hans"
	app.cfg.Minimap = true
	app.openFileTab(codeAbs)

	// 1. Render Editor with Code Navigation Map enabled and verify symbol landmarks appear
	ttEd := ui.NewTester(app.view, 1320, 780)
	ttEd.Frame()
	if !ttEd.HasText("OrderService") || !ttEd.HasText("CreateOrder") {
		t.Fatalf("expected symbol landmarks in Code Navigation Map")
	}

	// 2. Open View Breakpoints modal (⇧⌘F8) and verify breakpoints + preview + condition update
	app.openBreakpointsModal()
	ttEd.Frame()
	wantBPTitle := fmt.Sprintf("全部断点 (Breakpoints · %s)", app.shortcutHint(keymap.ActionViewBreakpoints))
	if !ttEd.HasText(wantBPTitle) || !ttEd.HasText("service.go:8") || !ttEd.HasText("service.go:14") {
		t.Fatalf("expected View Breakpoints modal %q listing both breakpoints", wantBPTitle)
	}

	if err := eng.SetBreakpointCondition(codeAbs, 8, "x == 10"); err != nil {
		t.Fatalf("SetBreakpointCondition: %v", err)
	}
	bps, _ := eng.ListBreakpoints(context.Background())
	if len(bps) != 2 || !strings.EqualFold(bps[0].Condition, "x == 10") {
		t.Fatalf("expected updated breakpoint condition, got %+v", bps)
	}

	eng.ClearBreakpoints()
	ttEd.Frame()
	if !ttEd.HasText("当前没有设置断点") {
		t.Fatalf("expected empty breakpoints state after ClearBreakpoints")
	}
}
