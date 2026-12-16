package ui

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gode/internal/config"
	"gode/internal/engine"
	"gode/internal/ipc"
	"gode/internal/mcpserver"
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
	if a.eng == nil {
		a.permTickID = ""
		return
	}
	perm := a.eng.PendingPermission()
	if perm == nil {
		a.permTickID = ""
		return
	}

	// Keep the 120s countdown ticking smoothly in the live window without polling when idle.
	if a.windowSnapshot() != nil && a.permTickID != perm.ID {
		a.permTickID = perm.ID
		watchID := perm.ID
		go func() {
			ticker := time.NewTicker(1 * time.Second)
			defer ticker.Stop()
			for range ticker.C {
				if a.winClosed.Load() || a.windowSnapshot() == nil {
					return
				}
				eng := a.activeEngine()
				if eng == nil {
					return
				}
				cur := eng.PendingPermission()
				if cur == nil || cur.ID != watchID {
					return
				}
				a.postUI(func() {})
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
	case "pr_review":
		riskLabel = "PR 审批与评论"
		riskCol = p.AIViolet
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

				descText := "只读查询工具（搜索、阅读、LSP、Git 状态）会自动静默放行；写入、调试或执行类工具需经您确认。"
				if perm.Risk == "pr_review" {
					descText = "此操作将以您的 GitHub 账号发送 PR 审批或评论，必须由您逐次人工确认（不支持自动放行）。"
				}
				ui.Text(c, descText).FontSize(11).TextColor(p.TextDim)

				// Visual Diff preview for editor_edit, human-readable PR card for pr_review, formatted JSON otherwise
				var editPreview struct {
					Path    string `json:"path"`
					OldText string `json:"old_text"`
					NewText string `json:"new_text"`
				}
				isEditDiff := perm.Tool == "editor_edit" && json.Unmarshal([]byte(perm.ArgsJSON), &editPreview) == nil && (editPreview.OldText != "" || editPreview.NewText != "")

				var prPreview struct {
					PRNumber  int    `json:"pr_number"`
					Event     string `json:"event"`
					Path      string `json:"path"`
					Line      int    `json:"line"`
					Side      string `json:"side"`
					Body      string `json:"body"`
					AsPending *bool  `json:"as_pending"`
				}
				isPRPreview := perm.Risk == "pr_review" && json.Unmarshal([]byte(perm.ArgsJSON), &prPreview) == nil && prPreview.PRNumber > 0

				prettyArgs := prettyPrintJSON(perm.ArgsJSON)
				ui.Column(c).Grow(1).FillWidth().Background(p.CardBg).Radius(theme.RadiusTab).
					BorderWidth(1).BorderColor(p.Border).Clip().Children(func() {
					ui.Row(c).Height(24).Padding(0, 10).AlignItems(ui.Center).Background(p.GroupBg).
						BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
						hdr := "调用参数 (Arguments JSON)"
						if isEditDiff {
							hdr = "代码改动预览 (Diff Preview · " + editPreview.Path + ")"
						} else if isPRPreview {
							hdr = fmt.Sprintf("GitHub PR #%d 操作预览", prPreview.PRNumber)
						}
						ui.Text(c, hdr).FontSize(10.5).Bold().TextColor(p.TextDim)
					})
					ui.Scroll(c).Grow(1).FillWidth().Children(func() {
						ui.Column(c).Padding(8, 10).Gap(4).Children(func() {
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
							} else if isPRPreview {
								ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
									ui.Textf(c, "PR #%d", prPreview.PRNumber).FontSize(12).Bold().TextColor(p.Accent)
									if ev := strings.ToUpper(strings.TrimSpace(prPreview.Event)); ev != "" {
										evCol := p.Accent
										if ev == "APPROVE" {
											evCol = p.GitAdd
										} else if ev == "REQUEST_CHANGES" {
											evCol = p.Error
										}
										ui.Row(c).Height(19).Padding(0, 7).Center().Radius(4).Background(evCol.Alpha(0.16)).Children(func() {
											ui.Text(c, ev).FontSize(10.5).Bold().TextColor(evCol).SingleLine()
										})
									}
									if prPreview.Path != "" {
										loc := prPreview.Path
										if prPreview.Line > 0 {
											loc = fmt.Sprintf("%s:%d", prPreview.Path, prPreview.Line)
										}
										ui.Text(c, loc).FontSize(11).TextColor(p.TextMuted).SingleLine()
									}
									if perm.Tool == "pr_add_inline_comment" {
										pend := prPreview.AsPending == nil || *prPreview.AsPending
										if pend {
											ui.Row(c).Height(19).Padding(0, 7).Center().Radius(4).Background(p.Warning.Alpha(0.16)).Children(func() {
												ui.Text(c, "Pending 草稿").FontSize(10).Bold().TextColor(p.Warning).SingleLine()
											})
										}
									}
								})
								if strings.TrimSpace(prPreview.Body) != "" {
									ui.Box(c).FillWidth().Height(1).Background(p.Border)
									ui.Text(c, prPreview.Body).FontSize(11.5).TextColor(p.Text).Wrap().LineHeight(1.4)
								}
							} else {
								ui.Text(c, prettyArgs).FontSize(11.5).TextColor(p.Text)
							}
						})
					})
				})
			})

			// Footer action buttons (PR review actions ALWAYS require per-action confirmation)
			ui.Row(c).Height(52).Padding(0, 16).Gap(8).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
				if wincDangerBtn(c, p, "perm-deny", "拒绝 (Deny)") {
					a.eng.ResolvePermission(perm.ID, "deny")
					a.statusMsg = "已拒绝 MCP 调用: " + perm.Tool
				}
				ui.Box(c).Grow(1)
				if perm.Risk == "pr_review" {
					if wincPillBtn(c, p, "perm-once", "确认发送本次 PR 操作", true) {
						a.eng.ResolvePermission(perm.ID, "allow_once")
						a.statusMsg = "已确认发送 PR 操作: " + perm.Tool
					}
				} else {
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
				}
			})
		})
	})

	if !open {
		a.eng.ResolvePermission(perm.ID, "deny")
	}
}

func (a *App) effectiveMCPGatewayURL() string {
	if a.mcpGateway != nil && a.mcpGateway.URL() != "" {
		return a.mcpGateway.URL()
	}
	port := a.cfg.EffectiveMCPPort()
	if port <= 0 {
		port = config.DefaultMCPPort
	}
	return fmt.Sprintf("http://127.0.0.1:%d/mcp", port)
}

func (a *App) effectiveMCPSSEURL() string {
	if a.mcpGateway != nil && a.mcpGateway.SSEURL() != "" {
		return a.mcpGateway.SSEURL()
	}
	port := a.cfg.EffectiveMCPPort()
	if port <= 0 {
		port = config.DefaultMCPPort
	}
	return fmt.Sprintf("http://127.0.0.1:%d/sse", port)
}

func (a *App) mcpClientStatuses(force bool) []mcpserver.ClientStatus {
	if !force && len(a.mcpClients) > 0 && time.Since(a.mcpClientsCheckedAt) < 5*time.Second {
		return a.mcpClients
	}
	a.mcpClients = mcpserver.DetectMCPClients(a.mcpHomeDirOverride, a.effectiveMCPGatewayURL())
	a.mcpClientsCheckedAt = time.Now()
	return a.mcpClients
}

func isBuiltinMCPSource(src string) bool {
	s := strings.ToLower(strings.TrimSpace(src))
	return s == "builtin" || strings.HasPrefix(s, "builtin-")
}

func mcpSourceLabel(src string) string {
	switch strings.ToLower(strings.TrimSpace(src)) {
	case "builtin-claude":
		return "内置·Claude"
	case "builtin-acp":
		return "内置·ACP"
	case "builtin-direct":
		return "内置·API"
	case "builtin-scheduled":
		return tr("定时任务", "Scheduled task")
	case "builtin":
		return "内置 AI"
	default:
		return "外部 MCP"
	}
}

// mcpPanelView renders the Passenger MCP Gateway Control Center & Live Activity Log
// inside the bottom/right Dockable Panel Island Card.
func (a *App) mcpPanelView(c *ui.Context, p theme.Palette) {
	logs := a.eng.MCPActivity()
	sockPath := ipc.SocketPath(a.eng.RootDir())
	sessionAllowed := a.eng.MCPSessionAllowed()
	activeTool := a.eng.CurrentAgentTool()
	mcpURL := a.effectiveMCPGatewayURL()
	sseURL := a.effectiveMCPSSEURL()
	gwLive := a.mcpGateway != nil && a.mcpGateway.Port() > 0
	winCount := 1
	if a.mcpGateway != nil && a.mcpGateway.Registry() != nil {
		if n := a.mcpGateway.Registry().Count(); n > 0 {
			winCount = n
		}
	}
	clients := a.mcpClientStatuses(false)

	filteredLogs := make([]engine.MCPCallRecord, 0, len(logs))
	for _, rec := range logs {
		switch a.mcpLogSourceFilter {
		case "external":
			if isBuiltinMCPSource(rec.Source) {
				continue
			}
		case "builtin":
			if !isBuiltinMCPSource(rec.Source) {
				continue
			}
		}
		filteredLogs = append(filteredLogs, rec)
	}

	ui.Row(c).Grow(1).FillWidth().AlignItems(ui.Stretch).Children(func() {
		// Left Column: Global Gateway, 4-Client 1-Click Installer & Security Policy
		ui.Scroll(c).Width(364).Shrink(0).FillHeight().Background(p.GroupBg).
			BorderWidth(0, 1, 0, 0).BorderColor(p.Border).Children(func() {
			ui.Column(c).FillWidth().Children(func() {
				// Status Header
				ui.Row(c).Padding(10, 12).Gap(6).AlignItems(ui.Center).
					BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
					dotCol := p.AIViolet
					if gwLive {
						dotCol = p.Success
					}
					ui.Box(c).Width(7).Height(7).Radius(3.5).Background(dotCol)
					ui.Text(c, "Passenger MCP 网关").FontSize(12).Bold().TextColor(p.Text).Grow(1)
					if gwLive {
						ui.Row(c).Height(18).Padding(0, 6).Center().Radius(9).Background(p.Success.Alpha(0.15)).Children(func() {
							ui.Textf(c, "%d 窗口", winCount).FontSize(10).Bold().TextColor(p.Success).SingleLine()
						})
					}
					if wincPillBtn(c, p, "mcp-open-settings", "安全设置", false) {
						a.openSettings("mcp")
					}
				})

				// Global Multi-Window HTTP/SSE Endpoint Section
				ui.Column(c).FillWidth().Padding(10, 12).Gap(5).
					BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
						ui.Text(c, "全局 MCP 入口（多项目自动路由）").FontSize(10.5).Bold().TextColor(p.TextDim).Grow(1)
						if gwLive {
							ui.Text(c, "● 运行中").FontSize(10).Bold().TextColor(p.Success)
						}
					})
					ui.Text(c, mcpURL).FontSize(11.5).Bold().TextColor(p.Accent).SingleLine().Ellipsis("…")
					ui.Text(c, "SSE 兼容: "+sseURL).FontSize(10).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
					ui.Text(c, "一次注册、全部项目通用：自动按文件路径或当前聚焦窗口路由，亦可通过 workspace_windows / workspace_select 切换。").
						FontSize(10).TextColor(p.TextDim)
					ui.Row(c).Gap(6).Padding(4, 0, 0, 0).Wrap().Children(func() {
						if wincPillBtn(c, p, "mcp-copy-json", "复制配置 JSON", true) {
							c.WriteClipboard(a.mcpClientConfigJSON())
							a.statusMsg = "已复制全局 MCP 配置 JSON 到剪贴板"
						}
						if wincPillBtn(c, p, "mcp-copy-url", "复制 URL", false) {
							c.WriteClipboard(mcpURL)
							a.statusMsg = "已复制 " + mcpURL
						}
					})
				})

				// 4-Client 1-Click Registration Matrix
				ui.Column(c).FillWidth().Padding(10, 12).Gap(6).
					BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
						ui.Text(c, "外部 AI 客户端一键接入").FontSize(10.5).Bold().TextColor(p.TextDim).Grow(1)
						if wincPillBtn(c, p, "mcp-refresh-clients", "刷新状态", false) {
							a.mcpClientStatuses(true)
						}
					})
					for _, st := range clients {
						client := st
						ui.Row(c.Key("mcp-cli-"+client.ID)).FillWidth().Padding(4, 6).Gap(6).
							AlignItems(ui.Center).Radius(theme.RadiusRow).Background(p.CardBg.Alpha(0.65)).
							BorderWidth(1).BorderColor(p.Border.Alpha(0.7)).Children(func() {
							dotCol := p.TextDim
							badgeTxt := "未接入"
							badgeCol := p.TextMuted
							if client.MatchesCurrent {
								dotCol = p.Success
								badgeTxt = "已接入"
								badgeCol = p.Success
							} else if client.Registered {
								dotCol = p.Warning
								badgeTxt = "旧配置"
								badgeCol = p.Warning
							}
							ui.Box(c).Width(6).Height(6).Radius(3).Background(dotCol).Shrink(0)
							ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
								ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
									ui.Text(c, client.Name).FontSize(11).Bold().TextColor(p.Text).SingleLine()
									ui.Text(c, badgeTxt).FontSize(10).Bold().TextColor(badgeCol).SingleLine()
								})
								sub := client.ConfigPath
								if client.Registered && !client.MatchesCurrent && client.CurrentDetail != "" {
									sub = "当前: " + client.CurrentDetail
								}
								ui.Text(c, sub).FontSize(9.5).TextColor(p.TextDim).SingleLine().Ellipsis("…")
							})
							if client.MatchesCurrent {
								if wincPillBtn(c, p, "mcp-uninst-"+client.ID, "移除", false) {
									if path, err := a.uninstallMCPConfig(client.ID); err != nil {
										a.statusMsg = fmt.Sprintf("移除 %s 配置失败: %v", client.Name, err)
									} else {
										a.statusMsg = fmt.Sprintf("已从 %s 移除 Gode MCP", path)
									}
								}
							} else {
								btnLbl := "一键接入"
								primary := !client.Registered
								if client.Registered {
									btnLbl = "更新"
									primary = true
								}
								if wincPillBtn(c, p, "mcp-inst-"+client.ID, btnLbl, primary) {
									if path, err := a.installMCPConfig(client.ID); err != nil {
										a.statusMsg = fmt.Sprintf("写入 %s 配置失败: %v", client.Name, err)
									} else {
										a.statusMsg = fmt.Sprintf("已注册全局 Gode MCP 到 %s", path)
									}
								}
							}
						})
					}
				})

				// Permission Policy Section
				ui.Column(c).FillWidth().Padding(10, 12).Gap(6).
					BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Children(func() {
						ui.Text(c, "外部客户端权限策略").FontSize(10.5).Bold().TextColor(p.TextDim).Grow(1)
						badgeTxt := a.cfg.MCPMode
						badgeCol := p.AIViolet
						if sessionAllowed {
							badgeTxt = "本次会话已全部放行"
							badgeCol = p.Success
						} else if strings.EqualFold(a.cfg.MCPMode, "Auto") {
							badgeTxt = "自动放行 (Auto)"
							badgeCol = p.Warning
						} else if strings.EqualFold(a.cfg.MCPMode, "Deny") {
							badgeTxt = "全部拒绝 (Deny)"
							badgeCol = p.Error
						} else {
							badgeTxt = "按次询问 (Ask)"
						}
						ui.Text(c, badgeTxt).FontSize(10.5).Bold().TextColor(badgeCol)
					})
					ui.Text(c, "仅作用于外部客户端；内置 AI 侧栏通过内部令牌直连网关，走侧栏独立审批策略。").
						FontSize(10).TextColor(p.TextDim)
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

				// Tool Categories & Legacy Socket Diagnostics
				ui.Column(c).FillWidth().Padding(10, 12).Gap(4).Children(func() {
					ui.Text(c, "已注册 41 个 Go / IDE / Git MCP 工具").FontSize(10.5).Bold().TextColor(p.TextDim)
					ui.Text(c, "多窗口路由 2 · Workspace 10 · gopls LSP 12 · Delve Debug 7 · Go Tools 4 · Git 6").FontSize(10.5).TextColor(p.TextMuted)
					ui.Text(c, "Stdio Socket: "+sockPath).FontSize(9.5).TextColor(p.TextDim).SingleLine().Ellipsis("…")
				})
			})
		})

		// Right Column: Live Unified MCP Activity Stream (External + Built-in AI)
		ui.Column(c).Grow(1).MinWidth(0).FillHeight().Children(func() {
			ui.Row(c).Height(30).Padding(0, 10).Gap(8).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Textf(c, "实时 MCP 工具调用日志 (%d)", len(filteredLogs)).FontSize(11).Bold().TextColor(p.TextMuted).Grow(1)
				if activeTool != "" {
					ui.Text(c, "● 正在执行: "+activeTool).FontSize(11).Bold().TextColor(p.AIViolet)
				}
				// Source filter pills: All / External / Built-in
				for _, opt := range []struct{ id, label string }{
					{"", "全部"},
					{"external", "外部"},
					{"builtin", "内置"},
				} {
					active := a.mcpLogSourceFilter == opt.id
					btn := ui.Row(c.Key("mcplog-filter-"+opt.id)).Height(20).Padding(0, 7).Center().
						Radius(4).Cursor(ui.CursorPointer)
					if active {
						btn.Background(p.AccentFill.Alpha(0.20))
					} else if btn.Hovered() {
						btn.Background(p.Hover)
					}
					btn.Children(func() {
						col := p.TextMuted
						if active {
							col = p.Accent
						}
						t := ui.Text(c, opt.label).FontSize(10.5).TextColor(col).SingleLine()
						if active {
							t.Bold()
						}
					})
					if btn.Clicked() {
						a.mcpLogSourceFilter = opt.id
					}
				}
			})
			if len(filteredLogs) == 0 {
				ui.Column(c).Grow(1).Center().Gap(6).Children(func() {
					theme.DrawIcon(c, theme.IconAI, 22, p.TextDim)
					ui.Text(c, "尚无 MCP 工具调用记录").FontSize(12.5).Bold().TextColor(p.TextMuted)
					ui.Text(c, "在左侧一键接入 Claude Code / Codex / Cursor / Antigravity，或使用内置 AI 侧栏即可实时查看工具审计日志。").
						FontSize(11.5).TextColor(p.TextDim)
				})
				return
			}
			ui.Scroll(c).Grow(1).FillWidth().Children(func() {
				ui.Column(c).Padding(6, 10).Gap(3).Children(func() {
					for i, rec := range filteredLogs {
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
	srcCol := p.AIViolet
	if isBuiltinMCPSource(rec.Source) {
		srcCol = p.Accent
	}
	srcLbl := mcpSourceLabel(rec.Source)

	row := ui.Row(c.Key(fmt.Sprintf("mcplog-%d-%s", idx, rec.Time))).Height(26).Padding(0, 8).Gap(6).
		AlignItems(ui.Center).Radius(theme.RadiusRow)
	if row.Hovered() {
		row.Background(p.Hover)
	}
	row.Children(func() {
		ui.Text(c, rec.Time).FontSize(10.5).TextColor(p.TextDim).Width(56)
		ui.Row(c).Width(48).Height(18).Center().Radius(4).Background(statusCol.Alpha(0.15)).Children(func() {
			ui.Text(c, statusLbl).FontSize(9.5).Bold().TextColor(statusCol)
		})
		ui.Row(c).Height(18).Padding(0, 6).Center().Radius(4).Background(srcCol.Alpha(0.13)).Shrink(0).Children(func() {
			ui.Text(c, srcLbl).FontSize(9.5).Bold().TextColor(srcCol).SingleLine()
		})
		ui.Text(c, rec.Tool).FontSize(11.5).Bold().TextColor(p.AIViolet).Width(168).SingleLine().Ellipsis("…")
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
			line := fmt.Sprintf("[%s] [%s] %s %s (%dms) %s", rec.Time, srcLbl, rec.Status, rec.Tool, rec.DurationMs, rec.Args)
			c.WriteClipboard(line)
			a.statusMsg = "已复制审计日志"
		}
	})
}

func (a *App) mcpClientConfigJSON() string {
	return mcpserver.ClientConfigSnippetJSON(a.effectiveMCPGatewayURL())
}

func (a *App) installMCPConfig(client string) (string, error) {
	path, err := mcpserver.InstallMCPClient(a.mcpHomeDirOverride, client, a.effectiveMCPGatewayURL())
	a.mcpClientStatuses(true)
	return path, err
}

func (a *App) uninstallMCPConfig(client string) (string, error) {
	path, err := mcpserver.UninstallMCPClient(a.mcpHomeDirOverride, client)
	a.mcpClientStatuses(true)
	return path, err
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
