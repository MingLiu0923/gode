package ui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gode/internal/theme"
	gp "gode/pkg/godeplugin"
)

func (d *pluginDeveloper) lines(a *App) []string {
	b := d.active
	if b == nil {
		return nil
	}
	info, ok := d.manager.Diagnostics(b.Report.ID)
	if !ok {
		return []string{a.tr("实例不可用", "Instance unavailable")}
	}
	process := string(info.State)
	if info.DebugPID > 0 {
		process += fmt.Sprintf(" · PID %d", info.DebugPID)
	}
	text := []string{
		fmt.Sprintf(a.tr("进程 %s    代次 %d    会话 %d    视图 %d    等待发送 %d    等待响应 %d", "Process %s    Generation %d    Sessions %d    Views %d    Queued %d    Pending %d"), process, info.Generation, info.Sessions, info.Views, info.Queued, info.Pending),
		a.tr("注册入口  ", "Providers  ") + strings.Join(info.Providers, "   "),
		a.tr("能力协商  ", "Capabilities  ") + strings.Join(info.Capabilities, "   "),
		a.tr("已授予  ", "Granted  ") + strings.Join(info.Permissions, "   "),
		a.tr("运行方式  本机用户进程，无系统级沙箱    页面  ", "Local user process, no OS sandbox    Pages  ") + info.Isolation.Pages,
	}
	if len(info.Denied) > 0 {
		text = append(text, a.tr("已拒绝  ", "Denied  ")+strings.Join(info.Denied, "   "))
	}
	if len(info.Providers) > 0 && !slices.Contains(info.Capabilities, gp.CapabilityProviders) {
		text = append(text, a.tr("此运行时未提供入口清单，具体入口将在打开时验证。", "The runtime did not advertise a provider inventory. Each entry is checked when opened."))
	}
	if info.Exit != "" {
		text = append(text, a.tr("最近退出  ", "Last exit  ")+info.Exit)
	}
	for i := len(info.Recent) - 1; i >= 0; i-- {
		entry := info.Recent[i]
		text = append(text, fmt.Sprintf("%-26s  %8.2f ms    %s", entry.Method, entry.Millis, entry.Result))
	}
	return text
}

func (a *App) developerPanel(c *ui.Context, p theme.Palette) {
	d := a.plugins.developer
	if d == nil {
		return
	}
	if d.active != nil {
		c.After(650 * time.Millisecond)
	}
	ui.Column(c.Key(d)).Fill().Padding(10, 14).Gap(8).Clip().Children(func() {
		b := d.pending
		if b == nil {
			b = d.active
		}
		if b == nil {
			b = d.initial
		}
		ui.Row(c).FillWidth().Gap(8).Wrap().AlignItems(ui.Center).Shrink(0).Children(func() {
			if b != nil {
				ui.Text(c, b.Report.ID).FontSize(13).Bold().SingleLine().MaxWidth(240).Ellipsis("…").Tooltip(b.Report.ID).TextColor(p.Text)
				ui.Text(c, "v"+b.Report.Version).TextColor(p.TextMuted).FontSize(11)
			}
			if d.watch {
				ui.Text(c, a.tr("监听构建", "Watching")).TextColor(p.Accent).FontSize(11)
			}
			if d.debug {
				ui.Text(c, a.tr("允许附加调试", "Attach enabled")).TextColor(p.Warning).FontSize(11)
			}
			ui.Box(c).Grow(1)
			if !d.busy && d.review && d.pending != nil {
				if ui.Button(c, a.tr("取消", "Cancel")).Clicked() {
					a.declineDevelopment(d)
				}
				if ui.Button(c, a.tr("信任并加载", "Trust and Load")).Clicked() && d.pending != nil {
					a.applyDevelopment(d, d.pending, d.pending.Approve(d.debug))
				}
			} else if !d.busy && b != nil {
				if id := a.developerEditor(d); id != "" && ui.Button(c, a.tr("用开发版打开当前文件", "Open file in development editor")).Clicked() {
					a.chooseFileEditor(a.activeAbs, id, false, "")
				}
				if ui.Button(c, a.tr("重新检查", "Check for changes")).Clicked() {
					a.rescanDeveloper(d)
				}
				if d.pending != nil && ui.Button(c, a.tr("重试", "Retry")).Clicked() {
					a.offerDevelopment(d, d.pending, d.watch)
				}
			}
			if ui.Button(c, a.tr("停止开发", "Stop development")).Disabled(d.busy).Clicked() {
				a.stopDeveloper(d)
			}
		})
		ui.Text(c, d.status).TextColor(p.Text).FontSize(12).FillWidth().Wrap()
		ui.Scroll(c.Key("details")).Grow(1).MinHeight(0).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Gap(6).Shrink(0).Children(func() {
				if b != nil {
					label := "SHA-256  "
					if d.pending != nil && d.active != nil {
						label = a.tr("候选 SHA-256  ", "Candidate SHA-256  ")
					}
					ui.Text(c, label+b.Report.Digest).Selectable().TextColor(p.TextMuted).FontSize(11).Wrap()
					for _, provider := range b.Report.Providers {
						if provider.Renderer == "" {
							ui.Text(c, provider.ID+a.tr(" 不可用，缺少 ", " unavailable, missing ")+strings.Join(provider.Missing, ", ")).TextColor(p.Warning).FontSize(12).Wrap()
						}
					}
				}
				if d.review && b != nil {
					ui.Text(c, a.tr("仅信任本窗口中的此插件。它将以本机用户身份运行，无系统级沙箱。", "Trust this plugin for this window only. It runs as your user without an OS sandbox.")).TextColor(p.Warning).FontSize(12).Wrap()
					if d.watch {
						ui.Text(c, a.tr("监听期间，同一目录、同一标识且不增加权限的构建将自动加载。", "While watching, the same directory and ID can reload without any additional grants.")).TextColor(p.Text).FontSize(12).Wrap()
					}
					if d.active != nil {
						ui.Text(c, a.tr("申请新增权限", "Additional permissions requested")).Bold().TextColor(p.Warning)
					}
					for _, perm := range d.grant.RequestedPermissions(b) {
						ui.Text(c, describePluginPermission(a, perm)).TextColor(p.Text).FontSize(12).Wrap()
					}
				}
				for _, line := range d.lines(a) {
					ui.Text(c, line).Selectable().FontSize(11.5).TextColor(p.TextMuted).FillWidth().Wrap()
				}
			})
		})
	})
}

// Never send the current document merely because a package was approved.
// A one-off user gesture has the same checks as the ordinary Open With menu.
func (a *App) developerEditor(d *pluginDeveloper) string {
	t := a.tabs[a.activeAbs]
	if d.active == nil || t == nil || t.doc == nil || t.surface != nil || t.modified() ||
		t.doc.ExternalReadOnly || t.doc.VirtualURI != "" || a.activeDiffKey != "" || a.plugins.activeTabKey != "" || a.pr.activeTabKey != "" {
		return ""
	}
	var id string
	for _, e := range d.manager.Registry().MatchEditors(t.doc.AbsPath) {
		if e.PluginID != d.active.Report.ID {
			continue
		}
		if id != "" {
			return "" // The ordinary Open With menu lets the user choose.
		}
		id = e.QualifiedID()
	}
	return id
}

func (a *App) openDeveloperDirectory(dir string) {
	if strings.TrimSpace(dir) != "" {
		a.inspectDeveloper(strings.TrimSpace(dir), true)
	}
}
