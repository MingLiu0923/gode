package ui

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"gode/internal/config"
	"gode/internal/keymap"
	"gode/internal/theme"
)

type settingsNavItem struct {
	id    string
	label string
}

var settingsNavItems = []settingsNavItem{
	{id: "general", label: "通用"},
	{id: "appearance", label: "外观与主题"},
	{id: "editor", label: "编辑器与字体"},
	{id: "golsp", label: "Go & 语言服务器"},
	{id: "debug", label: "调试与终端"},
	{id: "git", label: "Git 版本控制"},
	{id: "mcp", label: "MCP 与安全"},
	{id: "keymap", label: "快捷键 (IDEA 导入)"},
	{id: "about", label: "关于 Gode 与更新"},
}

func (a *App) openSettings(page string) {
	if page != "" {
		a.settingsPage = page
	}
	if a.settingsPage == "" {
		a.settingsPage = "general"
	}
	a.settingsOpen = true
	a.editingActionID = ""
}

func (a *App) persistSettings() {
	a.bindings = keymap.Resolve(a.cfg.KeymapPreset, a.cfg.KeymapOverrides)
	if a.eng != nil {
		a.eng.SetMCPPolicy(a.cfg.MCPMode, a.eng.MCPSessionAllowed())
	}
	_ = config.Save(a.cfgPath, a.cfg)
}

func (a *App) settingsModal(c *ui.Context, p theme.Palette) {
	if !a.settingsOpen {
		return
	}
	wincDialog(c, p, &a.settingsOpen, 820, 560, true, func() {
		ui.Row(c).Fill().Children(func() {
			// Left Category Navigation Rail
			ui.Column(c).Width(196).FillHeight().Padding(12, 8).Gap(2).Background(p.GroupBg).
				BorderWidth(0, 1, 0, 0).BorderColor(p.Border).Children(func() {
				ui.Text(c, "设置 · Settings").FontSize(11).Bold().TextColor(p.TextDim).Padding(4, 10, 8, 10)
				for _, item := range settingsNavItems {
					active := a.settingsPage == item.id
					row := ui.Row(c.Key("setnav:"+item.id)).Height(30).Padding(0, 10).AlignItems(ui.Center).Radius(theme.RadiusRow)
					if active {
						row.Background(p.Selected)
					} else if row.Hovered() {
						row.Background(p.Hover)
					}
					row.Children(func() {
						txt := ui.Text(c, item.label).FontSize(12).Grow(1)
						if active {
							txt.Bold().TextColor(p.Text)
						} else {
							txt.TextColor(p.TextMuted)
						}
						if item.id == "about" && (a.updateResult.HasUpdate || a.updateNeedsRelaunch) {
							ui.Box(c).Width(7).Height(7).Radius(3.5).Background(p.Accent)
						}
					})
					if row.Clicked() {
						a.settingsPage = item.id
						a.editingActionID = ""
					}
				}
				ui.Box(c).Grow(1)
				ui.Text(c, "配置已实时保存至").FontSize(10).TextColor(p.TextDim).Padding(0, 8)
				ui.Text(c, "~/.config/gode/settings.json").FontSize(10).TextColor(p.TextMuted).Padding(0, 8)
			})

			// Right Settings Content Column
			ui.Column(c).Grow(1).FillHeight().Children(func() {
				// Header
				pageTitle := "通用"
				for _, it := range settingsNavItems {
					if it.id == a.settingsPage {
						pageTitle = it.label
						break
					}
				}
				ui.Row(c).Height(46).Padding(0, 16).Gap(8).AlignItems(ui.Center).
					BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
					ui.Text(c, pageTitle).FontSize(14).Bold().TextColor(p.Text).Grow(1)
					if a.settingsPage == "keymap" {
						ui.SearchField(c, &a.settingsFilter).Width(190).Placeholder("搜索快捷键或动作...")
					}
					if wincIconBtn(c, p, "set-close", theme.IconClose, 24, false, false, "关闭 (Esc)") {
						a.settingsOpen = false
					}
				})

				// Scrollable page body
				ui.Scroll(c).Grow(1).FillWidth().Children(func() {
					ui.Column(c).Padding(16, 18).Gap(14).FillWidth().Children(func() {
						switch a.settingsPage {
						case "general":
							a.settingsGeneralPage(c, p)
						case "appearance":
							a.settingsAppearancePage(c, p)
						case "editor":
							a.settingsEditorPage(c, p)
						case "golsp":
							a.settingsGoLSPPage(c, p)
						case "debug":
							a.settingsDebugPage(c, p)
						case "git":
							a.settingsGitPage(c, p)
						case "mcp":
							a.settingsMCPPage(c, p)
						case "keymap":
							a.settingsKeymapPage(c, p)
						case "about":
							a.settingsAboutPage(c, p)
						}
					})
				})
			})
		})
	})
}

func settingsCard(c *ui.Context, p theme.Palette, title string, body func()) {
	ui.Column(c).Gap(6).FillWidth().Children(func() {
		ui.Text(c, title).FontSize(11).Bold().TextColor(p.TextDim)
		ui.Column(c).FillWidth().Background(p.CardBg).Radius(theme.RadiusBar).
			BorderWidth(1).BorderColor(p.Border).Children(body)
	})
}

func (a *App) settingsSwitchRow(c *ui.Context, p theme.Palette, key, title, desc string, val *bool, last bool) {
	bw := float32(1)
	if last {
		bw = 0
	}
	prev := *val
	ui.Row(c.Key("swrow:"+key)).Padding(10, 12).Gap(12).AlignItems(ui.Center).
		BorderWidth(0, 0, bw, 0).BorderColor(p.Border).Children(func() {
		ui.Column(c).Grow(1).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(12.5).TextColor(p.Text)
			ui.Text(c, desc).FontSize(11).TextColor(p.TextMuted)
		})
		ui.Switch(c, val).Label(title)
	})
	if *val != prev {
		a.persistSettings()
	}
}

func (a *App) settingsGeneralPage(c *ui.Context, p theme.Palette) {
	settingsCard(c, p, "工作区与启动", func() {
		ui.Row(c).Padding(10, 12).Gap(12).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, "当前项目根目录").FontSize(12.5).TextColor(p.Text)
				ui.Text(c, a.eng.RootDir()).FontSize(11).TextColor(p.TextMuted)
			})
			if wincPillBtn(c, p, "gen-refresh", "刷新索引", false) {
				a.refreshFiles()
				a.statusMsg = "已刷新工作区文件索引"
			}
		})
		a.settingsSwitchRow(c, p, "gen-follow", "开启 Passenger「跟随 Agent 视角」", "外部 AI Agent 通过 MCP 打开文件或触发断点时自动同步视图", &a.cfg.FollowAgent, true)
	})

	settingsCard(c, p, "默认偏好快捷入口", func() {
		ui.Row(c).Padding(10, 12).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, "快速配置外观与 IDEA 快捷键").FontSize(12.5).TextColor(p.Text)
				ui.Textf(c, "当前主题：%s · 快捷键方案：%s", string(a.cfg.Theme), keymap.PresetName(a.cfg.KeymapPreset)).FontSize(11).TextColor(p.TextMuted)
			})
			if wincPillBtn(c, p, "gen-go-theme", "切换主题", false) {
				a.settingsPage = "appearance"
			}
			if wincPillBtn(c, p, "gen-go-keymap", "导入 IDEA 快捷键", true) {
				a.settingsPage = "keymap"
			}
		})
	})
}

func (a *App) settingsAppearancePage(c *ui.Context, p theme.Palette) {
	settingsCard(c, p, "Winc 岛式主题（点击实时切换并持久化）", func() {
		ui.Column(c).Padding(12).Gap(8).FillWidth().Children(func() {
			for _, pr := range theme.AllPresets() {
				selected := a.cfg.Theme == pr.ID
				card := ui.Row(c.Key("theme:"+string(pr.ID))).Padding(9, 12).Gap(10).AlignItems(ui.Center).
					Radius(theme.RadiusTab).BorderWidth(1)
				if selected {
					card.Background(p.Selected).BorderColor(p.Accent)
				} else {
					card.Background(p.GroupBg).BorderColor(p.Border)
					if card.Hovered() {
						card.Background(p.Hover)
					}
				}
				card.Children(func() {
					// 3-dot Winc palette swatch preview
					ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
						ui.Box(c).Width(14).Height(14).Radius(4).Background(pr.SwatchA).BorderWidth(1).BorderColor(p.Border)
						ui.Box(c).Width(14).Height(14).Radius(4).Background(pr.SwatchB).BorderWidth(1).BorderColor(p.Border)
						ui.Box(c).Width(14).Height(14).Radius(4).Background(pr.SwatchC)
					})
					ui.Column(c).Grow(1).Gap(1).Children(func() {
						ui.Text(c, pr.Name).FontSize(12.5).Bold().TextColor(p.Text)
						ui.Text(c, pr.Sub).FontSize(11).TextColor(p.TextMuted)
					})
					if selected {
						ui.Text(c, "✓ 当前使用").FontSize(11).Bold().TextColor(p.Accent)
					}
				})
				if card.Clicked() {
					a.cfg.Theme = pr.ID
					a.persistSettings()
					a.statusMsg = "已切换主题: " + pr.Name
				}
			}
		})
	})

	settingsCard(c, p, "界面布局", func() {
		a.settingsSwitchRow(c, p, "app-dock-r", "底部面板停靠到右侧", "参考 Winc，在宽屏显示器上将调试/终端/Git 面板移至右侧浮岛", &a.cfg.PanelDockRight, false)
		a.settingsSwitchRow(c, p, "app-codelens", "Go 测试函数行间 ▶ Run / Debug 按钮", "在 *_test.go 的每个 Test / Benchmark 函数上方渲染交互式快捷运行块", &a.cfg.TestCodeLens, true)
	})
}

func (a *App) settingsEditorPage(c *ui.Context, p theme.Palette) {
	settingsCard(c, p, "字体与排版", func() {
		// Font family selector
		ui.Row(c).Padding(10, 12).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, "代码字体").FontSize(12.5).TextColor(p.Text)
				ui.Text(c, "等宽编程字体，实时应用于编辑区与 Diff 视图").FontSize(11).TextColor(p.TextMuted)
			})
			for _, fam := range []string{"JetBrains Mono", "SF Mono", "Menlo"} {
				if wincPillBtn(c, p, "ff:"+fam, fam, a.cfg.FontFamily == fam) {
					a.cfg.FontFamily = fam
					a.persistSettings()
				}
			}
		})
		// Font size stepper
		ui.Row(c).Padding(10, 12).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, "代码字号 (px)").FontSize(12.5).TextColor(p.Text)
				ui.Text(c, "实时生效并持久化保存").FontSize(11).TextColor(p.TextMuted)
			})
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				if wincPillBtn(c, p, "fs-dec", "−", false) && a.cfg.FontSize > 10 {
					a.cfg.FontSize -= 0.5
					a.persistSettings()
				}
				ui.Textf(c, "%.1f", a.cfg.FontSize).FontSize(12).Bold().TextColor(p.Text)
				if wincPillBtn(c, p, "fs-inc", "+", false) && a.cfg.FontSize < 22 {
					a.cfg.FontSize += 0.5
					a.persistSettings()
				}
			})
		})
		a.settingsSwitchRow(c, p, "ed-sticky", "粘滞滚动 (Sticky Scroll)", "滚动长 Go 函数时顶部吸顶显示外层 func / type 声明", &a.cfg.StickyScroll, false)
		a.settingsSwitchRow(c, p, "ed-autofollow", "文件树自动跟随当前文件", "跳转定义、切换标签或快速打开文件时自动展开并滚动侧栏定位到目标文件", &a.cfg.AutoFollowTree, false)
		a.settingsSwitchRow(c, p, "ed-wrap", "自动折行 (Soft Wrap)", "长代码行按窗口宽度自动折行显示", &a.cfg.SoftWrap, true)
	})
}

func (a *App) settingsGoLSPPage(c *ui.Context, p theme.Palette) {
	settingsCard(c, p, "Go 一等公民策略（参考 GoLand）", func() {
		a.settingsSwitchRow(c, p, "go-mod", "vendor 不一致时自动降级 -mod=readonly", "无缝打开带过期 vendor/ 的企业仓库（如 harbor）", &a.cfg.AutoModReadonly, false)
		a.settingsSwitchRow(c, p, "go-impl", "接口智能直达具体实现", "⌘B / ⌘Click 命中的是 Go interface 时自动跳过接口层直达唯一生产实现", &a.cfg.SmartJumpImpl, false)
		a.settingsSwitchRow(c, p, "go-inlay", "行内参数名与类型提示 (gopls Inlay Hints)", "在函数实参和短变量声明处显示编译器推断的参数名与类型", &a.cfg.InlayHints, false)
		a.settingsSwitchRow(c, p, "go-errlens", "行尾内联编译报错提示 (Error Lens)", "直接在报错行尾渲染错误摘要，配合 F2 / ⇧F2 快速跳转", &a.cfg.ErrorLens, false)
		a.settingsSwitchRow(c, p, "go-fmt", "保存时自动格式化与整理 imports", "等价于 GoLand Save Actions", &a.cfg.FmtOnSave, true)
	})
	settingsCard(c, p, "当前语言服务器状态", func() {
		ui.Row(c).Padding(10, 12).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, "gopls").FontSize(12.5).Bold().TextColor(p.Text)
				ui.Text(c, "Go 官方语言服务器（纯 Go JSON-RPC 2.0）").FontSize(11).TextColor(p.TextMuted)
			})
			ui.Text(c, a.eng.LSPStatus()).FontSize(11.5).Bold().TextColor(p.Success)
		})
	})
}

func (a *App) settingsDebugPage(c *ui.Context, p theme.Palette) {
	settingsCard(c, p, "Delve DAP 调试器与终端", func() {
		a.settingsSwitchRow(c, p, "dbg-inline", "暂停行尾内联显示变量值 (Inline Values)", "如 GoLand 一样在暂停行尾显示局部变量实时值", &a.cfg.InlineDebugVars, false)
		a.settingsSwitchRow(c, p, "dbg-dock", "调试与终端面板停靠在右侧", "关闭时停靠在编辑器下方", &a.cfg.PanelDockRight, true)
	})
}

func (a *App) settingsGitPage(c *ui.Context, p theme.Palette) {
	settingsCard(c, p, "Git 差异与追溯（参考 Winc / IDEA）", func() {
		ui.Row(c).Padding(10, 12).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, "默认 Diff 视图布局").FontSize(12.5).TextColor(p.Text)
				ui.Text(c, "并排分栏（Winc 贝塞尔丝带）或单栏统一").FontSize(11).TextColor(p.TextMuted)
			})
			if wincPillBtn(c, p, "git-split", "并排分栏", a.cfg.DiffStyle == "split") {
				a.cfg.DiffStyle = "split"
				a.diffLayout = 0
				a.persistSettings()
			}
			if wincPillBtn(c, p, "git-uni", "单栏统一", a.cfg.DiffStyle == "unified") {
				a.cfg.DiffStyle = "unified"
				a.diffLayout = 1
				a.persistSettings()
			}
		})
		a.settingsSwitchRow(c, p, "git-ib", "行内当前行末尾显示完整 Git Blame", "显示作者 · 时间 · 提交说明", &a.cfg.InlineBlame, false)
		a.settingsSwitchRow(c, p, "git-gb", "精简 Git Blame 提示（仅作者与时间）", "开启后隐藏提交说明，仅在当前行尾显示作者与相对时间", &a.cfg.GutterBlame, true)
	})
}

func (a *App) settingsMCPPage(c *ui.Context, p theme.Palette) {
	settingsCard(c, p, "Passenger 风格 AI 原生 MCP 网关", func() {
		ui.Row(c).Padding(10, 12).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, "写文件与启动调试权限策略").FontSize(12.5).TextColor(p.Text)
				ui.Text(c, "只读 LSP / 诊断查询始终静默放行；Ask 模式会弹出审批窗口并支持「本次会话全部允许」").FontSize(11).TextColor(p.TextMuted)
			})
			if wincPillBtn(c, p, "mcp-ask", "Ask (推荐)", a.cfg.MCPMode == "Ask") {
				a.cfg.MCPMode = "Ask"
				a.persistSettings()
			}
			if wincPillBtn(c, p, "mcp-auto", "Auto 自动放行", a.cfg.MCPMode == "Auto") {
				a.cfg.MCPMode = "Auto"
				a.persistSettings()
			}
		})
		a.settingsSwitchRow(c, p, "mcp-follow", "跟随 Agent 视角", "Agent 调用 editor_open / debug_launch 时同步切换当前窗口焦点", &a.cfg.FollowAgent, true)
	})
}

func (a *App) settingsKeymapPage(c *ui.Context, p theme.Palette) {
	// 1. JetBrains IDEA / GoLand XML Importer Banner
	ui.Column(c).FillWidth().Padding(12).Gap(8).Background(p.AccentFill.Alpha(0.11)).Radius(theme.RadiusBar).
		BorderWidth(1).BorderColor(p.Accent.Alpha(0.4)).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, "从 IntelliJ IDEA / GoLand 导入快捷键 (.xml)").FontSize(13).Bold().TextColor(p.Text)
				ui.Text(c, "自动解析 ~/Library/Application Support/JetBrains/GoLand*/keymaps/*.xml 中的 <action> 绑定").FontSize(11).TextColor(p.TextMuted)
			})
			if wincPillBtn(c, p, "km-scan-goland", "自动扫描本机 GoLand / IDEA", true) {
				a.scanAndImportJetBrainsKeymaps()
			}
		})

		// Discovered local JetBrains keymap XML files (clickable chips)
		if len(a.discoveredKeymaps) > 0 {
			ui.Column(c).Gap(4).Children(func() {
				ui.Textf(c, "已在本机发现 %d 个 JetBrains 键位文件（点击任意一个导入）：", len(a.discoveredKeymaps)).FontSize(11).TextColor(p.TextMuted)
				for i, path := range a.discoveredKeymaps {
					if i >= 4 {
						break
					}
					short := filepath.Base(filepath.Dir(filepath.Dir(path))) + "/" + filepath.Base(path)
					if wincPillBtn(c, p, "km-disc:"+path, "导入 "+short, false) {
						a.importIdeaXMLPath(path)
					}
				}
			})
		}

		// Manual XML path import row
		ui.Row(c).Gap(6).AlignItems(ui.Center).FillWidth().Children(func() {
			ui.TextInput(c, &a.ideaXMLPathInput).Grow(1).Placeholder("输入任意 JetBrains keymap .xml 绝对路径...")
			if wincPillBtn(c, p, "km-import-path", "导入指定 XML", false) && strings.TrimSpace(a.ideaXMLPathInput) != "" {
				a.importIdeaXMLPath(strings.TrimSpace(a.ideaXMLPathInput))
			}
		})

		if a.ideaImportNote != "" {
			ui.Text(c, "✓ "+a.ideaImportNote).FontSize(11).TextColor(p.Success)
		}
		if a.ideaImportErr != "" {
			ui.Text(c, "⚠ "+a.ideaImportErr).FontSize(11).TextColor(p.Error)
		}
	})

	// 2. Preset selector & Reset
	ui.Row(c).Gap(6).AlignItems(ui.Center).FillWidth().Children(func() {
		ui.Text(c, "内置方案：").FontSize(12).TextColor(p.TextMuted)
		for _, pr := range keymap.Presets() {
			if wincPillBtn(c, p, "kmp:"+pr.ID, pr.Name, a.cfg.KeymapPreset == pr.ID) {
				a.cfg.KeymapPreset = pr.ID
				a.cfg.KeymapOverrides = map[string]string{}
				a.cfg.KeymapImportSrc = ""
				a.ideaImportNote = ""
				a.ideaImportErr = ""
				a.persistSettings()
				a.statusMsg = "已切换快捷键方案: " + pr.Name
			}
		}
		ui.Box(c).Grow(1)
		if len(a.cfg.KeymapOverrides) > 0 {
			if wincPillBtn(c, p, "km-reset", "清除自定义覆盖", false) {
				a.cfg.KeymapOverrides = map[string]string{}
				a.ideaImportNote = ""
				a.persistSettings()
			}
		}
	})

	// 3. Keymap bindings table with live conflict detection & inline editing
	conflicts := keymap.FindConflicts(a.bindings)
	filter := strings.ToLower(strings.TrimSpace(a.settingsFilter))
	settingsCard(c, p, fmt.Sprintf("快捷键列表（共 %d 项，点击右侧胶囊可修改）", len(a.bindings)), func() {
		for idx, b := range a.bindings {
			if filter != "" &&
				!strings.Contains(strings.ToLower(b.Label), filter) &&
				!strings.Contains(strings.ToLower(string(b.ID)), filter) &&
				!strings.Contains(strings.ToLower(b.Stroke), filter) {
				continue
			}
			isConflict := len(conflicts[b.Stroke]) > 1
			isEditing := a.editingActionID == string(b.ID)
			bw := float32(1)
			if idx == len(a.bindings)-1 {
				bw = 0
			}
			ui.Row(c.Key("kmb:"+string(b.ID))).Padding(8, 12).Gap(10).AlignItems(ui.Center).
				BorderWidth(0, 0, bw, 0).BorderColor(p.Border).Children(func() {
				ui.Column(c).Grow(1).Gap(1).Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, b.Label).FontSize(12).TextColor(p.Text)
						ui.Text(c, b.Category).FontSize(10).TextColor(p.TextDim)
					})
					ui.Text(c, "IDEA Action ID: "+string(b.ID)).FontSize(10).TextColor(p.TextDim)
					if isConflict {
						ui.Text(c, "⚠ 存在键位冲突，请修改为其他组合键").FontSize(10.5).TextColor(p.Error)
					}
				})

				if isEditing {
					ui.TextInput(c, &a.editingStrokeText).Width(100).AutoFocus().Placeholder("如 ⌘B 或 ⇧⌘F")
					if wincPillBtn(c, p, "km-save:"+string(b.ID), "保存", true) {
						s := strings.TrimSpace(a.editingStrokeText)
						if _, _, ok := keymap.ParseStroke(s); ok {
							if a.cfg.KeymapOverrides == nil {
								a.cfg.KeymapOverrides = map[string]string{}
							}
							a.cfg.KeymapOverrides[string(b.ID)] = s
							a.persistSettings()
							a.editingActionID = ""
							a.statusMsg = fmt.Sprintf("已更新 %s 快捷键为 %s", b.Label, s)
						} else {
							a.ideaImportErr = "无效快捷键格式，请输入如 ⌘B、⇧⌘F、⌥⌘L、F8"
						}
					}
					if wincPillBtn(c, p, "km-cancel:"+string(b.ID), "取消", false) {
						a.editingActionID = ""
					}
				} else {
					pill := ui.Row(c.Key("km-pill:"+string(b.ID))).Height(24).Padding(0, 10).Center().Radius(theme.RadiusRow).
						Background(p.GroupBg).BorderWidth(1)
					if isConflict {
						pill.BorderColor(p.Error)
					} else {
						pill.BorderColor(p.Border)
					}
					if pill.Hovered() {
						pill.Background(p.Hover).BorderColor(p.Accent)
					}
					pill.Children(func() {
						col := p.Text
						if isConflict {
							col = p.Error
						}
						ui.Text(c, b.Stroke).FontSize(11.5).Bold().TextColor(col)
					})
					if pill.Clicked() {
						a.editingActionID = string(b.ID)
						a.editingStrokeText = b.Stroke
						a.ideaImportErr = ""
					}
				}
			})
		}
	})
}

func (a *App) scanAndImportJetBrainsKeymaps() {
	a.ideaImportErr = ""
	found := keymap.DiscoverJetBrainsKeymaps()
	a.discoveredKeymaps = found
	if len(found) == 0 {
		a.cfg.KeymapPreset = "idea"
		a.persistSettings()
		a.ideaImportNote = "本机未找到自定义 JetBrains keymaps/*.xml，已为你切换为内置 GoLand / IDEA (macOS) 完整键位方案；也可在下方输入任意 .xml 路径导入"
		return
	}
	a.importIdeaXMLPath(found[0])
}

func (a *App) importIdeaXMLPath(path string) {
	a.ideaImportErr = ""
	res, err := keymap.ImportIdeaXMLFile(path)
	if err != nil {
		a.ideaImportErr = "导入失败: " + err.Error()
		return
	}
	a.cfg.KeymapPreset = "idea"
	if a.cfg.KeymapOverrides == nil {
		a.cfg.KeymapOverrides = map[string]string{}
	}
	for k, v := range res.Overrides {
		a.cfg.KeymapOverrides[k] = v
	}
	a.cfg.KeymapImportSrc = path
	a.persistSettings()
	a.ideaImportNote = fmt.Sprintf("已从 %s (%s) 解析 %d 条 Action，成功映射并生效 %d 条 Gode 核心快捷键", filepath.Base(path), res.KeymapName, res.TotalActions, res.MappedCount)
	a.statusMsg = fmt.Sprintf("已导入 IDEA 快捷键 (%d 条生效)", res.MappedCount)
}
