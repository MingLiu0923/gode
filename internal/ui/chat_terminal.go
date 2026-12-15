package ui

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"gode/internal/theme"
)

// Keep the exact command and project the user is reviewing, independent of
// further chat updates or editor tab changes.
type chatTerminalCommand struct {
	shell                string
	code                 string
	dir                  string
	sessionID, failureID string // set for recovery from a blocked provider command
}

func chatBlockShell(language string) string {
	switch strings.ToLower(strings.TrimSpace(language)) {
	case "bash":
		return "bash"
	case "shell", "sh":
		return "sh"
	}
	return ""
}

func (a *App) requestChatTerminalCommand(shell, code string) {
	code = strings.TrimSuffix(strings.ReplaceAll(code, "\r\n", "\n"), "\n")
	if strings.TrimSpace(code) == "" {
		a.notifyToast(a.tr("没有可运行的命令", "No command to run"), "", "warning")
		return
	}
	a.ai.terminalCommand = &chatTerminalCommand{shell: shell, code: code, dir: a.activeProjectRoot()}
}

func (a *App) chatTerminalDialog(c *ui.Context, p theme.Palette) {
	cmd := a.ai.terminalCommand
	w, h := a.viewportSize(c)
	open, run := true, false
	wincDialog(c, p, &open, min(580, w-40), 0, true, func() {
		ui.Column(c.Key("chat-terminal-confirm")).FillWidth().Padding(16).Gap(12).Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				theme.DrawIcon(c, theme.IconTerm, 16, p.AIViolet)
				ui.Textf(c, a.tr("在新终端中使用 %s 运行？", "Run with %s in a new terminal?"), cmd.shell).FontSize(14).Bold().TextColor(p.Text)
			})
			ui.Scroll(c.Key("chat-terminal-preview")).FillWidth().MaxHeight(min(400, h-160)).Children(func() {
				ui.Column(c).FillWidth().Gap(8).Children(func() {
					if cmd.failureID != "" {
						ui.Text(c, a.tr("此命令只在本地终端运行一次，不会向 AI 授权。", "This runs once in a local terminal without granting permission to the agent.")).FillWidth().Wrap().FontSize(11.5).TextColor(p.Warning)
					}
					ui.Text(c, a.tr("工作目录", "Working directory")).FontSize(11).TextColor(p.TextMuted)
					ui.Text(c, cmd.dir).FillWidth().Wrap().Selectable().FontSize(12).TextColor(p.Text)
					ui.Column(c).FillWidth().Padding(12).Radius(theme.RadiusCard).Background(p.FrameBg).
						BorderWidth(1).BorderColor(p.Border).Children(func() {
						ui.Text(c, cmd.code).FillWidth().Wrap().Selectable().Font("monospace").FontSize(12).TextColor(p.Text)
					})
				})
			})
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
				if wincPillBtn(c, p, "chat-terminal-cancel", a.tr("取消", "Cancel"), false) {
					open = false
				}
				run = wincPillBtn(c, p, "chat-terminal-run", a.tr("确认运行", "Confirm Run"), true)
			})
		})
	})
	if !open || run {
		a.ai.terminalCommand = nil
	}
	if open && run {
		a.openTerminalPanel()
		sess := a.spawnTerminalSessionOpts("", cmd.dir, terminalLaunch{shellPath: cmd.shell, script: cmd.code})
		if sess.err != "" {
			a.notifyToast(a.tr("无法启动终端", "Could not start terminal"), sess.err, "error")
		} else if cmd.failureID != "" {
			a.dismissCommandFailure(cmd.sessionID, cmd.failureID)
		}
	}
}
