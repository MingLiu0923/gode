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
	chatClick(t, tt, "应用")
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
