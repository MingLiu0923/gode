package ui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"gode/internal/ai"
	"gode/internal/theme"
)

// Only IDs and the optional second operation belong to the UI. The broker
// derives the actual grant from its own snapshot, not from this dialog.
type commandGrantDialog struct {
	session, request string
	includePair      bool
}

func (a *App) chatGrantBar(c *ui.Context, p theme.Palette, sid string) {
	count, project, command := a.ai.mgr.Broker().CommandGrantSummary(sid)
	if count == 0 {
		return
	}
	label := fmt.Sprintf(a.tr("本会话授权 %d 项", "%d session grants"), count)
	btn := ui.ButtonBase(c.Key("chat-grants-"+sid)).Height(28).FillWidth().Padding(0, 12).Gap(7).
		AlignItems(ui.Center).Background(p.AIViolet.Alpha(.09)).Cursor(ui.CursorPointer).Tooltip(a.tr("查看并撤销临时命令授权", "Review or revoke temporary command grants"))
	if btn.Hovered() {
		btn.Background(p.AIViolet.Alpha(.15))
	}
	btn.Children(func() {
		theme.DrawIcon(c, theme.IconCheck, 11, p.AIViolet)
		ui.Text(c, label).FontSize(11).Bold().TextColor(p.AIViolet).SingleLine()
		summary := project + " · " + command
		if count > 1 {
			summary += " …"
		}
		ui.Text(c, summary).Grow(1).MinWidth(0).FontSize(11).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
		ui.Text(c, a.tr("管理", "Manage")).FontSize(11).TextColor(p.AIViolet).SingleLine()
	})
	if btn.Clicked() {
		a.ai.commands.dialog = &commandGrantDialog{session: sid}
	}
}

func (a *App) grantDetails(c *ui.Context, p theme.Palette, g ai.CommandGrant) {
	ui.Row(c).Gap(6).FillWidth().Wrap().AlignItems(ui.Center).Children(func() {
		theme.DrawIcon(c, theme.IconFolder, 13, p.AIViolet)
		ui.Text(c, g.Project).Bold().FontSize(12).TextColor(p.Text).Wrap()
		if g.Branch != "" {
			theme.DrawIcon(c, theme.IconGit, 11, p.TextMuted)
			ui.Text(c, g.Branch).FontSize(11.5).TextColor(p.Text).Wrap()
		}
	})
	if g.Repository != "" && g.Repository != g.TargetDir {
		ui.Text(c, a.tr("仓库  ", "Repository  ")+g.Repository).FillWidth().Wrap().Selectable().FontSize(11).TextColor(p.TextMuted)
	}
	ui.Text(c, a.tr("命令目录  ", "Directory  ")+g.TargetDir).FillWidth().Wrap().Selectable().FontSize(11).TextColor(p.TextMuted)
	if g.Directory != g.TargetDir {
		ui.Text(c, a.tr("启动目录  ", "Launch directory  ")+g.Directory).FillWidth().Wrap().Selectable().FontSize(11).TextColor(p.TextMuted)
	}
	if g.IsGitWrite() {
		ui.Text(c, a.tr("仅限以下文件，按路径匹配，内容可变", "Only these paths. File contents may change.")).FillWidth().Wrap().FontSize(11.5).Bold().TextColor(p.Text)
		commandCode(c, p, strings.Join(g.Files, "\n"))
	} else {
		ui.Text(c, a.tr("仅限完全相同的命令", "Only the identical command")).FontSize(11).Bold().TextColor(p.Text)
		commandCode(c, p, g.Command)
	}
}

func (a *App) chatCommandGrantDialog(c *ui.Context, p theme.Palette) {
	d := a.ai.commands.dialog
	mgr := a.ai.mgr
	if d == nil || mgr == nil || d.session != a.ai.activeID || mgr.CommandApprovalPaused(d.session) {
		a.ai.commands.dialog = nil
		return
	}
	b := mgr.Broker()
	var pending *ai.PendingApproval
	var rules []ai.CommandGrant
	title := a.tr("本会话允许的范围", "Allow for this conversation")
	if d.request != "" {
		pending = mgr.PendingApproval(d.session)
		if pending == nil || pending.ID != d.request || pending.Grant == nil {
			a.ai.commands.dialog = nil
			return
		}
	} else {
		title = a.tr("本会话授权", "Session grants")
		rules = b.CommandGrants(d.session)
		if len(rules) == 0 {
			a.ai.commands.dialog = nil
			return
		}
	}
	w, h := a.viewportSize(c)
	open, confirm := true, false
	wincDialog(c, p, &open, min(w-32, 530), 0, true, func() {
		ui.Column(c.Key("session-grant-" + d.session + "-" + d.request)).FillWidth().Padding(15).Gap(10).Children(func() {
			ui.Text(c, title).FontSize(14).Bold().TextColor(p.Text)
			ui.Text(c, a.tr("授权仅在当前对话内生效，重启或切为只读后清除。", "Grants apply only to this chat and clear on restart or read-only mode.")).FillWidth().Wrap().FontSize(11.5).TextColor(p.TextMuted)
			ui.Scroll(c.Key("grant-scroll-" + d.request)).FillWidth().MaxHeight(max(100, h-210)).Children(func() {
				ui.Column(c).FillWidth().Gap(8).Children(func() {
					if pending != nil {
						g := *pending.Grant
						ui.Text(c, g.Provider+" · "+g.Tool).FillWidth().Wrap().TextColor(p.Text).FontSize(12)
						if g.IsGitWrite() {
							commandCode(c, p, pending.Command.Text)
						}
						a.grantDetails(c, p, g)
						if g.IsGitWrite() {
							label := a.tr("同时允许普通提交", "Also allow regular commits")
							if g.Kind == ai.GrantGitCommit {
								label = a.tr("同时允许暂存", "Also allow staging")
							}
							if chatActionCheck(c, p, "grant-pair", d.includePair, label) {
								d.includePair = !d.includePair
							}
							detail := a.tr("只记住 git add。", "Remember git add only.")
							if g.Kind == ai.GrantGitCommit {
								detail = a.tr("只记住普通 git commit，提交说明可变。", "Remember only regular git commit. The message can change.")
							}
							if d.includePair {
								detail = a.tr("记住 git add 和普通 git commit，提交说明可变。", "Remember git add and regular git commit. The message can change.")
							}
							ui.Text(c, detail).FillWidth().Wrap().FontSize(11.5).TextColor(p.AIViolet)
							ui.Text(c, a.tr("不包含推送、修改上次提交或删除。分支、暂存文件列表变化时重新询问。", "Excludes pushes, amends and deletions. A different branch or staged file list needs approval.")).FillWidth().Wrap().FontSize(11.5).TextColor(p.Warning)
						}
						return
					}
					for _, g := range rules {
						ui.Column(c.Key("grant-" + g.ID)).FillWidth().Gap(6).Padding(10).Background(p.GroupBg).Radius(6).Children(func() {
							name := g.Kind
							if !g.IsGitWrite() {
								name = a.tr("相同命令", "Exact command")
							}
							ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
								ui.Text(c, name+" · "+g.Provider).Grow(1).MinWidth(0).Wrap().Bold().FontSize(12).TextColor(p.Text)
								btn := ui.ButtonBase(c.Key("revoke-"+g.ID)).Label(a.tr("撤销 ", "Revoke ")+name).Height(24).Padding(0, 9).Radius(5).Cursor(ui.CursorPointer).Background(p.Error.Alpha(.11))
								btn.Children(func() { ui.Text(c, a.tr("撤销", "Revoke")).FontSize(11.5).TextColor(p.Error) })
								if btn.Clicked() && b.RevokeCommandGrant(d.session, g.ID) && len(rules) == 1 {
									open = false
								}
							})
							a.grantDetails(c, p, g)
						})
					}
				})
			})
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				if pending == nil {
					if wincDangerBtn(c, p, "grant-revoke-all", a.tr("撤销全部授权", "Revoke all grants")) {
						b.RevokeCommandGrants(d.session)
						open = false
					}
					ui.Box(c).Grow(1)
					if wincPillBtn(c, p, "grant-close", a.tr("完成", "Done"), false) {
						open = false
					}
				} else {
					ui.Box(c).Grow(1)
					if wincPillBtn(c, p, "grant-cancel", a.tr("返回", "Back"), false) {
						open = false
					}
					confirm = wincPillBtn(c, p, "grant-confirm", a.tr("允许本次并记住", "Allow and remember"), true)
				}
			})
		})
	})
	if !open || confirm {
		a.ai.commands.dialog = nil
	}
	if !open || !confirm {
		return
	}
	a.allowChatCommand(pending, ai.DecisionAllowSession, d.includePair)
}

// Keep Git subprocesses off the UI thread for both buttons and the shortcut.
func (a *App) allowChatCommand(pending *ai.PendingApproval, dec ai.ApprovalDecision, includePair bool) {
	mgr := a.ai.mgr
	if dec == ai.DecisionAllowOnce && (pending.Grant == nil || !pending.Grant.IsGitWrite()) {
		mgr.ResolveApprovalRequest(pending, dec)
		return
	}
	a.ai.commands.checkingID = pending.ID
	apply := func(ok bool) {
		if a.ai.mgr != mgr || a.ai.commands.checkingID != pending.ID {
			return
		}
		a.ai.commands.checkingID = ""
		if !ok {
			a.notifyToast(a.tr("需要重新确认", "Review required"), a.tr("请求、分支或文件范围已变化，请重新核对。", "The request, branch or files changed. Check the command again."), "warning")
		}
	}
	run := func() bool {
		if dec == ai.DecisionAllowSession && includePair {
			return mgr.Broker().RememberCommand(pending.SessionID, pending.ID, true)
		}
		return mgr.ResolveApprovalRequest(pending, dec)
	}
	if a.isHeadless() {
		apply(run())
		return
	}
	go func() { ok := run(); a.postUI(func() { apply(ok) }) }()
}
