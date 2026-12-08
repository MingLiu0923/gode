package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"gode/internal/ai"
	"gode/internal/engine"
	"gode/internal/gotools"
	"gode/internal/keymap"
)

type fakeUIAIBackend struct {
	id   string
	name string
	eng  *engine.Engine
	brk  *ai.ApprovalBroker
	path string
}

func (f *fakeUIAIBackend) ID() string           { return f.id }
func (f *fakeUIAIBackend) Name() string         { return f.name }
func (f *fakeUIAIBackend) Kind() ai.BackendKind { return ai.BackendOpenAICompat }
func (f *fakeUIAIBackend) Capabilities() ai.BackendCapabilities {
	return ai.BackendCapabilities{
		SupportsTokenCount:  true,
		SupportsDirectTools: true,
		PermissionModeLabel: "缓冲审阅 · 直连引擎",
	}
}

func (f *fakeUIAIBackend) RunTurn(ctx context.Context, req ai.TurnRequest, emit func(ai.Event)) error {
	// 1. Two consecutive read-only tools -> should collapse into ONE grouped summary line!
	emit(ai.Event{
		Kind:        ai.EventToolStart,
		ToolCallID:  "ro-1",
		ToolName:    "editor_read",
		DisplayVerb: "读取文件",
		Target:      "main.go",
		FilePath:    "main.go",
		ReadOnly:    true,
	})
	emit(ai.Event{
		Kind:       ai.EventToolDone,
		ToolCallID: "ro-1",
		ToolName:   "editor_read",
		ReadOnly:   true,
		Output:     "package main",
	})
	emit(ai.Event{
		Kind:        ai.EventToolStart,
		ToolCallID:  "ro-2",
		ToolName:    "workspace_search",
		DisplayVerb: "搜索工作区",
		Target:      "value",
		ReadOnly:    true,
	})
	emit(ai.Event{
		Kind:       ai.EventToolDone,
		ToolCallID: "ro-2",
		ToolName:   "workspace_search",
		ReadOnly:   true,
		Output:     "main.go:4",
	})

	// 2. Edit live buffer (protected by Pre-Turn Checkpoint -> preserves user's unsaved edit!).
	emit(ai.Event{
		Kind:        ai.EventToolStart,
		ToolCallID:  "ed-1",
		ToolName:    "editor_edit",
		DisplayVerb: "修改文件",
		Target:      "main.go",
		FilePath:    "main.go",
		ReadOnly:    false,
	})
	_, err := f.eng.EditFile(ctx, engine.EditRequest{
		Path:    "main.go",
		OldText: "return 1",
		NewText: "return 99",
		Save:    false,
	})
	emit(ai.Event{
		Kind:         ai.EventToolDone,
		ToolCallID:   "ed-1",
		ToolName:     "editor_edit",
		FilePath:     "main.go",
		IsError:      err != nil,
		AddedLines:   1,
		DeletedLines: 1,
	})

	// 3. Pause on Sticky Approval Card for go_test_run!
	emit(ai.Event{
		Kind:        ai.EventToolStart,
		ToolCallID:  "tst-1",
		ToolName:    "go_test_run",
		DisplayVerb: "运行测试",
		Target:      "./...",
		ReadOnly:    false,
	})
	apprErr := f.brk.Request(ctx, ai.PendingApproval{
		SessionID: req.SessionID,
		ToolName:  "go_test_run",
		Category:  "test",
		Verb:      "运行测试",
		Target:    "go test ./...",
		Reason:    "执行 Go 工具链命令",
	})
	emit(ai.Event{
		Kind:       ai.EventToolDone,
		ToolCallID: "tst-1",
		ToolName:   "go_test_run",
		IsError:    apprErr != nil,
		Output:     "PASS",
	})

	emit(ai.Event{Kind: ai.EventTextDelta, Text: "已修复 `main.go:4` 的返回值并完成验证。"})
	emit(ai.Event{Kind: ai.EventUsage, InputTokens: 840, OutputTokens: 160})
	emit(ai.Event{Kind: ai.EventDone, StopReason: "stop"})
	return nil
}

func TestAISidebarTogglePopoversAndSmallScreenAutoCollapse(t *testing.T) {
	ws := t.TempDir()
	mainPath := filepath.Join(ws, "main.go")
	_ = os.WriteFile(filepath.Join(ws, "go.mod"), []byte("module demo\n\ngo 1.24\n"), 0o644)
	_ = os.WriteFile(mainPath, []byte("package main\n\nfunc value() int { return 1 }\n"), 0o644)

	eng, err := engine.New(ws, "test")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Close()

	cfgPath := filepath.Join(t.TempDir(), "settings.json")
	app := NewApp(eng, "MCP", cfgPath)
	cleanupTestApp(t, app)
	app.openFileTab(mainPath)

	// Narrow window (< 1360px): opening AI sidebar via ToggleAI shortcut should auto-collapse left file tree!
	tt := ui.NewTester(app.view, 1240, 820)
	tt.Frame()
	if !app.showSidebar {
		t.Fatal("expected file tree sidebar open initially")
	}

	aiMods, aiKey := testActionStroke(t, app, keymap.ActionToggleAI)
	tt.Key(aiMods, aiKey)
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if !app.ai.show {
		t.Fatalf("expected %s to open AI Agent sidebar", keymap.FormatStroke(aiMods, aiKey))
	}
	if app.showSidebar {
		t.Fatal("expected narrow window (<1360px) to auto-collapse left file tree when opening AI sidebar")
	}
	if !tt.HasText("Gode 原生 AI Agent") {
		t.Fatalf("expected AI sidebar empty launchpad; texts=%v", tt.Texts())
	}

	// 1. Unified Session Settings Popover (Model + full Effort incl. xhigh + Fast Mode + Plan + Permission)
	if err := tt.Click("缓冲审阅"); err != nil {
		t.Fatalf("click unified session settings pill: %v; texts=%v", err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("Opus") || !tt.HasText("xhigh") || !tt.HasText("max") || !tt.HasText("Fast 模式") || !tt.HasText("Plan 模式") {
		t.Fatalf("expected unified session settings options; texts=%v", tt.Texts())
	}
	if err := tt.Click("Opus"); err != nil {
		t.Fatalf("select Opus model: %v", err)
	}
	tt.Frame()
	if err := tt.Click("xhigh"); err != nil {
		t.Fatalf("select xhigh effort: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Fast 模式"); err != nil {
		t.Fatalf("toggle Fast Mode: %v", err)
	}
	tt.Frame()
	if snap := app.currentAISessionSnapshot(); snap == nil || snap.Model != "opus" || snap.Effort != "xhigh" || !ai.IsFastServiceTier(snap.ServiceTier) {
		t.Fatalf("expected model=opus effort=xhigh fast=on, got %+v", snap)
	}
	if app.cfg.AI.BackendModels["claude_cli"] != "opus" {
		t.Fatalf("expected BackendModels[claude_cli] persisted as opus, got %+v", app.cfg.AI.BackendModels)
	}

	// Dismiss settings popover, then use top-right compact Backend pill to switch to OpenAI preset!
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if err := tt.Click("Claude"); err != nil {
		t.Fatalf("click top-right Backend pill: %v; texts=%v", err, tt.Texts())
	}
	tt.Frame()
	if err := tt.Click("OpenAI 兼容"); err != nil {
		t.Fatalf("select openai backend: %v", err)
	}
	tt.Frame()
	if app.cfg.AI.DefaultBackend != "openai" {
		t.Fatalf("DefaultBackend = %q, want openai", app.cfg.AI.DefaultBackend)
	}

	// Re-open unified Session Settings Popover on OpenAI backend -> verify gpt-5.4 & minimal/xhigh efforts!
	if err := tt.Click("缓冲审阅"); err != nil {
		t.Fatalf("open OpenAI session settings: %v", err)
	}
	tt.Frame()
	if !tt.HasText("gpt-5.4") || !tt.HasText("minimal") || !tt.HasText("xhigh") {
		t.Fatalf("expected OpenAI models & minimal..xhigh efforts; texts=%v", tt.Texts())
	}
	if err := tt.Click("gpt-5.4"); err != nil {
		t.Fatalf("select gpt-5.4: %v", err)
	}
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if snap := app.currentAISessionSnapshot(); snap == nil || snap.Model != "gpt-5.4" {
		t.Fatalf("expected model=gpt-5.4, got %+v", snap)
	}

	// Open Conversation List popover and verify workspace/all-projects tabs.
	if err := tt.Click("新对话"); err != nil {
		t.Fatalf("click sessions trigger: %v", err)
	}
	tt.Frame()
	if !tt.HasText("全部项目") {
		t.Fatalf("expected Conversation List popover scope tabs; texts=%v", tt.Texts())
	}
}

func TestAISidebarPermissionPickerAndSlashCommands(t *testing.T) {
	ws := t.TempDir()
	mainPath := filepath.Join(ws, "main.go")
	_ = os.WriteFile(filepath.Join(ws, "go.mod"), []byte("module demo\n\ngo 1.24\n"), 0o644)
	_ = os.WriteFile(mainPath, []byte("package main\n\nfunc main() {}\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(ws, ".claude", "commands"), 0o755)
	_ = os.WriteFile(filepath.Join(ws, ".claude", "commands", "deploy.md"), []byte("Deploy checklist\n"), 0o644)

	eng, err := engine.New(ws, "test")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Close()

	cfgPath := filepath.Join(t.TempDir(), "settings.json")
	app := NewApp(eng, "MCP", cfgPath)
	cleanupTestApp(t, app)
	app.openFileTab(mainPath)
	app.ai.show = true

	tt := ui.NewTester(app.view, 1480, 900)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()

	// 1. 1-Click ⚡ Fast Mode button right in composer toolbar!
	if err := tt.Click("⚡"); err != nil {
		t.Fatalf("click composer Fast toggle: %v; texts=%v", err, tt.Texts())
	}
	tt.Frame()
	if snap := app.currentAISessionSnapshot(); snap == nil || !ai.IsFastServiceTier(snap.ServiceTier) {
		t.Fatalf("expected Fast Mode ON after clicking ⚡, got %+v", snap)
	}

	// 2. Unified Session Settings Popover -> verify all 4 permission policies & select Auto!
	if err := tt.Click("缓冲审阅"); err != nil {
		t.Fatalf("click session settings pill: %v; texts=%v", err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("自动放行") || !tt.HasText("跳过确认 (YOLO)") || !tt.HasText("不询问（仅安全）") {
		t.Fatalf("expected all 4 permission policies in popover; texts=%v", tt.Texts())
	}
	if err := tt.Click("自动放行"); err != nil {
		t.Fatalf("select ApprovalAuto: %v", err)
	}
	tt.Frame()
	if snap := app.currentAISessionSnapshot(); snap == nil || snap.Approval != ai.ApprovalAuto {
		t.Fatalf("expected ApprovalAuto, got %+v", snap)
	}

	// 3. Typing `/` auto-opens Slash Command Palette (including /effort, /fast, and local .claude/commands/deploy.md)!
	app.ai.input = "/"
	tt.Frame()
	if app.ai.popover != "slash" {
		t.Fatalf("expected typing '/' to auto-open slash popover, got %q", app.ai.popover)
	}
	if !tt.HasText("/model") || !tt.HasText("/effort") || !tt.HasText("/fast") || !tt.HasText("/deploy") {
		t.Fatalf("expected built-in + local slash commands in palette; texts=%v", tt.Texts())
	}

	// Clicking `/plan` switches mode immediately to Plan!
	if err := tt.Click("/plan"); err != nil {
		t.Fatalf("click /plan: %v", err)
	}
	tt.Frame()
	if snap := app.currentAISessionSnapshot(); snap == nil || snap.Mode != ai.ModePlan {
		t.Fatalf("expected /plan to switch to ModePlan, got %+v", snap)
	}

	// Submitting `/model sonnet`, `/effort xhigh`, `/fast off`, `/perm bypass` directly updates session!
	app.ai.input = "/model sonnet"
	app.submitAIComposer()
	app.ai.input = "/effort xhigh"
	app.submitAIComposer()
	app.ai.input = "/fast off"
	app.submitAIComposer()
	app.ai.input = "/perm bypass"
	app.submitAIComposer()
	tt.Frame()
	if snap := app.currentAISessionSnapshot(); snap == nil || snap.Model != "sonnet" || snap.Effort != "xhigh" || ai.IsFastServiceTier(snap.ServiceTier) || snap.Approval != ai.ApprovalBypass || snap.Mode != ai.ModeAgent {
		t.Fatalf("expected model=sonnet effort=xhigh fast=off approval=bypass mode=agent, got %+v", snap)
	}

	// Submitting `/help` displays local help Markdown card in chat stream!
	app.ai.input = "/help"
	app.submitAIComposer()
	tt.Frame()
	if !tt.HasText("可用斜杠命令") {
		t.Fatalf("expected /help local Markdown note in chat stream; texts=%v", tt.Texts())
	}

	// 4. Typing `@main` auto-opens @ Context Picker, and clicking @main.go attaches chip & strips `@main`!
	app.ai.input = "看看 @main"
	tt.Frame()
	if app.ai.popover != "at" || app.ai.atQuery != "main" {
		t.Fatalf("expected typing '@main' to open at popover with query 'main', got pop=%q q=%q", app.ai.popover, app.ai.atQuery)
	}
	if err := tt.Click("@main.go"); err != nil {
		t.Fatalf("click @main.go in @ popover: %v; texts=%v", err, tt.Texts())
	}
	tt.Frame()
	if len(app.ai.attachments) == 0 || app.ai.attachments[0].Path != "main.go" {
		t.Fatalf("expected main.go attached, got %+v", app.ai.attachments)
	}
	if strings.Contains(app.ai.input, "@main") {
		t.Fatalf("expected '@main' stripped from input after pick, got %q", app.ai.input)
	}
}

func TestAISidebarStreamingToolsApprovalCheckpointAndHunkReview(t *testing.T) {
	ws := t.TempDir()
	mainPath := filepath.Join(ws, "main.go")
	diskSrc := "package main\n\nfunc value() int { return 1 }\n"
	_ = os.WriteFile(filepath.Join(ws, "go.mod"), []byte("module demo\n\ngo 1.24\n"), 0o644)
	_ = os.WriteFile(mainPath, []byte(diskSrc), 0o644)

	eng, err := engine.New(ws, "test")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Close()

	cfgPath := filepath.Join(t.TempDir(), "settings.json")
	app := NewApp(eng, "MCP", cfgPath)
	cleanupTestApp(t, app)
	app.openFileTab(mainPath)

	// User has an unsaved comment in the live buffer BEFORE the AI runs!
	tab := app.currentTab()
	userUnsaved := "package main\n\n// USER_UNSAVED_KEEP_ME\nfunc value() int { return 1 }\n"
	tab.doc.Buffer.Edit(editor.Edit{Start: 0, End: tab.doc.Buffer.Len(), Text: userUnsaved})

	fake := &fakeUIAIBackend{
		id:   "fake-ai",
		name: "Fake Direct AI",
		eng:  eng,
		brk:  app.ai.mgr.Broker(),
		path: mainPath,
	}
	app.ai.mgr.RegisterBackend(fake)
	app.ai.show = true
	sess := app.ensureActiveAISession()
	app.ai.mgr.UpdateSession(sess.ID, func(s *ai.Session) {
		s.BackendID = fake.ID()
		s.BackendKind = ai.BackendOpenAICompat
		s.Model = "fake-v1"
		s.Mode = ai.ModeAgent
		s.Approval = ai.ApprovalReview
	})

	tt := ui.NewTester(app.view, 1480, 900)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()

	// Send prompt to fake backend.
	app.ai.input = "把 value 改成 99 并跑测试"
	app.submitAIComposer()

	// Wait for Sticky Approval Card to block on go_test_run!
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if app.ai.mgr.PendingApproval(sess.ID) != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	tt.Frame()
	if !tt.HasText("等待确认 · 运行测试") {
		t.Fatalf("expected Sticky Approval Card; texts=%v", tt.Texts())
	}
	if !tt.HasText("先处理确认") {
		t.Fatalf("expected composer Send button blocked while approval pending")
	}

	// Click Allow Once on Sticky Approval Card!
	allowLabel := "允许 (" + keymap.DisplayStroke("⌘↵") + ")"
	if err := tt.Click(allowLabel); err != nil {
		t.Fatalf("click allow approval (%q): %v; texts=%v", allowLabel, err, tt.Texts())
	}
	for time.Now().Before(deadline) {
		if !app.ai.mgr.IsRunning(sess.ID) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	tt.Frame()
	tt.Frame()

	// Verify live buffer contains BOTH user's unsaved comment and AI's edit.
	if got := tab.doc.Buffer.String(); !strings.Contains(got, "return 99") || !strings.Contains(got, "USER_UNSAVED_KEEP_ME") {
		t.Fatalf("unexpected buffer after AI edit: %q", got)
	}
	// Verify Collapsible 1-Line Review Tray, token count, and Editor Inline Hunk Bar appeared!
	if !tt.HasText("1 文件待审阅") {
		t.Fatalf("expected collapsible 1-line Review Tray; texts=%v", tt.Texts())
	}
	if !tt.HasText("1.0k tok") {
		t.Fatalf("expected token count on direct API backend; texts=%v", tt.Texts())
	}
	if !tt.HasText("✓ 接受") || !tt.HasText("✕ 撤销") {
		t.Fatalf("expected inline per-hunk review controls in editor; texts=%v", tt.Texts())
	}
	if !tt.HasText("回到此处") {
		t.Fatalf("expected Pre-Turn Checkpoint Restore button on user message; texts=%v", tt.Texts())
	}

	// Click "回到此处" (Restore Checkpoint) and confirm user's unsaved edit is 100% preserved!
	if err := tt.Click("回到此处"); err != nil {
		t.Fatalf("click restore checkpoint: %v", err)
	}
	tt.Frame()
	if got := tab.doc.Buffer.String(); got != userUnsaved {
		t.Fatalf("after checkpoint restore got %q, want user's unsaved buffer %q", got, userUnsaved)
	}
}

func TestAIGodeEntriesSelectionTestsQuickFixAndSettings(t *testing.T) {
	ws := t.TempDir()
	mainPath := filepath.Join(ws, "main.go")
	_ = os.WriteFile(filepath.Join(ws, "go.mod"), []byte("module demo\n\ngo 1.24\n"), 0o644)
	_ = os.WriteFile(mainPath, []byte("package main\n\nfunc Broken() int { return 0 }\n"), 0o644)

	eng, err := engine.New(ws, "test")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Close()

	cfgPath := filepath.Join(t.TempDir(), "settings.json")
	app := NewApp(eng, "MCP", cfgPath)
	cleanupTestApp(t, app)
	app.openFileTab(mainPath)

	tt := ui.NewTester(app.view, 1480, 900)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()

	// 1. SendSelectionToAI sends active selection/line as @ chip to AI sidebar!
	selMods, selKey := testActionStroke(t, app, keymap.ActionSendSelectionToAI)
	tt.Key(selMods, selKey)
	tt.Frame()
	if !app.ai.show || len(app.ai.attachments) == 0 {
		t.Fatalf("expected %s to open AI sidebar and attach selection chip; show=%v att=%v", keymap.FormatStroke(selMods, selKey), app.ai.show, app.ai.attachments)
	}

	// 2. Failing test -> "AI 修复" button in Tests panel attaches failure context!
	app.ai.show = false
	app.ai.attachments = nil
	eng.SetLastTestReport(&gotools.TestReport{
		Failed: 1,
		Cases: []gotools.TestCaseResult{
			{Package: "demo", Name: "TestBroken", Status: "fail", Output: "main_test.go:12: want 42, got 0"},
		},
	})
	app.showBottom = true
	app.bottomTab = bottomTests
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("AI 修复") {
		t.Fatalf("expected AI 修复 button on failing test row; texts=%v", tt.Texts())
	}
	if err := tt.Click("AI 修复"); err != nil {
		t.Fatalf("click failing test AI 修复: %v", err)
	}
	tt.Frame()
	if !app.ai.show || len(app.ai.attachments) == 0 || !strings.Contains(app.ai.input, "TestBroken") {
		t.Fatalf("expected AI Fix to open AI sidebar with TestBroken context; show=%v input=%q att=%v", app.ai.show, app.ai.input, app.ai.attachments)
	}

	// 3. Quick Fix modal contains AI Quick Fix row!
	app.ai.show = false
	app.quickFixOpen = true
	app.quickFixItems = nil
	app.quickFixLoading = false
	tt.Frame()
	if err := tt.Click("使用 AI 修复当前位置代码"); err != nil {
		t.Fatalf("click quick fix AI row: %v", err)
	}
	tt.Frame()
	if !app.ai.show {
		t.Fatal("expected Quick Fix AI row to open AI sidebar")
	}

	// 4. Settings → AI & MCP page: verify all 4 independent sections & add DeepSeek preset!
	app.openSettings("mcp")
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("本机 Coding CLI（自动发现）") || !tt.HasText("Claude Code") || !tt.HasText("外部 Passenger MCP 网关（独立于内置 AI 侧栏）") {
		t.Fatalf("expected unified CLI & MCP settings sections; texts=%v", tt.Texts())
	}
	if err := tt.Click("+ DeepSeek"); err != nil {
		t.Fatalf("click DeepSeek template chip: %v", err)
	}
	tt.Frame()
	if err := tt.Click("保存预设"); err != nil {
		t.Fatalf("save DeepSeek preset: %v", err)
	}
	tt.Frame()
	if app.ai.mgr.Backend("deepseek") == nil {
		t.Fatal("expected newly saved DeepSeek preset to register live backend immediately")
	}
}

func TestAISidebarACPBackendDiscoveryAndSettings(t *testing.T) {
	ws := t.TempDir()
	_ = os.WriteFile(filepath.Join(ws, "go.mod"), []byte("module demo\n\ngo 1.24\n"), 0o644)
	_ = os.WriteFile(filepath.Join(ws, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644)

	eng, err := engine.New(ws, "test")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Close()

	cfgPath := filepath.Join(t.TempDir(), "settings.json")
	app := NewApp(eng, "MCP", cfgPath)
	cleanupTestApp(t, app)
	app.ai.show = true
	app.ai.mgr.SetDiscoveredACP([]ai.DiscoveredACP{
		{ID: "acp:antigravity", Name: "Antigravity", Binary: "agy", Path: "/usr/local/bin/agy", Args: []string{"acp", "--stdio"}, Source: "catalog", Enabled: true},
		{ID: "acp:cursor", Name: "Cursor Agent", Binary: "cursor-agent", Path: "/usr/local/bin/cursor-agent", Args: []string{"acp"}, Source: "catalog", Enabled: true},
	})

	tt := ui.NewTester(app.view, 1480, 900)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()

	// 1. Open top-right Backend Popover -> verify Claude Code, Antigravity & Cursor Agent appear in one unified CLI list!
	if err := tt.Click("Claude"); err != nil {
		t.Fatalf("click top-right Backend pill: %v; texts=%v", err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("本机 CLI（自动发现）") || !tt.HasText("Claude Code") || !tt.HasText("Antigravity") || !tt.HasText("Cursor Agent") || !tt.HasText("ACP") {
		t.Fatalf("expected unified local CLI list in backend popover; texts=%v", tt.Texts())
	}
	if err := tt.Click("Antigravity"); err != nil {
		t.Fatalf("select Antigravity ACP backend: %v", err)
	}
	tt.Frame()
	if app.cfg.AI.DefaultBackend != "acp:antigravity" {
		t.Fatalf("DefaultBackend = %q, want acp:antigravity", app.cfg.AI.DefaultBackend)
	}
	if snap := app.currentAISessionSnapshot(); snap == nil || snap.BackendKind != ai.BackendACP || snap.BackendID != "acp:antigravity" {
		t.Fatalf("expected active session switched to acp:antigravity, got %+v", snap)
	}

	// 2. Open Settings -> AI & MCP page -> verify Claude Code + ACP engines live in one unified list & Disable toggles work!
	app.openSettings("mcp")
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("本机 Coding CLI（自动发现）") || !tt.HasText("Claude Code") || !tt.HasText("Antigravity") || !tt.HasText("Cursor Agent") || !tt.HasText("测试连接") {
		t.Fatalf("expected unified local CLI list & Test Connection button in Settings; texts=%v", tt.Texts())
	}
	// First row is Claude Code: clicking Disable disables claude_cli!
	if err := tt.Click("禁用"); err != nil {
		t.Fatalf("click Disable on Claude Code row: %v; texts=%v", err, tt.Texts())
	}
	tt.Frame()
	if !app.cfg.AI.DisabledCLIs["claude_cli"] || app.ai.mgr.Backend("claude_cli") != nil {
		t.Fatalf("expected claude_cli disabled & unregistered, got disabled=%+v", app.cfg.AI.DisabledCLIs)
	}
	// Next remaining Disable button is Antigravity: clicking it disables acp:antigravity too!
	if err := tt.Click("禁用"); err != nil {
		t.Fatalf("click Disable on Antigravity row: %v; texts=%v", err, tt.Texts())
	}
	tt.Frame()
	if !app.cfg.AI.DisabledCLIs["acp:antigravity"] {
		t.Fatalf("expected acp:antigravity disabled in settings, got %+v", app.cfg.AI.DisabledCLIs)
	}
	if app.ai.mgr.Backend("acp:antigravity") != nil {
		t.Fatal("expected disabled ACP backend to be unregistered from Manager")
	}
}

func TestAISidebarImportProjectHistoryModal(t *testing.T) {
	ws := t.TempDir()
	otherWS := filepath.Join(t.TempDir(), "other-service")
	_ = os.MkdirAll(otherWS, 0o755)
	_ = os.WriteFile(filepath.Join(ws, "go.mod"), []byte("module demo\n\ngo 1.24\n"), 0o644)
	_ = os.WriteFile(filepath.Join(ws, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644)

	// Prepare fake Claude + Codex local history directories.
	claudeDir := filepath.Join(t.TempDir(), "claude-proj")
	codexHome := filepath.Join(t.TempDir(), "codex-home")
	_ = os.MkdirAll(filepath.Join(claudeDir, "-ws"), 0o755)
	_ = os.MkdirAll(filepath.Join(claudeDir, "-other"), 0o755)
	_ = os.MkdirAll(filepath.Join(codexHome, "sessions", "2026", "12", "08"), 0o755)

	uuidCur := "12345678-1234-1234-1234-1234567890ab"
	_ = os.WriteFile(filepath.Join(claudeDir, "-ws", uuidCur+".jsonl"), []byte(
		`{"type":"user","sessionId":"`+uuidCur+`","cwd":"`+filepath.ToSlash(ws)+`","timestamp":"2026-12-08T10:00:00Z","message":{"role":"user","content":"优化当前项目缓存命中率"}}`+"\n"+
			`{"type":"assistant","sessionId":"`+uuidCur+`","cwd":"`+filepath.ToSlash(ws)+`","timestamp":"2026-12-08T10:00:02Z","message":{"role":"assistant","model":"claude-sonnet-4-6","content":[{"type":"text","text":"建议增加 LRU 缓存层。"}]}}`+"\n",
	), 0o644)

	uuidOther := "abcdef12-3456-7890-abcd-ef1234567890"
	_ = os.WriteFile(filepath.Join(claudeDir, "-other", uuidOther+".jsonl"), []byte(
		`{"type":"user","sessionId":"`+uuidOther+`","cwd":"`+filepath.ToSlash(otherWS)+`","timestamp":"2026-12-07T10:00:00Z","message":{"role":"user","content":"排查其他项目 GRPC 超时"}}`+"\n",
	), 0o644)

	_ = os.WriteFile(filepath.Join(codexHome, "sessions", "2026", "12", "08", "rollout-1.jsonl"), []byte(
		`{"timestamp":"2026-12-08T11:00:00Z","type":"session_meta","payload":{"id":"codex-cur-1","cwd":"`+filepath.ToSlash(ws)+`","source":"cli"}}`+"\n"+
			`{"timestamp":"2026-12-08T11:00:01Z","type":"turn_context","payload":{"cwd":"`+filepath.ToSlash(ws)+`","model":"gpt-5.4"}}`+"\n"+
			`{"timestamp":"2026-12-08T11:00:02Z","type":"event_msg","payload":{"type":"user_message","message":"补充 Codex 集成测试"}}`+"\n"+
			`{"timestamp":"2026-12-08T11:00:03Z","type":"event_msg","payload":{"type":"agent_message","message":"已添加全部 Codex 测试。"}}`+"\n",
	), 0o644)

	eng, err := engine.New(ws, "test")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Close()

	cfgPath := filepath.Join(t.TempDir(), "settings.json")
	app := NewApp(eng, "MCP", cfgPath)
	cleanupTestApp(t, app)
	app.ai.show = true
	app.ai.importScanOpts = &ai.ScanHistoryOptions{
		ClaudeProjectsDir: claudeDir,
		CodexHomeDir:      codexHome,
	}

	tt := ui.NewTester(app.view, 1480, 900)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()

	// 1. Trigger Import modal via `/import` slash command!
	app.ai.input = "/import"
	app.submitAIComposer()
	tt.Frame()
	if !app.ai.importOpen {
		t.Fatal("expected /import to open project history import modal")
	}
	if !tt.HasText("按项目导入本机历史对话") || !tt.HasText("当前项目 (2)") || !tt.HasText("优化当前项目缓存命中率") || !tt.HasText("补充 Codex 集成测试") {
		t.Fatalf("expected both current-project Claude & Codex histories; texts=%v", tt.Texts())
	}

	// 2. Switch to "全部项目" grouped view -> verify other-service group appears!
	if err := tt.Click("全部项目 · 按项目分组 (3)"); err != nil {
		t.Fatalf("click All Projects tab: %v; texts=%v", err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("other-service") || !tt.HasText("排查其他项目 GRPC 超时") {
		t.Fatalf("expected other-service group in All Projects tab; texts=%v", tt.Texts())
	}

	// 3. Switch back to Current Project and batch-import all 2 conversations!
	if err := tt.Click("当前项目 (2)"); err != nil {
		t.Fatalf("click Current Project tab: %v", err)
	}
	tt.Frame()
	if err := tt.Click("一键导入当前项目 (2)"); err != nil {
		t.Fatalf("click batch import current project: %v; texts=%v", err, tt.Texts())
	}
	tt.Frame()
	if app.ai.importOpen {
		t.Fatal("expected import modal to close after importing and opening current-project session")
	}

	saved := app.ai.mgr.Store().List(ws, "")
	if len(saved) != 2 {
		t.Fatalf("expected 2 persisted imported sessions for current workspace, got %d (%+v)", len(saved), saved)
	}
	if !tt.HasText("建议增加 LRU 缓存层") && !tt.HasText("已添加全部 Codex 测试") {
		t.Fatalf("expected imported conversation content rendered in AI sidebar; texts=%v", tt.Texts())
	}
}
