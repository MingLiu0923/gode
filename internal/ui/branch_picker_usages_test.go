package ui

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"gode/internal/config"
	"gode/internal/engine"
	"gode/internal/git"
)

func runGitForUI(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Tester",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Tester",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
}

func TestBranchPickerTreeSelectsWithoutCheckoutAndOpensActions(t *testing.T) {
	ws := t.TempDir()
	runGitForUI(t, ws, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(ws, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForUI(t, ws, "add", "main.go")
	runGitForUI(t, ws, "commit", "-m", "init")

	// Create a long branch name and a slash-grouped branch matching real repos.
	longName := "YAAS-22907-YAAS-24261-merge-transfer-events"
	runGitForUI(t, ws, "branch", longName)
	runGitForUI(t, ws, "checkout", "-b", "YAAS-6205/employees_expand")
	if err := os.WriteFile(filepath.Join(ws, "expand.go"), []byte("package main\n\nfunc expand() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForUI(t, ws, "add", "expand.go")
	runGitForUI(t, ws, "commit", "-m", "add expand")
	runGitForUI(t, ws, "checkout", "main")

	eng, err := engine.New(ws, "gui")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	t.Cleanup(func() { eng.Close() })

	app := NewApp(eng, "MCP", filepath.Join(t.TempDir(), "settings.json"))
	cleanupTestApp(t, app)
	app.openFileTab(filepath.Join(ws, "main.go"))

	tt := ui.NewTester(app.view, 1360, 860)
	tt.Frame()

	app.openBranchPickerModal()
	tt.Frame()

	// Prefix folder YAAS-6205 and leaf employees_expand should be grouped in the tree.
	if !tt.HasText("YAAS-6205") || !tt.HasText("employees_expand") {
		t.Fatalf("expected prefix-grouped branch tree YAAS-6205 / employees_expand in branch picker")
	}

	// Clicking a branch MUST NOT directly switch branches — it opens the right-hand IDEA action pane.
	if err := tt.Click("employees_expand"); err != nil {
		t.Fatalf("click employees_expand: %v", err)
	}
	tt.Frame()
	if app.gitStatus.Branch != "main" {
		t.Fatalf("clicking a branch must not checkout directly; active branch became %q", app.gitStatus.Branch)
	}
	if app.branchPickerSelected != "YAAS-6205/employees_expand" {
		t.Fatalf("expected branchPickerSelected=YAAS-6205/employees_expand, got %q", app.branchPickerSelected)
	}
	for _, wantAction := range []string{"检出分支 (Checkout)", "重命名分支...", "与 'main' 对比差异", "删除本地分支 (Delete)"} {
		if !tt.HasText(wantAction) {
			t.Fatalf("expected IDEA branch action %q in action pane", wantAction)
		}
	}

	// Compare with Current opens a read-only diffTabCompareRefs tab showing expand.go.
	app.compareBranchWithCurrent("YAAS-6205/employees_expand")
	tt.Frame()
	if app.page != 1 || !strings.HasPrefix(app.activeDiffKey, "diff:cmpref:") {
		t.Fatalf("expected compare diff tab active, page=%d activeDiffKey=%q", app.page, app.activeDiffKey)
	}
	var foundExpand bool
	for _, dt := range app.diffTabs {
		if dt.Key == app.activeDiffKey {
			for _, f := range dt.MultiFiles {
				if f.RelPath == "expand.go" {
					foundExpand = true
				}
			}
		}
	}
	if !foundExpand {
		t.Fatalf("expected expand.go in branch compare diff tab")
	}

	// Global Rename Branch modal opens cleanly even when bottom Git Log is closed.
	app.showBottom = false
	app.openRenameBranchModal(longName)
	tt.Frame()
	if !tt.HasText("重命名分支") || !tt.HasText("原分支名: "+longName) {
		t.Fatalf("expected global Rename Branch modal to render cleanly")
	}
	app.branchRenameOpen = false
	tt.Frame()
}

func TestUsagesModalLongSnippetsRenderSingleLineCleanly(t *testing.T) {
	if got := normalizeSingleLineSnippet("\tcontroller.ResponseJSON(c,\n\t\tresponse.OrderDetailResponseFrom(a, b))\n"); got != "controller.ResponseJSON(c, response.OrderDetailResponseFrom(a, b))" {
		t.Fatalf("normalizeSingleLineSnippet unexpected result: %q", got)
	}
	if got := trimSnippetPrefix("veryLongPrefixExpressionBeforeSymbolCall.", 12); !strings.HasPrefix(got, "…") || len([]rune(got)) != 13 {
		t.Fatalf("trimSnippetPrefix unexpected result: %q", got)
	}

	ws := t.TempDir()
	f := filepath.Join(ws, "order.go")
	if err := os.WriteFile(f, []byte("package v3\n\nfunc OrderDetailResponseFrom() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	eng, err := engine.New(ws, "gui")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	t.Cleanup(func() { eng.Close() })

	app := NewApp(eng, "MCP", filepath.Join(t.TempDir(), "settings.json"))
	cleanupTestApp(t, app)
	app.usagesOpen = true
	app.usagesSymbol = "OrderDetailResponseFrom"
	app.usagesItems = []engine.UsageItem{
		{
			Kind: "call",
			Location: engine.LocationInfo{
				Path:    f,
				RelPath: "pkg/controller/v3/order.go",
				Line:    195,
				Preview: "\tcontroller.ResponseJSON(c, response.OrderDetailResponseFrom(orderDetail, refunds, depositNo, extraArg))",
			},
		},
		{
			Kind: "test",
			Location: engine.LocationInfo{
				Path:    f,
				RelPath: "pkg/controller/v3/order_test.go",
				Line:    102,
				Preview: "if got := OrderDetailResponseFrom(tt.args.order, tt.args.onlineOrderRefunds, \"\"); !reflect.DeepEqual(got, tt.want) {",
			},
		},
		{
			Kind: "decl",
			Location: engine.LocationInfo{
				Path:    f,
				RelPath: "pkg/controller/v3/order.go",
				Line:    211,
				Preview: "func OrderDetailResponseFrom(order *model.Order, refunds []model.OnlineOrderRefund, depositNo string)",
			},
		},
	}

	tt := ui.NewTester(app.view, 1280, 820)
	tt.Frame()
	if !tt.HasText("OrderDetailResponseFrom") || !tt.HasText("3 处用法") {
		t.Fatalf("expected usages modal header and symbol to render")
	}
	// Navigate down and toggle test filter
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if app.usagesSelIdx != 1 {
		t.Fatalf("expected Down key to advance usagesSelIdx to 1, got %d", app.usagesSelIdx)
	}
	app.usagesFilter = "test"
	tt.Frame()
	if !tt.HasText("order_test.go") {
		t.Fatalf("expected filtered test usage row")
	}
}

func TestIdeaMergeDialogLongLinesCollapseNavigationAndInlineEdit(t *testing.T) {
	ws := t.TempDir()
	runGitForUI(t, ws, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(ws, "init.go"), []byte("package worker\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForUI(t, ws, "add", "init.go")
	runGitForUI(t, ws, "commit", "-m", "init")

	eng, err := engine.New(ws, "gui")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	t.Cleanup(func() { eng.Close() })

	app := NewApp(eng, "MCP", filepath.Join(t.TempDir(), "settings.json"))
	cleanupTestApp(t, app)

	ctxLines := make([]string, 20)
	for i := range ctxLines {
		ctxLines[i] = "\tofflinePaymentWebhookMonitorHandler handler.OfflinePaymentWebhookMonitorHandler"
	}
	mf := &git.MergeFile{
		RelPath:     "cmd/worker/init.go",
		OursLabel:   "PB-staging-01",
		TheirsLabel: "YAAS-22907-YAAS-24261-merge-transfer-events",
		Hunks: []git.MergeHunk{
			{
				Kind:        "conflict",
				CtxBefore:   ctxLines,
				Left:        []string{"\tfailTimeCardPhotoUploadHandler handler.FailTimeCardPhotoUploadHandler"},
				Right:       []string{"\tdeactivateTextPaymentLinkHandler handler.DeactivateTextPaymentLinkHandler", "\tsettleTextPaymentSessionHandler handler.SettleTextPaymentSessionHandler"},
				LeftState:   git.SidePending,
				RightState:  git.SidePending,
				ResultLines: nil,
			},
			{
				Kind:        "left_add",
				CtxBefore:   []string{"\ta := 1", "\tb := 2"},
				Left:        []string{"\tc := 3"},
				LeftState:   git.SidePending,
				RightState:  git.SideNone,
				ResultLines: nil,
			},
		},
		CtxAfter: []string{"}"},
	}

	app.ideaMergeOpen = true
	app.ideaMergeRelPath = mf.RelPath
	app.ideaMergeFile = mf
	app.ideaMergeInitial = cloneMergeHunks(mf.Hunks)

	st := app.ideaMergeState()
	plan := buildMergeLayoutPlan(mf, st, 23, 7.5)
	if len(plan.ctxBefore[0].folded) == 0 {
		t.Fatalf("expected 20 unchanged context lines to fold by default")
	}
	if plan.lMinW <= 450 {
		t.Fatalf("expected horizontal min width > 450 for long Go lines, got %.1f", plan.lMinW)
	}

	tt := ui.NewTester(app.view, 1400, 860)
	tt.Frame()
	if !tt.HasText("1 处冲突 · 1 处非冲突变更") {
		t.Fatalf("expected merge header conflict/simple counts")
	}
	if !tt.HasText("冲突 1/1") {
		t.Fatalf("expected conflict navigation counter 冲突 1/1")
	}
	if !tt.HasText("↕ 展开") {
		t.Fatalf("expected collapsed unchanged-lines bar")
	}

	// Sequential accept both sides on the conflict + verify inline edit mode toggles cleanly.
	app.ideaMergeApplySide(0, "left", "accept")
	app.ideaMergeApplySide(0, "right", "accept")
	tt.Frame()
	if len(mf.Hunks[0].ResultLines) != 3 {
		t.Fatalf("expected 3 combined result lines, got %d", len(mf.Hunks[0].ResultLines))
	}
	st.editHunk = 0
	st.editLine = 0
	tt.Frame()
	st.editHunk = -1
	st.editLine = -1
	tt.Frame()
}

func TestGitOpProgressIndicatorAndCompletionToast(t *testing.T) {
	ws := t.TempDir()
	runGitForUI(t, ws, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(ws, "a.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForUI(t, ws, "add", "a.go")
	runGitForUI(t, ws, "commit", "-m", "init")

	eng, err := engine.New(ws, "gui")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	t.Cleanup(func() { eng.Close() })

	app := NewApp(eng, "MCP", filepath.Join(t.TempDir(), "settings.json"))
	cleanupTestApp(t, app)
	app.showSidebar = true
	app.sidebarTab = 2

	// While an op is in flight, both Status Bar and Git Sidebar render the live progress indicator.
	opID := app.beginGitOp("Git Pull")
	tt := ui.NewTester(app.view, 1360, 860)
	tt.Frame()
	if !tt.HasText("Git Pull...") {
		t.Fatalf("expected live progress indicator 'Git Pull...' in UI while Git op is active")
	}
	app.endGitOp(opID)
	tt.Frame()
	if tt.HasText("Git Pull...") {
		t.Fatalf("expected progress indicator to clear after Git op ends")
	}

	// Completing a Git op emits a success toast; failing emits an error toast.
	app.pendingToasts = nil
	app.runGitOp("Git Fetch", func(context.Context) error { return nil })
	if len(app.pendingToasts) == 0 || app.pendingToasts[len(app.pendingToasts)-1].Type != "success" {
		t.Fatalf("expected success toast after runGitOp succeeds, got %+v", app.pendingToasts)
	}
	app.pendingToasts = nil
	app.runGitOp("Git Push", func(context.Context) error { return errors.New("rejected") })
	if len(app.pendingToasts) == 0 || app.pendingToasts[len(app.pendingToasts)-1].Type != "error" {
		t.Fatalf("expected error toast after runGitOp fails, got %+v", app.pendingToasts)
	}
}

func TestGitAutoFetchDefaultsSilentRefreshAndSettingsUI(t *testing.T) {
	// 1. Default settings enable Git auto-fetch every 3 minutes (180s).
	def := config.Default()
	if !def.GitAutoFetch || def.EffectiveGitAutoFetchIntervalSec() != 180 {
		t.Fatalf("expected default GitAutoFetch=true and interval=180s, got %v / %ds", def.GitAutoFetch, def.EffectiveGitAutoFetchIntervalSec())
	}

	// 2. Real bare remote + clone: silent auto-fetch picks up remote commits & updates Behind count with ZERO toasts.
	tmp := t.TempDir()
	bare := filepath.Join(tmp, "origin.git")
	seed := filepath.Join(tmp, "seed")
	work := filepath.Join(tmp, "work")

	runGitForUI(t, tmp, "init", "--bare", bare)
	runGitForUI(t, tmp, "clone", bare, seed)
	runGitForUI(t, seed, "checkout", "-b", "main")
	if err := os.WriteFile(filepath.Join(seed, "a.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForUI(t, seed, "add", "a.txt")
	runGitForUI(t, seed, "commit", "-m", "v1")
	runGitForUI(t, seed, "push", "-u", "origin", "main")
	runGitForUI(t, tmp, "clone", "-b", "main", bare, work)

	// Advance remote with a new commit + a new remote branch.
	if err := os.WriteFile(filepath.Join(seed, "a.txt"), []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForUI(t, seed, "add", "a.txt")
	runGitForUI(t, seed, "commit", "-m", "v2")
	runGitForUI(t, seed, "push", "origin", "main")
	runGitForUI(t, seed, "checkout", "-b", "feat/remote-auto")
	runGitForUI(t, seed, "push", "-u", "origin", "feat/remote-auto")

	eng, err := engine.New(work, "gui")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	t.Cleanup(func() { eng.Close() })

	cfgPath := filepath.Join(t.TempDir(), "settings.json")
	app := NewApp(eng, "MCP", cfgPath)
	cleanupTestApp(t, app)
	app.refreshGit()
	if app.gitStatus.Behind != 0 {
		t.Fatalf("expected Behind=0 before fetch, got %d", app.gitStatus.Behind)
	}

	app.pendingToasts = nil
	fetched, err := app.runSilentAutoFetchOnce()
	if err != nil || !fetched {
		t.Fatalf("runSilentAutoFetchOnce failed: fetched=%v err=%v", fetched, err)
	}
	if len(app.pendingToasts) != 0 {
		t.Fatalf("silent auto-fetch must NOT emit any toast, got %+v", app.pendingToasts)
	}
	if app.gitStatus.Behind != 1 {
		t.Fatalf("expected Behind=1 after silent auto-fetch, got %d", app.gitStatus.Behind)
	}
	foundRemote := false
	for _, rb := range app.gitRemoteBranches {
		if rb.Name == "origin/feat/remote-auto" {
			foundRemote = true
		}
	}
	if !foundRemote {
		t.Fatalf("expected origin/feat/remote-auto in gitRemoteBranches after silent auto-fetch: %+v", app.gitRemoteBranches)
	}

	// 3. Settings -> Git page renders Auto-Fetch switch & interval controls, and changes persist.
	app.openSettings("git")
	tt := ui.NewTester(app.view, 1280, 820)
	tt.Frame()
	if !tt.HasText("后台定时自动 Fetch") || !tt.HasText("3 分钟") || !tt.HasText("5 分钟") {
		t.Fatalf("expected Git Auto-Fetch switch and interval options in Settings -> Git")
	}
	if err := tt.Click("5 分钟"); err != nil {
		t.Fatalf("click 5 分钟: %v", err)
	}
	tt.Frame()
	if app.cfg.GitAutoFetchIntervalSec != 300 {
		t.Fatalf("expected interval updated to 300s, got %d", app.cfg.GitAutoFetchIntervalSec)
	}
	reloaded := config.Load(cfgPath)
	if !reloaded.GitAutoFetch || reloaded.GitAutoFetchIntervalSec != 300 {
		t.Fatalf("expected persisted GitAutoFetch=true/300s, got %v/%ds", reloaded.GitAutoFetch, reloaded.GitAutoFetchIntervalSec)
	}

	// 4. Repo with NO remote configured returns fetched=false, err=nil silently (zero toasts).
	noRemoteDir := t.TempDir()
	runGitForUI(t, noRemoteDir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(noRemoteDir, "local.txt"), []byte("only local\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForUI(t, noRemoteDir, "add", "local.txt")
	runGitForUI(t, noRemoteDir, "commit", "-m", "local init")
	app.setActiveGitRoot(noRemoteDir)
	app.pendingToasts = nil
	fetched, err = app.runSilentAutoFetchOnce()
	if fetched || err != nil {
		t.Fatalf("expected no-remote repo to skip fetch cleanly, got fetched=%v err=%v", fetched, err)
	}
	if len(app.pendingToasts) != 0 {
		t.Fatalf("expected 0 toasts for no-remote repo, got %+v", app.pendingToasts)
	}

	// 5. Offline / unreachable remote fails silently without toasts, statusMsg noise, or active op spinner.
	runGitForUI(t, noRemoteDir, "remote", "add", "origin", filepath.Join(tmp, "does-not-exist.git"))
	app.statusMsg = "keep-clean"
	app.pendingToasts = nil
	fetched, err = app.runSilentAutoFetchOnce()
	if !fetched || err == nil {
		t.Fatalf("expected unreachable remote to return (true, err), got (%v, %v)", fetched, err)
	}
	if len(app.pendingToasts) != 0 {
		t.Fatalf("offline auto-fetch must NOT emit toasts, got %+v", app.pendingToasts)
	}
	if app.statusMsg != "keep-clean" {
		t.Fatalf("offline auto-fetch must NOT overwrite statusMsg, got %q", app.statusMsg)
	}
	if len(app.activeGitOps()) != 0 {
		t.Fatalf("offline auto-fetch must NOT leave activeGitOps, got %+v", app.activeGitOps())
	}

	// 6. Switching repo cancels any in-flight auto-fetch context and bumps generation cleanly.
	canceled := false
	gitAutoFetchMu.Lock()
	gitAutoFetchStates[app] = &gitAutoFetchState{
		gen:     42,
		running: true,
		cancel:  func() { canceled = true },
	}
	gitAutoFetchMu.Unlock()
	app.setActiveGitRoot(work)
	if !canceled {
		t.Fatalf("expected setActiveGitRoot to cancel prior repo's in-flight auto-fetch")
	}
	gitAutoFetchMu.Lock()
	gotGen := gitAutoFetchStates[app].gen
	gotRunning := gitAutoFetchStates[app].running
	gitAutoFetchMu.Unlock()
	if gotGen <= 42 || gotRunning {
		t.Fatalf("expected generation bumped (>42) and running=false after repo switch, got gen=%d running=%v", gotGen, gotRunning)
	}
}

func TestDiffViewLongLinesHorizontalScrollSplitAndInline(t *testing.T) {
	ws := t.TempDir()
	eng, err := engine.New(ws, "gui")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	t.Cleanup(func() { eng.Close() })

	app := NewApp(eng, "MCP", filepath.Join(t.TempDir(), "settings.json"))
	cleanupTestApp(t, app)

	longLeft := "// resetStreamDspUnbound 处理某个渠道在 Stream 侧被解绑/删除：门店下的绑定信息失效且需要及时清理本地状态"
	longRight := "func (svc *StreamSvcImpl) markStreamDspPollingExpired(ctx context.Context, restaurantID int64, record *model.StreamDspRecord) (*model.StreamDspRecord, error) {"

	res := &git.FileDiffResult{
		RelPath: "pkg/service/stream.go",
		Added:   2,
		Deleted: 1,
		Hunks: []git.DiffHunk{
			{
				Header:   "@@ -492,3 +492,4 @@",
				OldStart: 493,
				OldCount: 1,
				NewStart: 492,
				NewCount: 2,
				Kind:     "mod",
				CtxBefore: []git.DiffLine{
					{Num: 491, Text: "}"},
				},
				LeftLines: []git.DiffLine{
					{Num: 493, Text: longLeft},
				},
				RightLines: []git.DiffLine{
					{Num: 492, Text: "// markStreamDspPollingExpired 处理 Stream 侧仍在激活中、但本地轮询已经超时的状态回滚逻辑"},
					{Num: 493, Text: longRight},
				},
				CtxAfter: []git.DiffLine{
					{Num: 494, Text: "\treturn record, nil"},
				},
			},
		},
	}

	dt := &diffTab{
		Key:           "file:pkg/service/stream.go",
		Kind:          diffTabFile,
		Title:         "stream.go",
		RelPath:       res.RelPath,
		Result:        res,
		ExpandedGaps:  make(map[string]bool),
		SelectedLines: map[string]map[int]bool{"0": {0: true}},
	}
	app.diffTabs = []*diffTab{dt}
	app.activeDiffKey = dt.Key
	app.page = 0

	plans, _, _ := app.planFileDiffLayout(dt, res, false, false)
	leftW, rightW := estimateDiffPaneWidths(res, plans, 8.0)
	if leftW < 650 {
		t.Fatalf("expected generous horizontal width for long CJK left line, got %.1f", leftW)
	}
	if rightW < 900 {
		t.Fatalf("expected generous horizontal width for long Go signature right line, got %.1f", rightW)
	}
	inlineW := estimateHunkInlineWidth(res.Hunks[0], 8.0)
	if inlineW < 900 {
		t.Fatalf("expected generous inline horizontal width for long Go signature, got %.1f", inlineW)
	}

	// Render Split view (with and without GutterBlame + active line selection bar) and Inline view.
	tt := ui.NewTester(app.view, 1280, 820)
	app.diffLayout = 0
	app.cfg.GutterBlame = false
	tt.Frame()
	tt.Frame() // second frame exercises Bounds().W stabilization

	app.cfg.GutterBlame = true
	tt.Frame()

	app.diffLayout = 1
	tt.Frame()
	tt.Frame()
}
