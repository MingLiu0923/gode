package ui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gode/internal/engine"
	"gode/internal/ipc"
	"gode/internal/theme"
)

// agentTopBarPill renders Passenger's live Agent Activity / Follow-Agent pill
// in the editor top bar right action cluster.
func (a *App) agentTopBarPill(c *ui.Context, p theme.Palette) {
	activeTool := a.eng.CurrentAgentTool()
	pending := a.eng.PendingPermission()

	pill := ui.Row(c.Key("topbar-agent-pill")).Height(24).Padding(0, 8).Gap(5).
		AlignItems(ui.Center).Radius(12)

	dotCol := p.TextDim
	txtCol := p.TextMuted
	label := "MCP"

	switch {
	case pending != nil:
		dotCol = p.Warning
		txtCol = p.Warning
		label = "审批: " + pending.Tool
		pill.Background(p.Warning.Alpha(0.14)).BorderWidth(1).BorderColor(p.Warning.Alpha(0.45))
	case activeTool != "":
		dotCol = p.AIViolet
		txtCol = p.AIViolet
		label = "Agent · " + activeTool
		pill.Background(p.AIViolet.Alpha(0.15)).BorderWidth(1).BorderColor(p.AIViolet.Alpha(0.40))
	case a.cfg.FollowAgent:
		dotCol = p.AIViolet
		txtCol = p.AIViolet
		label = "MCP · 跟随"
		pill.Background(p.AIViolet.Alpha(0.10)).BorderWidth(1).BorderColor(p.AIViolet.Alpha(0.26))
	default:
		if pill.Hovered() {
			pill.Background(p.Hover)
		}
		pill.BorderWidth(1).BorderColor(p.Border)
	}

	pill.Children(func() {
		ui.Box(c).Width(6).Height(6).Radius(3).Background(dotCol)
		ui.Text(c, label).FontSize(11).Bold().TextColor(txtCol)
	})
	if pill.Clicked() {
		if pending != nil || activeTool != "" {
			a.showBottom = true
			a.bottomTab = bottomMCP
		} else {
			a.cfg.FollowAgent = !a.cfg.FollowAgent
			a.persistSettings()
			if a.cfg.FollowAgent {
				a.statusMsg = "已开启 Follow Agent（自动跟随 AI 跳转代码）"
			} else {
				a.statusMsg = "已暂停 Follow Agent"
			}
		}
	}
}

// mcpPermissionModal renders Passenger's 120s session-scoped MCP Permission Dialog
// whenever an attached AI Agent invokes a write/debug/exec MCP tool in Ask mode.
func (a *App) mcpPermissionModal(c *ui.Context, p theme.Palette) {
	perm := a.eng.PendingPermission()
	if perm == nil {
		a.permTickID = ""
		return
	}

	// Keep the 120s countdown ticking smoothly in the live window without polling when idle.
	if a.win != nil && a.permTickID != perm.ID {
		a.permTickID = perm.ID
		watchID := perm.ID
		go func() {
			ticker := time.NewTicker(1 * time.Second)
			defer ticker.Stop()
			for range ticker.C {
				cur := a.eng.PendingPermission()
				if cur == nil || cur.ID != watchID || a.win == nil {
					return
				}
				a.win.Update(func() {})
			}
		}()
	}

	totalSec := perm.TimeoutSec
	if totalSec <= 0 {
		totalSec = 120
	}
	elapsed := time.Since(perm.CreatedAt)
	remain := time.Duration(totalSec)*time.Second - elapsed
	if remain < 0 {
		remain = 0
	}
	remainSec := int(remain.Seconds())
	ratio := float32(remain.Seconds() / float64(totalSec))
	if ratio < 0 {
		ratio = 0
	}
	if ratio > 1 {
		ratio = 1
	}

	barColor := p.AIViolet
	if remainSec <= 10 {
		barColor = p.Error
	} else if remainSec <= 30 {
		barColor = p.Warning
	}

	riskLabel := "执行操作"
	riskCol := p.Warning
	switch perm.Risk {
	case "write":
		riskLabel = "修改文件"
		riskCol = p.Warning
	case "debug":
		riskLabel = "调试控制"
		riskCol = p.AIViolet
	case "exec":
		riskLabel = "运行命令"
		riskCol = p.Error
	}

	open := true
	wincDialog(c, p, &open, 540, 356, false, func() {
		ui.Column(c).Fill().Children(func() {
			// Proportional 120s countdown progress bar across the top edge
			ui.Box(c).FillWidth().Height(3).Background(p.Border).Children(func() {
				ui.Box(c).Height(3).Width(540 * ratio).Background(barColor)
			})

			// Header
			ui.Row(c).Height(48).Padding(0, 16).Gap(8).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				theme.DrawIcon(c, theme.IconAI, 15, p.AIViolet)
				ui.Text(c, "MCP Agent 权限审批").FontSize(13.5).Bold().TextColor(p.Text)
				ui.Row(c).Height(20).Padding(0, 7).AlignItems(ui.Center).Radius(10).
					Background(riskCol.Alpha(0.16)).Children(func() {
					ui.Text(c, riskLabel).FontSize(10.5).Bold().TextColor(riskCol)
				})
				ui.Box(c).Grow(1)
				ui.Textf(c, "超时自动拒绝 · %ds", remainSec).FontSize(11).TextColor(barColor)
			})

			// Body
			ui.Column(c).Grow(1).FillWidth().Padding(14, 16).Gap(10).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "AI Agent 请求调用工具").FontSize(12).TextColor(p.TextMuted)
					ui.Row(c).Height(22).Padding(0, 8).AlignItems(ui.Center).Radius(5).
						Background(p.AIViolet.Alpha(0.14)).BorderWidth(1).BorderColor(p.AIViolet.Alpha(0.32)).Children(func() {
						ui.Text(c, perm.Tool).FontSize(11.5).Bold().TextColor(p.AIViolet)
					})
				})

				ui.Text(c, "只读查询工具（搜索、阅读、LSP、Git 状态）会自动静默放行；写入、调试或执行类工具需经您确认。").
					FontSize(11).TextColor(p.TextDim)

				// Visual Diff preview for editor_edit, formatted JSON for other tools
				var editPreview struct {
					Path    string `json:"path"`
					OldText string `json:"old_text"`
					NewText string `json:"new_text"`
				}
				isEditDiff := perm.Tool == "editor_edit" && json.Unmarshal([]byte(perm.ArgsJSON), &editPreview) == nil && (editPreview.OldText != "" || editPreview.NewText != "")

				prettyArgs := prettyPrintJSON(perm.ArgsJSON)
				ui.Column(c).Grow(1).FillWidth().Background(p.CardBg).Radius(theme.RadiusTab).
					BorderWidth(1).BorderColor(p.Border).Clip().Children(func() {
					ui.Row(c).Height(24).Padding(0, 10).AlignItems(ui.Center).Background(p.GroupBg).
						BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
						hdr := "调用参数 (Arguments JSON)"
						if isEditDiff {
							hdr = "代码改动预览 (Diff Preview · " + editPreview.Path + ")"
						}
						ui.Text(c, hdr).FontSize(10.5).Bold().TextColor(p.TextDim)
					})
					ui.Scroll(c).Grow(1).FillWidth().Children(func() {
						ui.Column(c).Padding(8, 10).Gap(2).Children(func() {
							if isEditDiff {
								if editPreview.OldText != "" {
									for i, l := range strings.Split(editPreview.OldText, "\n") {
										ui.Row(c.Key(fmt.Sprintf("od-%d", i))).FillWidth().Padding(1, 6).Radius(3).Background(p.DiffDelBg).Children(func() {
											ui.Text(c, "− "+l).FontSize(11.5).TextColor(p.Error)
										})
									}
								}
								if editPreview.NewText != "" {
									for i, l := range strings.Split(editPreview.NewText, "\n") {
										ui.Row(c.Key(fmt.Sprintf("nd-%d", i))).FillWidth().Padding(1, 6).Radius(3).Background(p.DiffAddBg).Children(func() {
											ui.Text(c, "+ "+l).FontSize(11.5).TextColor(p.GitAdd)
										})
									}
								}
							} else {
								ui.Text(c, prettyArgs).FontSize(11.5).TextColor(p.Text)
							}
						})
					})
				})
			})

			// Footer action buttons (Deny / Allow Once / Allow This Tool / Allow All Session)
			ui.Row(c).Height(52).Padding(0, 16).Gap(8).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
				if wincDangerBtn(c, p, "perm-deny", "拒绝 (Deny)") {
					a.eng.ResolvePermission(perm.ID, "deny")
					a.statusMsg = "已拒绝 MCP 调用: " + perm.Tool
				}
				ui.Box(c).Grow(1)
				if wincPillBtn(c, p, "perm-once", "仅允许本次", false) {
					a.eng.ResolvePermission(perm.ID, "allow_once")
					a.statusMsg = "已放行本次 MCP 调用: " + perm.Tool
				}
				if wincPillBtn(c, p, "perm-tool", "允许此类工具", false) {
					a.eng.ResolvePermission(perm.ID, "allow_tool")
					a.statusMsg = "已在本会话允许工具: " + perm.Tool
				}
				if wincPillBtn(c, p, "perm-session", "全部允许", true) {
					a.eng.ResolvePermission(perm.ID, "allow_session")
					a.statusMsg = "已授权本次会话所有 MCP 调用"
				}
			})
		})
	})

	if !open {
		a.eng.ResolvePermission(perm.ID, "deny")
	}
}

// mcpPanelView renders the Passenger MCP Gateway Control Center & Live Activity Log
// inside the bottom/right Dockable Panel Island Card.
func (a *App) mcpPanelView(c *ui.Context, p theme.Palette) {
	logs := a.eng.MCPActivity()
	sockPath := ipc.SocketPath(a.eng.RootDir())
	sessionAllowed := a.eng.MCPSessionAllowed()
	activeTool := a.eng.CurrentAgentTool()

	ui.Row(c).Grow(1).FillWidth().AlignItems(ui.Stretch).Children(func() {
		// Left Column: Connection & Security Control Center (clean hairline-separated sections, zero nested card cages)
		ui.Scroll(c).Width(332).Shrink(0).FillHeight().Background(p.GroupBg).
			BorderWidth(0, 1, 0, 0).BorderColor(p.Border).Children(func() {
			ui.Column(c).FillWidth().Children(func() {
				// Status Header
				ui.Row(c).Padding(10, 12).Gap(6).AlignItems(ui.Center).
					BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
					ui.Box(c).Width(7).Height(7).Radius(3.5).Background(p.AIViolet)
					ui.Text(c, "Passenger MCP 网关").FontSize(12).Bold().TextColor(p.Text).Grow(1)
					if wincPillBtn(c, p, "mcp-open-settings", "安全设置", false) {
						a.openSettings("mcp")
					}
				})

				// Socket & Headless Info Section
				ui.Column(c).FillWidth().Padding(10, 12).Gap(5).
					BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
					ui.Text(c, "GUI 实时挂载 Socket").FontSize(10.5).Bold().TextColor(p.TextDim)
					ui.Text(c, sockPath).FontSize(11).TextColor(p.Text).SingleLine().Ellipsis("…")
					ui.Text(c, "Headless 独立启动命令").FontSize(10.5).Bold().TextColor(p.TextDim).Padding(4, 0, 0, 0)
					ui.Text(c, fmt.Sprintf("gode --mcp %q", a.eng.RootDir())).FontSize(11).TextColor(p.Accent)
					ui.Row(c).Gap(6).Padding(4, 0, 0, 0).Wrap().Children(func() {
						if wincPillBtn(c, p, "mcp-copy-json", "复制配置 JSON", true) {
							snippet := a.mcpClientConfigJSON()
							c.WriteClipboard(snippet)
							a.statusMsg = "已复制 MCP 客户端配置 JSON 到剪贴板"
						}
						if wincPillBtn(c, p, "mcp-inst-claude", "写入 Claude", false) {
							if err := a.installMCPConfig("claude"); err != nil {
								a.statusMsg = "写入 Claude 配置失败: " + err.Error()
							} else {
								a.statusMsg = "已一键注册 Gode MCP 到 ~/.claude.json"
							}
						}
						if wincPillBtn(c, p, "mcp-inst-cursor", "写入 Cursor", false) {
							if err := a.installMCPConfig("cursor"); err != nil {
								a.statusMsg = "写入 Cursor 配置失败: " + err.Error()
							} else {
								a.statusMsg = "已一键注册 Gode MCP 到 ~/.cursor/mcp.json"
							}
						}
					})
				})

				// Permission Policy Section
				ui.Column(c).FillWidth().Padding(10, 12).Gap(6).
					BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Children(func() {
						ui.Text(c, "权限策略").FontSize(10.5).Bold().TextColor(p.TextDim).Grow(1)
						badgeTxt := a.cfg.MCPMode
						badgeCol := p.AIViolet
						if sessionAllowed {
							badgeTxt = "本次会话已全部放行"
							badgeCol = p.Success
						} else if strings.EqualFold(a.cfg.MCPMode, "Auto") {
							badgeTxt = "自动放行 (Auto)"
							badgeCol = p.Warning
						} else {
							badgeTxt = "按次询问 (Ask)"
						}
						ui.Text(c, badgeTxt).FontSize(10.5).Bold().TextColor(badgeCol)
					})
					ui.Row(c).Gap(6).Children(func() {
						if sessionAllowed {
							if wincDangerBtn(c, p, "mcp-revoke-sess", "撤销会话授权") {
								a.eng.SetMCPPolicy(a.cfg.MCPMode, false)
								a.statusMsg = "已撤销本次会话 MCP 授权"
							}
						} else {
							if wincPillBtn(c, p, "mcp-demo-perm", "测试审批弹窗", false) {
								a.eng.SetMCPPolicy("Ask", false)
								a.eng.TriggerDemoPermission("editor_edit", "write",
									fmt.Sprintf(`{"path":%q,"old_text":"// TODO","new_text":"// Fixed by AI"}`, a.demoFileRelPath()))
							}
						}
						toggleLbl := "切至 Auto"
						if strings.EqualFold(a.cfg.MCPMode, "Auto") {
							toggleLbl = "切至 Ask"
						}
						if wincPillBtn(c, p, "mcp-toggle-mode", toggleLbl, false) {
							if strings.EqualFold(a.cfg.MCPMode, "Auto") {
								a.cfg.MCPMode = "Ask"
							} else {
								a.cfg.MCPMode = "Auto"
							}
							a.persistSettings()
						}
					})
				})

				// 38 MCP Tool Categories Overview (plain typographic summary)
				ui.Column(c).FillWidth().Padding(10, 12).Gap(4).Children(func() {
					ui.Text(c, "已注册 38 个 Go / IDE / Git MCP 工具").FontSize(10.5).Bold().TextColor(p.TextDim)
					ui.Text(c, "Workspace 10 · gopls LSP 11 · Delve Debug 7 · Go Tools 4 · Git 6").FontSize(11).TextColor(p.TextMuted)
				})
			})
		})

		// Right Column: Live MCP Activity Stream
		ui.Column(c).Grow(1).MinWidth(0).FillHeight().Children(func() {
			ui.Row(c).Height(28).Padding(0, 10).Gap(8).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Textf(c, "实时 MCP 工具调用日志 (%d)", len(logs)).FontSize(11).Bold().TextColor(p.TextMuted).Grow(1)
				if activeTool != "" {
					ui.Text(c, "● 正在执行: "+activeTool).FontSize(11).Bold().TextColor(p.AIViolet)
				}
			})
			if len(logs) == 0 {
				ui.Column(c).Grow(1).Center().Gap(6).Children(func() {
					theme.DrawIcon(c, theme.IconAI, 22, p.TextDim)
					ui.Text(c, "尚无 MCP 工具调用记录").FontSize(12.5).Bold().TextColor(p.TextMuted)
					ui.Text(c, "点击左侧「复制 MCP 配置 JSON」接入 Claude Code / Cursor / Codex，或点击「测试审批弹窗」体验权限网关。").
						FontSize(11.5).TextColor(p.TextDim)
				})
				return
			}
			ui.Scroll(c).Grow(1).FillWidth().Children(func() {
				ui.Column(c).Padding(6, 10).Gap(3).Children(func() {
					for i, rec := range logs {
						a.mcpLogRow(c, p, i, rec)
					}
				})
			})
		})
	})
}

func (a *App) mcpLogRow(c *ui.Context, p theme.Palette, idx int, rec engine.MCPCallRecord) {
	statusCol := p.Success
	statusLbl := "OK"
	switch rec.Status {
	case "denied":
		statusCol = p.Warning
		statusLbl = "DENIED"
	case "error":
		statusCol = p.Error
		statusLbl = "ERR"
	}

	row := ui.Row(c.Key(fmt.Sprintf("mcplog-%d-%s", idx, rec.Time))).Height(26).Padding(0, 8).Gap(8).
		AlignItems(ui.Center).Radius(theme.RadiusRow)
	if row.Hovered() {
		row.Background(p.Hover)
	}
	row.Children(func() {
		ui.Text(c, rec.Time).FontSize(10.5).TextColor(p.TextDim).Width(56)
		ui.Row(c).Width(52).Height(18).Center().Radius(4).Background(statusCol.Alpha(0.15)).Children(func() {
			ui.Text(c, statusLbl).FontSize(9.5).Bold().TextColor(statusCol)
		})
		ui.Text(c, rec.Tool).FontSize(11.5).Bold().TextColor(p.AIViolet).Width(176)
		detail := rec.Args
		if rec.Error != "" {
			detail = rec.Error
		}
		if detail == "" {
			detail = "{}"
		}
		ui.Text(c, detail).FontSize(11).TextColor(p.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		ui.Textf(c, "%dms", rec.DurationMs).FontSize(10.5).TextColor(p.TextDim)
	})
	row.ContextMenu(func(m *ui.Menu) {
		if m.Item("复制工具名称").Chosen() {
			c.WriteClipboard(rec.Tool)
			a.statusMsg = "已复制 " + rec.Tool
		}
		if m.Item("复制调用参数 JSON").Disabled(rec.Args == "").Chosen() {
			c.WriteClipboard(prettyPrintJSON(rec.Args))
			a.statusMsg = "已复制调用参数"
		}
		if m.Item("复制完整审计日志").Chosen() {
			line := fmt.Sprintf("[%s] %s %s (%dms) %s", rec.Time, rec.Status, rec.Tool, rec.DurationMs, rec.Args)
			c.WriteClipboard(line)
			a.statusMsg = "已复制审计日志"
		}
	})
}

func (a *App) mcpClientConfigJSON() string {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		exe = "gode"
	}
	cfg := map[string]any{
		"mcpServers": map[string]any{
			"gode": map[string]any{
				"command": exe,
				"args":    []string{"--mcp", a.eng.RootDir()},
			},
		},
	}
	b, _ := json.MarshalIndent(cfg, "", "  ")
	return string(b)
}

func (a *App) installMCPConfig(client string) error {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return fmt.Errorf("无法定位用户目录")
	}
	exe, err := os.Executable()
	if err != nil || exe == "" {
		exe = "gode"
	}
	target := filepath.Join(home, ".claude.json")
	if client == "cursor" {
		target = filepath.Join(home, ".cursor", "mcp.json")
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	root := map[string]any{}
	if data, rErr := os.ReadFile(target); rErr == nil && len(data) > 0 {
		_ = json.Unmarshal(data, &root)
	}
	servers, ok := root["mcpServers"].(map[string]any)
	if !ok || servers == nil {
		servers = map[string]any{}
	}
	servers["gode"] = map[string]any{
		"command": exe,
		"args":    []string{"--mcp", a.eng.RootDir()},
	}
	root["mcpServers"] = servers
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(target, append(out, '\n'), 0o644)
}

func (a *App) demoFileRelPath() string {
	if rel := a.activeRelPath(); rel != "" {
		return filepath.ToSlash(rel)
	}
	return "main.go"
}

func prettyPrintJSON(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "{}"
	}
	var parsed any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return raw
	}
	b, err := json.MarshalIndent(parsed, "", "  ")
	if err != nil {
		return raw
	}
	return string(b)
}
