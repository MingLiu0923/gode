package ui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"gode/internal/ai"
)

func chatCodeBlock(t *testing.T, app *App, lang, code string) *ui.Tester {
	t.Helper()
	t.Cleanup(app.closeAllTerminals)
	sess := app.ensureActiveAISession()
	sess.Messages = []ai.Message{
		{ID: "question", Role: "user", Text: "Example", Done: true},
		{ID: "reply", Role: "assistant", Done: true, Blocks: []ai.ContentBlock{
			{Type: "text", Text: "```" + lang + "\n" + code + "\n```\n"},
		}},
	}
	tt := ui.NewTester(app.view, 1440, 900)
	tt.Frame()
	return tt
}

func TestChatShellBlockRequiresConfirmation(t *testing.T) {
	const code = "git status\ngit branch --show-current"
	for _, lang := range []string{"bash", "ShELL", "sh"} {
		t.Run(lang, func(t *testing.T) {
			app := chatTestApp(t)
			path := filepath.Join(app.eng.RootDir(), "notes.md")
			const original = "# Keep this document\n"
			if err := os.WriteFile(path, []byte(original), 0600); err != nil {
				t.Fatal(err)
			}
			app.openFileTab(path)
			tt := chatCodeBlock(t, app, lang, code)
			if _, ok := tt.Find("应用"); ok || !tt.HasText("在终端运行") {
				t.Fatal("shell block should only offer copy and terminal execution")
			}
			chatClick(t, tt, "复制")
			if tt.Clipboard() != code+"\n" {
				t.Fatalf("copied %q", tt.Clipboard())
			}
			for _, dismiss := range []string{"取消", "escape", "outside"} {
				chatClick(t, tt, "在终端运行")
				// The original code block is still visible behind the preview.
				previews := strings.Count(strings.Join(tt.Texts(), "\n"), code)
				if !app.hasBlockingModal() || !tt.HasText("确认运行") || !tt.HasText(app.eng.RootDir()) || previews != 2 {
					t.Fatalf("missing confirmation, directory or full command: %v", tt.Texts())
				}
				if len(app.termSessions) != 0 {
					t.Fatal("terminal started before confirmation")
				}
				switch dismiss {
				case "取消":
					chatClick(t, tt, dismiss)
				case "escape":
					tt.Key(0, ui.KeyEscape)
				case "outside":
					tt.ClickAt(10, 300)
				}
				tt.Frame()
				if app.hasBlockingModal() || len(app.termSessions) != 0 {
					t.Fatalf("dismiss by %s kept the dialog open or launched a terminal", dismiss)
				}
			}
			if got := app.currentTab().doc.Buffer.String(); got != original || app.eng.IsAgentEdited(path) {
				t.Fatalf("shell block changed the editor: %q", got)
			}
		})
	}
}

func TestChatTerminalEmptyBlockCannotLaunchShell(t *testing.T) {
	app := chatTestApp(t)
	tt := chatCodeBlock(t, app, "shell", "  ")
	chatClick(t, tt, "在终端运行")
	if !tt.HasText("没有可运行的命令") || app.hasBlockingModal() || len(app.termSessions) != 0 {
		t.Fatal("empty commands must not start an interactive shell")
	}
}

func TestChatConfirmRunsInActiveRoot(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is not installed")
	}
	// Resolve the native library before chatTestApp isolates HOME.
	if err := terminal.Load(); err != nil {
		t.Skipf("terminal unavailable: %v", err)
	}
	app := chatTestApp(t)
	app.cfg.DefaultShell = "/bin/sh"
	root := writeWorkspace(t, map[string]string{"notes.md": "# notes\n"})
	if _, _, err := app.eng.AddWorkspaceRoot(root); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "notes.md")
	app.openFileTab(path)
	const script = "words=(first second)\nprintf '%s' \"${words[0]}\" > result.txt\nprintf '%s' \"${words[1]}\" >> result.txt"
	tt := chatCodeBlock(t, app, "bash", script)
	chatClick(t, tt, "在终端运行")
	if !tt.HasText(root) || len(app.termSessions) != 0 {
		t.Fatal("wrong workspace or command already started")
	}
	chatClick(t, tt, "确认运行")
	if app.hasBlockingModal() || len(app.termSessions) != 1 || !app.showBottom || app.bottomTab != bottomTerminal {
		t.Fatal("confirm should open exactly one terminal")
	}
	if app.eng.IsAgentEdited(path) || app.currentTab().doc.Buffer.String() != "# notes\n" {
		t.Fatal("running a command also edited the active document")
	}
	sess := app.termSessions[0]
	if sess.term == nil {
		t.Fatal(sess.err)
	}
	select {
	case <-sess.term.Done():
	case <-time.After(5 * time.Second):
		t.Fatalf("Bash script did not finish: %s", sess.term.Text())
	}
	got, err := os.ReadFile(filepath.Join(root, "result.txt"))
	if err != nil || string(got) != "firstsecond" || sess.term.ExitCode() != 0 {
		t.Fatalf("command result %q, err=%v, terminal=%q", got, err, sess.term.Text())
	}
	tt.Frame()
	chatClick(t, tt, "关闭终端 "+sess.name)
	if len(app.termSessions) != 0 || app.showBottom {
		t.Fatal("closing the only script tab should dismiss the panel without starting a new shell")
	}
}

func TestChatSourceBlockStillAppliesToEditor(t *testing.T) {
	app := chatTestApp(t)
	path := filepath.Join(app.eng.RootDir(), "example.go")
	if err := os.WriteFile(path, []byte("package original\n"), 0600); err != nil {
		t.Fatal(err)
	}
	app.openFileTab(path)
	tt := chatCodeBlock(t, app, "go", "package updated")
	chatClick(t, tt, "预览改动")
	if !app.hasBlockingModal() || !tt.HasText("example.go") || app.currentTab().doc.Buffer.String() != "package original\n" || app.eng.IsAgentEdited(path) {
		t.Fatal("code block wrote to the editor before confirmation")
	}
	chatClick(t, tt, "替换整个文件")
	chatClick(t, tt, "确认替换整个文件")
	if got := app.currentTab().doc.Buffer.String(); got != "package updated\n" || !app.eng.IsAgentEdited(path) || len(app.termSessions) != 0 {
		t.Fatalf("source block lost its edit/review behavior: %q", got)
	}
}

func TestChatShellBlockPreviewDoesNotOfferRun(t *testing.T) {
	app := chatTestApp(t)
	for _, scheduled := range []bool{false, true} {
		tt := ui.NewTester(func(c *ui.Context) {
			opts := app.ensureAIMarkdownOptions(c, app.activePalette(c))
			if scheduled {
				app.ai.popover = "schedules"
				markdown.View(c, "```bash\necho test\n```", opts)
			} else {
				markdown.Stream(c, "```bash\necho test", opts)
			}
		}, 380, 240)
		tt.Frame()
		if !tt.HasText("复制") || tt.HasText("在终端运行") || tt.HasText("应用") {
			t.Fatalf("scheduled=%v, unexpected actions: %v", scheduled, strings.Join(tt.Texts(), " "))
		}
	}
}

func TestChatPlainBlocksAreCopyOnly(t *testing.T) {
	const text = "[YAAS-23497] reset disconnecting DSP record without binding IDs on sync"
	for _, lang := range []string{"", "text", "plaintext", "txt", "code", "unknown-language", "console", "log", "output", "markdown"} {
		t.Run("lang-"+lang, func(t *testing.T) {
			a := chatTestApp(t)
			file := filepath.Join(a.eng.RootDir(), "stream.go")
			if err := os.WriteFile(file, []byte("package service\n"), 0600); err != nil {
				t.Fatal(err)
			}
			a.openFileTab(file)
			tt := chatCodeBlock(t, a, lang, text)
			for _, l := range []string{"应用", "预览改动", "在终端运行", "查看差异", "填入提交说明"} {
				if tt.HasText(l) {
					t.Fatalf("unsafe %q for %q", l, lang)
				}
			}
			chatClick(t, tt, "复制")
			if tt.Clipboard() != text+"\n" || a.currentTab().doc.Buffer.String() != "package service\n" || a.eng.IsAgentEdited(file) || a.gitCommitMsg != "" {
				t.Fatal("copy caused side effects")
			}
		})
	}
}

func TestChatPreviewSelectionCancelAndStale(t *testing.T) {
	a := chatTestApp(t)
	path := filepath.Join(a.eng.RootDir(), "sample.go")
	if err := os.WriteFile(path, []byte("abc def\n"), 0600); err != nil {
		t.Fatal(err)
	}
	a.openFileTab(path)
	tab := a.currentTab()
	tab.editor.Select(4, 7)
	tt := chatCodeBlock(t, a, "go", "update")
	chatClick(t, tt, "预览改动")
	if !tt.HasText("def") || !tt.HasText("update") || !tt.HasText("确认替换选区") {
		t.Fatalf("no before and after: %v", tt.Texts())
	}
	chatClick(t, tt, "取消")
	if a.eng.IsAgentEdited(path) || tab.doc.Buffer.String() != "abc def\n" {
		t.Fatal("cancel mutated buffer")
	}
	chatClick(t, tt, "预览改动")
	tab.doc.Buffer.Reset("other work\n")
	chatClick(t, tt, "确认替换选区")
	if a.eng.IsAgentEdited(path) || tab.doc.Buffer.String() != "other work\n" {
		t.Fatal("stale preview replaced the new document")
	}
	tab.editor.Select(0, 5)
	tt.Frame()
	chatClick(t, tt, "预览改动")
	chatClick(t, tt, "确认替换选区")
	if tab.doc.Buffer.String() != "update work\n" || len(a.eng.AgentEditedReviewsForSession(a.ai.activeID)) != 1 {
		t.Fatalf("selection edit = %q", tab.doc.Buffer.String())
	}
	if d, _ := os.ReadFile(path); string(d) != "abc def\n" {
		t.Fatal("preview saved to disk")
	}
}

func TestChatGitCommitDraftTargetsPinnedRepo(t *testing.T) {
	a, left, right := workspacePair(t)
	a.ai.show = true
	a.ai.width = 424
	a.chooseGitRoot(right)
	a.gitCommitMsg = "previous draft"
	const msg = "[YAAS-23497] handle missing binding IDs"
	tt := chatCodeBlock(t, a, "gitcommit", msg)
	chatClick(t, tt, "填入提交说明")
	if !tt.HasText("dashboard") || a.gitCommitMsg != "previous draft" || !tt.HasText("previous draft") {
		t.Fatal("draft was replaced before target confirmation")
	}
	chatClick(t, tt, "取消")
	if a.gitCommitMsg != "previous draft" {
		t.Fatal("cancel lost draft")
	}
	chatClick(t, tt, "填入提交说明")
	chatClick(t, tt, "替换草稿")
	if a.gitCommitMsg != msg || a.sidebarTab != sidebarGit || a.currentTab().doc.Buffer.String() != "sample project\n" || a.eng.PendingReviewCount() != 0 || len(a.termSessions) != 0 {
		t.Fatal("commit block affected more than the Git composer")
	}
	a.chooseGitRoot(left)
	if a.gitCommitMsg != "" {
		t.Fatal("cross-repository commit message")
	}
}

func TestChatPatchPreviewAndApply(t *testing.T) {
	a := chatTestApp(t)
	file := filepath.Join(a.eng.RootDir(), "lib.go")
	if err := os.WriteFile(file, []byte("one\ntwo\nthree\n"), 0600); err != nil {
		t.Fatal(err)
	}
	a.openFileTab(file)
	const patch = "diff --git a/lib.go b/lib.go\n--- a/lib.go\n+++ b/lib.go\n@@ -1,3 +1,3 @@\n one\n-two\n+new\n three"
	tt := chatCodeBlock(t, a, "diff", patch)
	chatClick(t, tt, "查看差异")
	if !tt.HasText("应用补丁") || a.eng.PendingReviewCount() != 0 || !tt.HasText("lib.go") {
		t.Fatal("missing patch preview")
	}
	chatClick(t, tt, "应用补丁")
	if got := a.currentTab().doc.Buffer.String(); got != "one\nnew\nthree\n" || !a.eng.IsAgentEdited(file) {
		t.Fatalf("patch output %q", got)
	}
	if got, _ := os.ReadFile(file); string(got) != "one\ntwo\nthree\n" {
		t.Fatal("patch changed disk")
	}
}

func TestChatPreviewTracksFocusedPaneAndConversation(t *testing.T) {
	a, left, right := workspacePair(t)
	a.ai.show = true
	s := a.ensureActiveAISession()
	mainPath, splitPath := filepath.Join(left, "harbor.txt"), filepath.Join(right, "dashboard.txt")
	a.openFileTab(mainPath)
	a.openInSplit(splitPath)
	a.setEditingSplit(true)
	a.splitEditor.Select(0, 6)
	a.applyMarkdownCodeToActiveEditor("updated\n")
	p := a.ai.blockPreview
	if p == nil || p.edits[0].path != splitPath || p.edits[0].text != "updated" {
		t.Fatal("preview did not target the active split selection")
	}
	a.setEditingSplit(false)
	a.confirmChatBlock(p)
	if a.eng.PendingReviewCount() != 0 {
		t.Fatal("confirmed after changing editor")
	}
	a.setEditingSplit(true)
	a.applyMarkdownCodeToActiveEditor("updated\n")
	p = a.ai.blockPreview
	a.newAIDraftSession()
	a.confirmChatBlock(p)
	if a.eng.PendingReviewCount() != 0 || a.ai.blockPreview != nil {
		t.Fatal("preview survived switching conversations")
	}
	a.selectAIConversation(s.ID)
	a.applyMarkdownCodeToActiveEditor("updated\n")
	a.confirmChatBlock(a.ai.blockPreview)
	if a.tabs[mainPath].doc.Buffer.String() != "sample project\n" || a.tabs[splitPath].doc.Buffer.String() != "updated project\n" || len(a.eng.AgentEditedReviewsForSession(s.ID)) != 1 {
		t.Fatal("edit applied to wrong pane or conversation")
	}
}

func TestChatGitCommitPreviewRejectsStaleTarget(t *testing.T) {
	a, left, right := workspacePair(t)
	a.ensureActiveAISession()
	a.chooseGitRoot(right)
	a.gitCommitMsg = "initial"
	a.previewCommitMessage("proposal")
	a.gitCommitMsg = "changes typed later"
	a.confirmChatBlock(a.ai.blockPreview)
	if a.gitCommitMsg != "changes typed later" {
		t.Fatal("lost a newer draft")
	}
	a.previewCommitMessage("proposal")
	a.chooseGitRoot(left)
	a.confirmChatBlock(a.ai.blockPreview)
	if a.gitCommitMsg != "" {
		t.Fatal("draft moved to another repo")
	}
	a.previewCommitMessage("proposal")
	a.gitStatus.Branch = "changed"
	a.confirmChatBlock(a.ai.blockPreview)
	if a.gitCommitMsg != "" || a.eng.PendingReviewCount() != 0 {
		t.Fatal("draft followed a branch change")
	}
}

func TestChatPreviewIdenticalSelectionCreatesNoReview(t *testing.T) {
	a := chatTestApp(t)
	a.ensureActiveAISession()
	file := filepath.Join(a.eng.RootDir(), "example.go")
	if err := os.WriteFile(file, []byte("package original\n"), 0600); err != nil {
		t.Fatal(err)
	}
	a.openFileTab(file)
	tab := a.currentTab()
	version := tab.doc.Buffer.Version()
	tab.editor.Select(0, len("package original"))
	a.applyMarkdownCodeToActiveEditor("package original\n")
	a.confirmChatBlock(a.ai.blockPreview)
	if a.eng.PendingReviewCount() != 0 || tab.doc.Buffer.Version() != version {
		t.Fatal("identical replacement created a spurious pending change")
	}
}
