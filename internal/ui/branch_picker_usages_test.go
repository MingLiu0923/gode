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
	"github.com/egoist/mygo/ui/editor"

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

func TestComputeAnchoredCardLayout(t *testing.T) {
	// Normal position: cleanly below anchor.BottomY & slightly left of X
	x, y, cardW, maxH := computeAnchoredCardLayout(
		popupAnchor{X: 300, TopY: 162, BottomY: 180, Valid: true},
		700, 220, 1400, 900, 38, 36,
	)
	if x != 276 || y != 186 || cardW != 700 || maxH != 812 {
		t.Fatalf("normal layout = (x=%.1f, y=%.1f, w=%.1f, maxH=%.1f), want (276, 186, 700, 812)", x, y, cardW, maxH)
	}
	// Right-edge clamp: stays inside window with 12px margin
	x, _, cardW, _ = computeAnchoredCardLayout(
		popupAnchor{X: 1360, TopY: 200, BottomY: 218, Valid: true},
		700, 220, 1400, 900, 38, 36,
	)
	if x+cardW > 1400-12 {
		t.Fatalf("right edge clipped: x=%.1f w=%.1f (winW=1400)", x, cardW)
	}
	// Bottom-edge flip cleanly ABOVE anchor.TopY (does not cover caret line!)
	_, y, _, _ = computeAnchoredCardLayout(
		popupAnchor{X: 320, TopY: 762, BottomY: 780, Valid: true},
		700, 220, 1400, 900, 38, 36,
	)
	if y != 536 {
		t.Fatalf("bottom-flipped y = %.1f, want 536 (762-6-220)", y)
	}
	// Top-edge + narrow window clamp: card shrinks to fit width and stays below titlebar inset
	x, y, cardW, maxH = computeAnchoredCardLayout(
		popupAnchor{X: 10, TopY: 20, BottomY: 38, Valid: true},
		700, 320, 560, 400, 38, 36,
	)
	if x < 12 || x+cardW > 560-12 || y < 44 || y+min(320, maxH) > 400-44 {
		t.Fatalf("narrow/short viewport clipped: x=%.1f y=%.1f w=%.1f maxH=%.1f", x, y, cardW, maxH)
	}
}

func TestUsagesModalFollowsMouseAndKeyboardFollowsCaret(t *testing.T) {
	ws := t.TempDir()
	f := filepath.Join(ws, "main.go")
	if err := os.WriteFile(f, []byte("package main\n\nconst RequestIDKey = \"rid\"\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	eng, err := engine.New(ws, "gui")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	t.Cleanup(func() { eng.Close() })

	app := NewApp(eng, "MCP", filepath.Join(t.TempDir(), "settings.json"))
	cleanupTestApp(t, app)
	app.openFileTab(f)

	tt := ui.NewTester(app.view, 1400, 900)
	tt.SetTitleBar(ui.TitleBar{Height: 38, Left: 76})
	tt.Frame()
	tt.Frame() // populate lastEditorRect from previous frame's Bounds()

	// 1. Mouse-triggered anchor follows pointer (180, 140)
	tt.Move(180, 140)
	tt.Frame()
	ptrAnc := app.capturePointerAnchor(app.currentTab().doc, 0)
	if !ptrAnc.Valid || ptrAnc.X != 180 {
		t.Fatalf("capturePointerAnchor = %+v, want X=180", ptrAnc)
	}
	app.usagesOpen = true
	app.usagesSymbol = "RequestIDKey"
	app.usagesAnchor = ptrAnc
	app.usagesItems = []engine.UsageItem{{
		Kind:     "call",
		Location: engine.LocationInfo{Path: f, RelPath: "main.go", Line: 3, Preview: `const RequestIDKey = "rid"`},
	}}
	tt.Frame()
	rect, found := tt.Find("RequestIDKey")
	if !found || rect.X > 260 || rect.Y > 240 {
		t.Fatalf("expected mouse-anchored usages modal near (180, 140), found=%v rect=%+v", found, rect)
	}

	// Clicking backdrop outside the anchored card dismisses cleanly!
	tt.ClickAt(1250, 760)
	tt.Frame()
	if app.usagesOpen {
		t.Fatal("expected clicking outside anchored usages modal to close it")
	}

	// 2. Keyboard-triggered anchor follows EDITOR CARET even when mouse is parked far away in bottom-right corner!
	tab := app.currentTab()
	tab.editor.GoTo(editor.Pos{Line: 2, Col: 6}) // line 3 (`const RequestIDKey`) near top of editor
	tt.Move(1350, 840)                           // park mouse far away at bottom-right!
	tt.Frame()

	caretAnc := app.captureCaretAnchor(tab.doc, tab.editor.Cursor())
	if !caretAnc.Valid {
		t.Fatalf("expected valid caret anchor, lastEditorRect=%+v", app.lastEditorRect)
	}
	if caretAnc.X > 900 || caretAnc.BottomY > 400 {
		t.Fatalf("expected keyboard caret anchor near top-left editor line (NOT mouse 1350,840), got %+v", caretAnc)
	}

	// 3. Even if anchored directly at bottom-right edge (1390, 880), the rendered card stays 100% inside window!
	app.usagesOpen = true
	app.usagesAnchor = popupAnchor{X: 1390, TopY: 860, BottomY: 880, Valid: true}
	app.usagesItems = make([]engine.UsageItem, 9)
	for i := range app.usagesItems {
		app.usagesItems[i] = engine.UsageItem{
			Kind:     "call",
			Location: engine.LocationInfo{Path: f, RelPath: "main.go", Line: 3, Preview: `const RequestIDKey = "rid"`},
		}
	}
	tt.Frame()
	hdrRect, ok := tt.Find("9 处用法")
	if !ok {
		t.Fatalf("expected 9 usages header; texts=%v", tt.Texts())
	}
	footerRect, ok2 := tt.Find("点击或 Enter 跳转")
	if !ok2 {
		t.Fatalf("expected footer visible; texts=%v", tt.Texts())
	}
	if hdrRect.Y < 44 || footerRect.X+footerRect.W > 1400-10 || footerRect.Y+footerRect.H > 900-36 {
		t.Fatalf("expected anchored card clamped inside viewport without clipping; hdr=%+v footer=%+v", hdrRect, footerRect)
	}
}

func TestNavChoicesModalImplementationsAndParentInterfaces(t *testing.T) {
	ws := t.TempDir()
	implFile := filepath.Join(ws, "store.go")
	testFile := filepath.Join(ws, "store_test.go")
	ifaceFile := filepath.Join(ws, "iface.go")
	_ = os.WriteFile(implFile, []byte("package demo\n\ntype SQLStore struct{}\nfunc (s *SQLStore) Save() error { return nil }\n"), 0o644)
	_ = os.WriteFile(testFile, []byte("package demo\n\ntype MockStore struct{}\nfunc (m *MockStore) Save() error { return nil }\n"), 0o644)
	_ = os.WriteFile(ifaceFile, []byte("package demo\n\ntype Saver interface {\n\tSave() error\n}\n"), 0o644)

	eng, err := engine.New(ws, "gui")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	t.Cleanup(func() { eng.Close() })

	app := NewApp(eng, "MCP", filepath.Join(t.TempDir(), "settings.json"))
	cleanupTestApp(t, app)
	app.openFileTab(ifaceFile)

	tt := ui.NewTester(app.view, 1400, 900)
	tt.Frame()
	tt.Move(220, 190)
	tt.Frame()

	// 1. Multiple implementations modal (replaces old bottom navChoicesPane!)
	anchor := app.capturePointerAnchor(app.currentTab().doc, 0)
	app.openNavChoices("Save", false, []engine.NavChoice{
		{Kind: "impl", Location: engine.LocationInfo{Path: implFile, RelPath: "store.go", Line: 4, Col: 1, Preview: "func (s *SQLStore) Save() error { return nil }"}},
		{Kind: "test", Location: engine.LocationInfo{Path: testFile, RelPath: "store_test.go", Line: 4, Col: 1, Preview: "func (m *MockStore) Save() error { return nil }"}},
		{Kind: "interface", Location: engine.LocationInfo{Path: ifaceFile, RelPath: "iface.go", Line: 4, Col: 1, Preview: "Save() error"}},
	}, anchor)
	tt.Frame()

	if !tt.HasText("3 个接口实现") || !tt.HasText("生产 1") || !tt.HasText("测试 1") || !tt.HasText("接口 1") {
		t.Fatalf("expected unified floating implementations modal with filters; texts=%v", tt.Texts())
	}
	if tt.HasText("点击跳转，Esc 关闭") {
		t.Fatal("legacy bottom navChoicesPane should be completely removed")
	}
	// Verify anchored position near (220, 190), NOT centered!
	if rect, ok := tt.Find("3 个接口实现"); !ok || rect.X > 360 || rect.Y > 280 {
		t.Fatalf("expected navChoicesModal anchored near (220, 190), got ok=%v rect=%+v", ok, rect)
	}

	// Arrow Down selects 2nd row (store_test.go) and Enter jumps & closes!
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if app.navChoicesSelIdx != 1 {
		t.Fatalf("expected Down key to select index 1, got %d", app.navChoicesSelIdx)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if app.navChoicesOpen || len(app.navChoices) != 0 {
		t.Fatal("expected Enter to jump and close navChoicesModal")
	}
	if app.activeAbs != filepath.Clean(testFile) {
		t.Fatalf("expected active tab switched to %s, got %s", testFile, app.activeAbs)
	}

	// 2. Parent Interfaces mode (IsParentQuery == true -> "2 个父级接口" + IFACE badges + Esc dismiss)
	app.openNavChoices("Save", true, []engine.NavChoice{
		{Kind: "interface", Location: engine.LocationInfo{Path: ifaceFile, RelPath: "iface.go", Line: 4, Col: 1, Preview: "Save() error"}},
		{Kind: "interface", Location: engine.LocationInfo{Path: ifaceFile, RelPath: "iface.go", Line: 3, Col: 1, Preview: "type Saver interface {"}},
	}, popupAnchor{X: 260, TopY: 200, BottomY: 220, Valid: true})
	tt.Frame()
	if !tt.HasText("2 个父级接口") || !tt.HasText("IFACE") {
		t.Fatalf("expected parent interface header and IFACE badges; texts=%v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if app.navChoicesOpen || len(app.navChoices) != 0 {
		t.Fatal("expected Esc to close parent-interface modal")
	}
}

func TestUsagesAndNavChoicesTypeFilterAndTabCycle(t *testing.T) {
	ws := t.TempDir()
	prodFile := filepath.Join(ws, "order.go")
	testFile := filepath.Join(ws, "order_test.go")
	ifaceFile := filepath.Join(ws, "iface.go")
	_ = os.WriteFile(prodFile, []byte("package demo\n\ntype OrderStore struct{}\nfunc (s *OrderStore) Save() error { return nil }\n"), 0o644)
	_ = os.WriteFile(testFile, []byte("package demo\n\ntype MockOrderStore struct{}\nfunc (m *MockOrderStore) Save() error { return nil }\n"), 0o644)
	_ = os.WriteFile(ifaceFile, []byte("package demo\n\ntype OrderSaver interface {\n\tSave() error\n}\n"), 0o644)

	eng, err := engine.New(ws, "gui")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	t.Cleanup(func() { eng.Close() })

	app := NewApp(eng, "MCP", filepath.Join(t.TempDir(), "settings.json"))
	cleanupTestApp(t, app)
	app.openFileTab(ifaceFile)

	tt := ui.NewTester(app.view, 1400, 900)
	tt.Frame()

	// 1. usagesModal: direct typing filters immediately + Tab / Shift+Tab cycles category pills!
	app.usagesOpen = true
	app.usagesSymbol = "Save"
	app.usagesFilter = "all"
	app.usagesQuery = ""
	app.usagesAnchor = popupAnchor{X: 260, TopY: 160, BottomY: 180, Valid: true}
	app.usagesItems = []engine.UsageItem{
		{Kind: "call", Location: engine.LocationInfo{Path: prodFile, RelPath: "pkg/order.go", Line: 4, Col: 1, Preview: "OrderStore.Save(ctx)"}},
		{Kind: "test", Location: engine.LocationInfo{Path: testFile, RelPath: "pkg/order_test.go", Line: 4, Col: 1, Preview: "MockOrderStore.Save(t)"}},
		{Kind: "decl", Location: engine.LocationInfo{Path: ifaceFile, RelPath: "pkg/iface.go", Line: 4, Col: 1, Preview: "Save() error"}},
	}
	tt.Frame()

	// Direct typing without clicking the input filters immediately (auto-focused)!
	tt.Type("order")
	tt.Frame()
	if app.usagesQuery != "order" {
		t.Fatalf("expected auto-focused usages filter input to capture 'order', got %q", app.usagesQuery)
	}
	if len(app.filteredUsages()) != 2 || !tt.HasText("2/3 处用法") || tt.HasText("Save() error") {
		t.Fatalf("expected keyword 'order' to filter to 2/3 usages; count=%d texts=%v", len(app.filteredUsages()), tt.Texts())
	}

	// Tab cycles category pills: all -> call -> test -> all; Shift+Tab cycles backwards!
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if app.usagesFilter != "call" || len(app.filteredUsages()) != 1 {
		t.Fatalf("after 1st Tab: filter=%q count=%d, want call/1", app.usagesFilter, len(app.filteredUsages()))
	}
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if app.usagesFilter != "test" || len(app.filteredUsages()) != 1 {
		t.Fatalf("after 2nd Tab: filter=%q count=%d, want test/1", app.usagesFilter, len(app.filteredUsages()))
	}
	tt.Key(ui.Shift, ui.KeyTab)
	tt.Frame()
	if app.usagesFilter != "call" {
		t.Fatalf("after Shift+Tab: filter=%q, want call", app.usagesFilter)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if app.usagesOpen || app.activeAbs != filepath.Clean(prodFile) {
		t.Fatalf("expected Enter to jump to %s and close usagesModal; open=%v active=%s", prodFile, app.usagesOpen, app.activeAbs)
	}

	// 2. navChoicesModal: Tab cycles all -> impl -> test -> interface -> all + direct typing filters & Enter jumps!
	app.openNavChoices("Save", false, []engine.NavChoice{
		{Kind: "impl", Location: engine.LocationInfo{Path: prodFile, RelPath: "pkg/order.go", Line: 4, Col: 1, Preview: "func (s *OrderStore) Save() error"}},
		{Kind: "test", Location: engine.LocationInfo{Path: testFile, RelPath: "pkg/order_test.go", Line: 4, Col: 1, Preview: "func (m *MockOrderStore) Save() error"}},
		{Kind: "interface", Location: engine.LocationInfo{Path: ifaceFile, RelPath: "pkg/iface.go", Line: 4, Col: 1, Preview: "Save() error"}},
	}, popupAnchor{X: 280, TopY: 180, BottomY: 200, Valid: true})
	tt.Frame()

	for _, want := range []string{"impl", "test", "interface", "all"} {
		tt.Key(0, ui.KeyTab)
		tt.Frame()
		if app.navChoicesFilter != want {
			t.Fatalf("Tab cycle got filter=%q, want %q", app.navChoicesFilter, want)
		}
	}
	tt.Type("mock")
	tt.Frame()
	if app.navChoicesQuery != "mock" || len(app.filteredNavChoices()) != 1 || !tt.HasText("1/3 个接口实现") {
		t.Fatalf("expected direct typing 'mock' to filter to 1/3; query=%q count=%d texts=%v", app.navChoicesQuery, len(app.filteredNavChoices()), tt.Texts())
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if app.navChoicesOpen || app.activeAbs != filepath.Clean(testFile) {
		t.Fatalf("expected Enter after typing 'mock' to jump to %s and close; open=%v active=%s", testFile, app.navChoicesOpen, app.activeAbs)
	}
}
