package ui

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"gode/internal/dap"
	"gode/internal/engine"
	"gode/internal/theme"
)

func TestDebugPanelAllStatesRenderCleanly(t *testing.T) {
	ws := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		full := filepath.Join(ws, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/harborlike\n\ngo 1.24\n")
	write("cmd/web/main.go", "package main\nfunc main() {}\n")
	write("cmd/worker/main.go", "package main\nfunc main() {}\n")
	write("app/service/svc.go", "package service\nfunc Run() {}\n")

	eng, err := engine.New(ws, "gui")
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	app := NewApp(eng, "Ask", filepath.Join(t.TempDir(), "settings.json"))
	app.cfg.Locale = "zh-Hans"
	app.showBottom = true
	app.bottomTab = bottomDebug
	app.lastDebugCfg = &dap.LaunchConfig{Mode: "debug", Program: "./cmd/web"}
	app.lastDebugLabel = "./cmd/web"

	p := theme.Resolve(theme.Dark, true)
	var curSnap *dap.Snapshot
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			app.debugPanelView(c, p, curSnap)
		})
	}, 1080, 420)

	// 1. Idle state discovers ./cmd/web and ./cmd/worker automatically
	curSnap = &dap.Snapshot{State: "idle"}
	tt.Frame()
	if !tt.HasText("调试主程序 ./cmd/web") || !tt.HasText("调试主程序 ./cmd/worker") {
		t.Fatalf("expected discovered main package buttons in idle debug panel")
	}

	// 2. Starting state shows compiling banner & cancel button
	curSnap = &dap.Snapshot{
		State:   "starting",
		Mode:    "debug",
		Program: "./cmd/web",
		Output:  []string{"正在编译并启动 Delve (debug · ./cmd/web)..."},
	}
	tt.Frame()
	if !tt.HasText("取消启动") || !tt.HasText("正在编译并启动 ./cmd/web (debug)...") {
		t.Fatalf("expected starting banner and cancel button")
	}

	// 3. Error state shows actionable error banner + retry/copy/back buttons
	curSnap = &dap.Snapshot{
		State:   "error",
		Mode:    "debug",
		Program: "./cmd/web",
		Error:   "dap launch: Build error: undefined: Foo",
		Output:  []string{"Build Error: go build ./cmd/web", "./cmd/web/main.go:10: undefined: Foo"},
	}
	tt.Frame()
	if !tt.HasText("Delve 调试启动失败") || !tt.HasText("重新调试") || !tt.HasText("复制错误") || !tt.HasText("返回启动页") {
		t.Fatalf("expected error banner and recovery buttons in error debug state")
	}

	// 4. Exited state keeps persistent toolbar (never dead-ends the user)
	curSnap = &dap.Snapshot{
		State:   "exited",
		Mode:    "debug",
		Program: "./cmd/web",
		Output:  []string{"result: 42", "Process 1234 has exited with status 0"},
	}
	tt.Frame()
	if !tt.HasText("已退出") || !tt.HasText("重新调试") || !tt.HasText("返回启动页") || !tt.HasText("result: 42") {
		t.Fatalf("expected persistent restart toolbar and program stdout in exited debug state")
	}
}
