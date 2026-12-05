package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"gode/internal/dap"
	"gode/internal/gotools"
	"gode/internal/theme"
)

const (
	bottomGitLog   = 0
	bottomTerminal = 1
	bottomDebug    = 2
	bottomProblems = 3
	bottomTests    = 4
	bottomProfiler = 5
	bottomMCP      = 6
	bottomUsages   = 7
)

type evalHistoryItem struct {
	Expr   string
	Output string
	IsErr  bool
}

type termSession struct {
	id   int
	name string
	term *terminal.Terminal
	err  string
}

func (a *App) spawnTerminalSession(name string) *termSession {
	return a.spawnTerminalSessionInDir(name, a.eng.RootDir())
}

func (a *App) spawnTerminalSessionInDir(name, dir string) *termSession {
	a.nextTermSeq++
	id := a.nextTermSeq
	if dir == "" {
		dir = a.eng.RootDir()
	}
	if name == "" {
		name = fmt.Sprintf("zsh #%d", id)
	}
	sess := &termSession{id: id, name: name}
	term, err := terminal.New(terminal.Options{
		Dir:              dir,
		ShellIntegration: true,
		OnExit: func(int) {
			if a.win != nil {
				a.win.Update(func() {
					a.closeTerminalSession(id)
				})
			}
		},
	})
	if err != nil {
		sess.err = err.Error()
	} else {
		sess.term = term
	}
	a.termSessions = append(a.termSessions, sess)
	a.activeTermID = id
	return sess
}

func (a *App) ensureTerminalSession() *termSession {
	for _, s := range a.termSessions {
		if s.id == a.activeTermID {
			return s
		}
	}
	if len(a.termSessions) > 0 {
		a.activeTermID = a.termSessions[0].id
		return a.termSessions[0]
	}
	return a.spawnTerminalSession("zsh · " + filepath.Base(a.eng.RootDir()))
}

func (a *App) closeTerminalSession(id int) {
	for i, s := range a.termSessions {
		if s.id == id {
			if s.term != nil {
				_ = s.term.Close()
			}
			a.termSessions = append(a.termSessions[:i], a.termSessions[i+1:]...)
			if a.activeTermID == id {
				if len(a.termSessions) > 0 {
					a.activeTermID = a.termSessions[len(a.termSessions)-1].id
				} else {
					a.activeTermID = 0
				}
			}
			return
		}
	}
}

func (a *App) closeOtherTerminals(keepID int) {
	var kept []*termSession
	for _, s := range a.termSessions {
		if s.id == keepID {
			kept = append(kept, s)
		} else if s.term != nil {
			_ = s.term.Close()
		}
	}
	a.termSessions = kept
	a.activeTermID = keepID
}

func (a *App) closeAllTerminals() {
	for _, s := range a.termSessions {
		if s.term != nil {
			_ = s.term.Close()
		}
	}
	a.termSessions = nil
	a.activeTermID = 0
}

// bottomDrawerView renders Winc's floating Dockable Panel Island Card.
func (a *App) bottomDrawerView(c *ui.Context, p theme.Palette) {
	diags, _ := a.eng.Diagnostics(context.Background(), "")
	dbg, _ := a.eng.DebugState(context.Background())

	ui.Column(c).Fill().Background(p.CardBg).Radius(theme.RadiusIsland).
		BorderWidth(1).BorderColor(p.Border).Clip().Children(func() {
		// Compact Winc panel tab header
		ui.Row(c).Height(34).Padding(0, 10).Gap(4).AlignItems(ui.Center).
			BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			tabBtn := func(idx int, label string) {
				b := ui.Row(c.Key("ptab:"+label)).Height(24).Padding(0, 10).Radius(theme.RadiusRow).AlignItems(ui.Center)
				if a.bottomTab == idx {
					b.Background(p.CurrentFile)
				} else if b.Hovered() {
					b.Background(p.Hover)
				}
				b.Children(func() {
					txt := ui.Text(c, label).FontSize(12)
					if a.bottomTab == idx {
						txt.Bold().TextColor(p.Text)
					} else {
						txt.TextColor(p.TextMuted)
					}
				})
				if b.Clicked() {
					a.bottomTab = idx
				}
			}

			gitLogLbl := "Git Log"
			if len(a.gitCommits) > 0 {
				gitLogLbl = fmt.Sprintf("Git Log (%d)", len(a.gitCommits))
			}
			tabBtn(bottomGitLog, gitLogLbl)
			tabBtn(bottomTerminal, "Terminal")
			dbgLabel := "Debug"
			if dbg != nil && dbg.State != "" && dbg.State != "idle" && dbg.State != "exited" {
				dbgLabel = fmt.Sprintf("Debug (%s)", dbg.State)
			}
			tabBtn(bottomDebug, dbgLabel)
			tabBtn(bottomProblems, fmt.Sprintf("Problems (%d)", len(diags)))
			testsLbl := "Tests"
			if rep := a.eng.LastTestReport(); rep != nil {
				testsLbl = fmt.Sprintf("Tests (%d/%d)", rep.Passed, len(rep.Cases))
			}
			tabBtn(bottomTests, testsLbl)
			tabBtn(bottomProfiler, "Profiler (pprof)")
			mcpLogs := a.eng.MCPActivity()
			mcpLbl := "MCP"
			if len(mcpLogs) > 0 {
				mcpLbl = fmt.Sprintf("MCP (%d)", len(mcpLogs))
			}
			tabBtn(bottomMCP, mcpLbl)
			if len(a.usagesItems) > 0 || a.bottomTab == bottomUsages {
				tabBtn(bottomUsages, fmt.Sprintf("Usages (%d)", len(a.usagesItems)))
			}

			ui.Box(c).Grow(1)
			if wincIconBtn(c, p, "panel-dock", theme.IconDockR, 22, a.cfg.PanelDockRight, false, "切换停靠：底部 ↔ 右侧") {
				a.cfg.PanelDockRight = !a.cfg.PanelDockRight
				a.persistSettings()
			}
			if wincIconBtn(c, p, "panel-max", theme.IconMax, 22, a.panelMax, false, "最大化 / 还原面板") {
				a.panelMax = !a.panelMax
			}
			if wincIconBtn(c, p, "panel-close", theme.IconClose, 22, false, false, "隐藏面板 (⌘J)") {
				a.showBottom = false
				a.panelMax = false
			}
		})

		switch a.bottomTab {
		case bottomGitLog:
			a.gitLogPanelView(c, p)
		case bottomTerminal:
			a.terminalPanelView(c, p)
		case bottomDebug:
			a.debugPanelView(c, p, dbg)
		case bottomProblems:
			a.problemsPanelView(c, p, diags)
		case bottomTests:
			a.testsPanelView(c, p)
		case bottomProfiler:
			a.profilerPanelView(c, p)
		case bottomMCP:
			a.mcpPanelView(c, p)
		case bottomUsages:
			a.usagesPanelView(c, p)
		}
	})
}

func (a *App) terminalPanelView(c *ui.Context, p theme.Palette) {
	active := a.ensureTerminalSession()

	ui.Row(c).Grow(1).FillWidth().AlignItems(ui.Stretch).Children(func() {
		// Active Ghostty Terminal View
		ui.Box(c).Grow(1).MinWidth(0).FillHeight().Children(func() {
			if active == nil || active.err != "" {
				msg := "终端暂不可用"
				if active != nil && active.err != "" {
					msg = active.err
				}
				ui.Column(c).Fill().Center().Gap(6).Children(func() {
					ui.Text(c, "终端暂不可用").Bold().TextColor(p.Text)
					ui.Text(c, msg).FontSize(12).TextColor(p.TextMuted)
				})
				return
			}
			if active.term != nil {
				terminal.View(c.Key(fmt.Sprintf("term-%d", active.id)), active.term).Fill()
			}
		})

		// Winc right-hand Multi-Session Terminal Sidebar (view/terminal/tabs.rs)
		ui.Column(c).Width(176).Shrink(0).FillHeight().Background(p.GroupBg).
			BorderWidth(0, 0, 0, 1).BorderColor(p.Border).Children(func() {
			ui.Row(c).Height(28).Padding(0, 8).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Textf(c, "终端会话 (%d)", len(a.termSessions)).FontSize(10.5).Bold().TextColor(p.TextMuted).Grow(1)
				if wincIconBtn(c, p, "term-add", theme.IconPlus, 20, false, false, "新建终端会话") {
					a.spawnTerminalSession("")
				}
			})
			ui.Scroll(c).Grow(1).FillWidth().Children(func() {
				ui.Column(c).Padding(4).Gap(2).Children(func() {
					var closeID int
					for _, s := range a.termSessions {
						sess := s
						cur := sess.id == a.activeTermID
						row := ui.Row(c.Key(fmt.Sprintf("tsess:%d", sess.id))).Height(26).Padding(0, 6).Gap(6).
							AlignItems(ui.Center).Radius(theme.RadiusRow)
						if cur {
							row.Background(p.Selected)
						} else if row.Hovered() {
							row.Background(p.Hover)
						}
						row.Children(func() {
							icCol := p.TextMuted
							if cur {
								icCol = p.GitAdd
							}
							theme.DrawIcon(c, theme.IconTerm, 12, icCol)
							lbl := ui.Text(c, sess.name).FontSize(11.5).Grow(1)
							if cur {
								lbl.Bold().TextColor(p.Text)
							} else {
								lbl.TextColor(p.TextMuted)
							}
							if len(a.termSessions) > 1 {
								cb := ui.Row(c.Key(fmt.Sprintf("tclose:%d", sess.id))).Width(16).Height(16).Center().Radius(4)
								if cb.Hovered() {
									cb.Background(p.Hover)
								}
								cb.Children(func() {
									theme.DrawIcon(c, theme.IconClose, 9, p.TextDim)
								})
								if cb.Clicked() {
									closeID = sess.id
								}
							}
						})
						row.ContextMenu(func(m *ui.Menu) {
							if m.Item("新建终端会话").Chosen() {
								a.spawnTerminalSession("")
							}
							if m.Item("关闭此终端").Disabled(len(a.termSessions) <= 1).Danger().Chosen() {
								closeID = sess.id
							}
							if m.Item("关闭其他终端").Disabled(len(a.termSessions) <= 1).Chosen() {
								a.closeOtherTerminals(sess.id)
							}
						})
						if row.Clicked() && closeID == 0 {
							a.activeTermID = sess.id
						}
					}
					if closeID > 0 {
						a.closeTerminalSession(closeID)
					}
				})
			})
		})
	})
}

func (a *App) debugPanelView(c *ui.Context, p theme.Palette, dbg *dap.Snapshot) {
	if dbg == nil || dbg.State == "" || dbg.State == "idle" {
		ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
			ui.Text(c, "Delve 调试器已就绪（与 MCP 实时共享）").FontSize(13).Bold().TextColor(p.Text)
			ui.Text(c, "点击代码行号设置断点，点击下方启动调试，或直接让 AI Agent 调用 debug_launch。").FontSize(12).TextColor(p.TextMuted)
			ui.Row(c).Gap(8).Children(func() {
				if wincPillBtn(c, p, "dbg-pkg-test", "调试当前包测试 (test)", true) {
					a.launchDebugCurrentPkg("test")
				}
				if wincPillBtn(c, p, "dbg-pkg-main", "调试工作区主程序 (debug)", false) {
					a.launchDebugCurrentPkg("debug")
				}
			})
			ui.Row(c).Gap(6).AlignItems(ui.Center).Padding(4, 0, 0, 0).Children(func() {
				pidInp := ui.TextInput(c, &a.attachPIDInput).Width(130).Placeholder("Attach PID...")
				if (wincPillBtn(c, p, "dbg-attach-pid", "Attach 进程", false) || pidInp.Submitted()) && strings.TrimSpace(a.attachPIDInput) != "" {
					if pid, err := strconv.Atoi(strings.TrimSpace(a.attachPIDInput)); err == nil && pid > 0 {
						a.attachDebugPID(pid)
					} else {
						a.statusMsg = "请输入有效的数字 PID"
					}
				}
			})
		})
		return
	}

	ui.Row(c).Grow(1).FillWidth().AlignItems(ui.Stretch).Children(func() {
		// Column 1: Goroutines + Call Stack
		ui.Column(c).Width(296).Shrink(0).BorderWidth(0, 1, 0, 0).BorderColor(p.Border).Children(func() {
			// Goroutines selector chips (when present)
			if len(dbg.Goroutines) > 0 {
				ui.Column(c).FillWidth().Padding(6, 8).Gap(4).Background(p.GroupBg).
					BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
					ui.Textf(c, "Goroutines (%d)", len(dbg.Goroutines)).FontSize(10.5).Bold().TextColor(p.TextDim)
					ui.Row(c).Gap(4).Wrap().Children(func() {
						limit := len(dbg.Goroutines)
						if limit > 8 {
							limit = 8
						}
						for i := 0; i < limit; i++ {
							g := dbg.Goroutines[i]
							active := g.ID == dbg.StoppedThreadID || (a.selectedGoroutineID != 0 && g.ID == a.selectedGoroutineID)
							chip := ui.Row(c.Key(fmt.Sprintf("gor-%d", g.ID))).Height(20).Padding(0, 6).
								AlignItems(ui.Center).Radius(4)
							if active {
								chip.Background(p.Selected)
							} else if chip.Hovered() {
								chip.Background(p.Hover)
							} else {
								chip.Background(p.CardBg)
							}
							chip.Children(func() {
								lbl := fmt.Sprintf("G%d", g.ID)
								if g.Name != "" {
									short := g.Name
									if len(short) > 18 {
										short = short[:18] + "…"
									}
									lbl = fmt.Sprintf("G%d · %s", g.ID, short)
								}
								txt := ui.Text(c, lbl).FontSize(10)
								if active {
									txt.Bold().TextColor(p.Accent)
								} else {
									txt.TextColor(p.TextMuted)
								}
							})
							if chip.Clicked() {
								gid := g.ID
								gname := g.Name
								a.selectedGoroutineID = gid
								a.selectedFrameID = 0
								a.expandedVars = make(map[int]bool)
								a.varChildren = make(map[int][]dap.Variable)
								a.statusMsg = fmt.Sprintf("正在切换至 Goroutine #%d (%s)...", gid, gname)
								go func() {
									ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
									defer cancel()
									_, err := a.eng.DebugSelectThread(ctx, gid)
									if a.win != nil {
										a.win.Update(func() {
											if err != nil {
												a.statusMsg = "切换 Goroutine 失败: " + err.Error()
											} else {
												a.statusMsg = fmt.Sprintf("已聚焦 Goroutine #%d (%s)", gid, gname)
											}
										})
									}
								}()
							}
						}
					})
				})
			}

			ui.Row(c).Height(26).Padding(0, 10).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Textf(c, "Call Stack (%d)", len(dbg.Stack)).FontSize(11).Bold().TextColor(p.TextMuted)
			})
			ui.Scroll(c).Grow(1).FillWidth().Children(func() {
				ui.Column(c).Padding(4, 6).Gap(2).Children(func() {
					for i, f := range dbg.Stack {
						row := ui.Row(c.Key(fmt.Sprintf("frame-%d-%d", f.ID, i))).Padding(4, 6).Gap(6).Radius(theme.RadiusRow)
						if f.Path == dbg.CurrentPath && f.Line == dbg.CurrentLine {
							row.Background(p.Selected)
						} else if row.Hovered() {
							row.Background(p.Hover)
						}
						row.Children(func() {
							ui.Text(c, f.Name).FontSize(11).Bold().TextColor(p.Text).Grow(1)
							if f.RelPath != "" {
								ui.Textf(c, "%s:%d", filepath.Base(f.RelPath), f.Line).FontSize(11).TextColor(p.TextMuted)
							}
						})
						row.ContextMenu(func(m *ui.Menu) {
							fr := f
							if m.Item("跳转到此栈帧源码").Disabled(fr.Path == "").Chosen() {
								a.pushHistory()
								a.navigateTo(fr.Path, fr.Line, 1)
							}
							if m.Item("复制函数名").Chosen() {
								c.WriteClipboard(fr.Name)
								a.statusMsg = "已复制 " + fr.Name
							}
							if m.Item("复制栈帧位置").Disabled(fr.RelPath == "").Chosen() {
								ref := fmt.Sprintf("%s:%d", fr.RelPath, fr.Line)
								c.WriteClipboard(ref)
								a.statusMsg = "已复制 " + ref
							}
						})
						if row.Clicked() {
							frameID := f.ID
							a.selectedFrameID = frameID
							a.expandedVars = make(map[int]bool)
							a.varChildren = make(map[int][]dap.Variable)
							go func() {
								ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
								defer cancel()
								_, _ = a.eng.DebugSelectFrame(ctx, frameID)
							}()
						}
					}
				})
			})
		})

		// Column 2: Local Variables & Return Values
		ui.Column(c).Grow(1).MinWidth(0).BorderWidth(0, 1, 0, 0).BorderColor(p.Border).Children(func() {
			ui.Row(c).Height(28).Padding(0, 10).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Textf(c, "Variables & Return Values (%d)", len(dbg.Variables)).FontSize(11).Bold().TextColor(p.TextMuted)
			})
			ui.Scroll(c).Grow(1).FillWidth().Children(func() {
				ui.Column(c).Padding(4, 8).Gap(2).Children(func() {
					var drawVar func(v dap.Variable, depth int, keyPrefix string)
					drawVar = func(v dap.Variable, depth int, keyPrefix string) {
						isRet := strings.HasPrefix(v.Name, "~r")
						expandable := v.Ref > 0
						expanded := expandable && a.expandedVars[v.Ref]
						indent := float32(4 + depth*14)
						row := ui.Row(c.Key(keyPrefix)).Padding(2, 4, 2, indent).Gap(6).AlignItems(ui.Center).Radius(theme.RadiusRow)
						if expandable && row.Hovered() {
							row.Background(p.Hover)
						}
						row.Children(func() {
							if expandable {
								chev := theme.IconChevR
								if expanded {
									chev = theme.IconChevD
								}
								theme.DrawIcon(c, chev, 9, p.TextDim)
							} else {
								ui.Box(c).Width(9)
							}
							nameCol := p.Accent
							if isRet {
								nameCol = p.Success
								ui.Text(c, "↩").FontSize(10.5).Bold().TextColor(p.Success)
							}
							ui.Text(c, v.Name).FontSize(11).Bold().TextColor(nameCol)
							ui.Text(c, v.Value).FontSize(11).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							if v.Type != "" {
								ui.Text(c, v.Type).FontSize(10).TextColor(p.TextDim)
							}
						})
						if expandable && row.Clicked() {
							ref := v.Ref
							if a.expandedVars[ref] {
								delete(a.expandedVars, ref)
							} else {
								a.expandedVars[ref] = true
								if _, loaded := a.varChildren[ref]; !loaded {
									go func() {
										ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
										defer cancel()
										children, err := a.eng.DebugExpandVariable(ctx, ref)
										if a.win != nil {
											a.win.Update(func() {
												if err == nil {
													a.varChildren[ref] = children
												}
											})
										}
									}()
								}
							}
						}
						if expanded && depth < 4 {
							children := a.varChildren[v.Ref]
							if len(children) == 0 {
								ui.Text(c, "…").FontSize(10.5).TextColor(p.TextDim).Padding(1, 4, 1, indent+16)
							} else {
								for ci, ch := range children {
									drawVar(ch, depth+1, fmt.Sprintf("%s.%d", keyPrefix, ci))
								}
							}
						}
					}
					for i, v := range dbg.Variables {
						drawVar(v, 0, fmt.Sprintf("var-%d-%s", i, v.Name))
					}
				})
			})
		})

		// Column 3: Eval REPL History & Console Output
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			ui.Row(c).Height(32).Padding(0, 8).Gap(6).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				evInp := ui.TextInput(c, &a.evalInput).Grow(1).Placeholder("输入 Go 表达式求值 (Enter)...")
				if (wincPillBtn(c, p, "dbg-eval-btn", "求值", true) || evInp.Submitted()) && strings.TrimSpace(a.evalInput) != "" {
					expr := strings.TrimSpace(a.evalInput)
					a.evalInput = ""
					a.runDebugEval(expr)
				}
			})
			ui.Scroll(c).Grow(1).FillWidth().Children(func() {
				ui.Column(c).Padding(4, 8).Gap(3).Children(func() {
					for i, item := range a.evalHistory {
						ui.Row(c.Key(fmt.Sprintf("evh-%d", i))).Gap(6).Children(func() {
							ui.Text(c, "> "+item.Expr).FontSize(11).Bold().TextColor(p.Accent)
							outCol := p.GitAdd
							if item.IsErr {
								outCol = p.Error
							}
							ui.Text(c, "=> "+item.Output).FontSize(11).TextColor(outCol).Grow(1)
						})
					}
					if a.evalOutput != "" && len(a.evalHistory) == 0 {
						ui.Text(c, a.evalOutput).FontSize(11).TextColor(p.GitAdd)
					}
					for i, line := range dbg.Output {
						ui.Text(c.Key(i), line).FontSize(11).TextColor(p.TextMuted)
					}
				})
			})
		})
	})
}

func (a *App) problemsPanelView(c *ui.Context, p theme.Palette, diags []engineDiagnostic) {
	if len(diags) == 0 {
		ui.Column(c).Grow(1).Center().Children(func() {
			ui.Text(c, "工作区无诊断问题 ✓").FontSize(12).TextColor(p.TextMuted)
		})
		return
	}
	ui.Scroll(c).Grow(1).FillWidth().Children(func() {
		ui.Column(c).Padding(4, 8).Gap(2).Children(func() {
			for i, d := range diags {
				row := ui.Row(c.Key(i)).Padding(4, 8).Gap(8).AlignItems(ui.Center).Radius(theme.RadiusRow)
				if row.Hovered() {
					row.Background(p.Hover)
				}
				row.Children(func() {
					sevColor := p.TextMuted
					switch d.Severity {
					case "error":
						sevColor = p.Error
					case "warning":
						sevColor = p.Warning
					}
					ui.Text(c, strings.ToUpper(d.Severity)).FontSize(10).Bold().TextColor(sevColor)
					ui.Textf(c, "%s:%d:%d", d.RelPath, d.Line, d.Col).FontSize(11).TextColor(p.TextMuted)
					ui.Text(c, d.Message).FontSize(12).TextColor(p.Text).Grow(1)
				})
				row.ContextMenu(func(m *ui.Menu) {
					diag := d
					if m.Item("跳转到问题位置").Chosen() {
						a.pushHistory()
						a.navigateTo(diag.Path, diag.Line, diag.Col)
					}
					if m.Item("快速修复 / 自动导包").Chosen() {
						a.pushHistory()
						a.navigateTo(diag.Path, diag.Line, diag.Col)
						if tab := a.currentTab(); tab != nil {
							a.openQuickFix(tab.doc, tab.editor.Cursor())
						}
					}
					m.Separator()
					if m.Item("复制诊断信息").Chosen() {
						c.WriteClipboard(diag.Message)
						a.statusMsg = "已复制诊断信息"
					}
					if m.Item("复制 文件:行号").Chosen() {
						ref := fmt.Sprintf("%s:%d", diag.RelPath, diag.Line)
						c.WriteClipboard(ref)
						a.statusMsg = "已复制 " + ref
					}
				})
				if row.Clicked() {
					a.pushHistory()
					a.navigateTo(d.Path, d.Line, d.Col)
				}
			}
		})
	})
}

func (a *App) openQuickOpen() {
	a.quickOpen = true
	a.quickQuery = ""
	a.quickSelIdx = 0
}

func (a *App) quickOpenModal(c *ui.Context, p theme.Palette) {
	wincFloatingCard(c, p, &a.quickOpen, 560, func() {
		ui.Column(c).Height(390).FillWidth().Children(func() {
			var submitted bool
			ui.Row(c).Padding(10, 12).Gap(8).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				prevQ := a.quickQuery
				sf := ui.SearchField(c, &a.quickQuery).Grow(1).AutoFocus().Placeholder("快速打开文件 (支持 文件名:行号)...")
				if sf.Submitted() {
					submitted = true
				}
				if a.quickQuery != prevQ {
					a.quickSelIdx = 0
				}
				ui.Text(c, "ESC").FontSize(10).TextColor(p.TextDim)
			})

			rawQ := strings.TrimSpace(a.quickQuery)
			qPart := rawQ
			jumpLine := 0
			if colon := strings.LastIndexByte(rawQ, ':'); colon > 0 {
				var ln int
				if _, err := fmt.Sscanf(rawQ[colon+1:], "%d", &ln); err == nil && ln > 0 {
					qPart = rawQ[:colon]
					jumpLine = ln
				}
			}
			q := strings.ToLower(qPart)
			matches := make([]string, 0, 30)
			absMap := make(map[string]string, 30)
			for _, f := range a.files {
				if q == "" || fuzzyMatchSubseq(strings.ToLower(f.RelPath), q) {
					matches = append(matches, f.RelPath)
					absMap[f.RelPath] = f.AbsPath
					if len(matches) >= 50 {
						break
					}
				}
			}

			if len(matches) == 0 {
				a.quickSelIdx = 0
			} else if a.quickSelIdx >= len(matches) {
				a.quickSelIdx = 0
			} else if a.quickSelIdx < 0 {
				a.quickSelIdx = len(matches) - 1
			}

			if len(matches) > 0 {
				if c.Shortcut(0, ui.KeyDown) {
					a.quickSelIdx = (a.quickSelIdx + 1) % len(matches)
				}
				if c.Shortcut(0, ui.KeyUp) {
					a.quickSelIdx = (a.quickSelIdx - 1 + len(matches)) % len(matches)
				}
				if submitted || c.Shortcut(0, ui.KeyEnter) {
					target := absMap[matches[a.quickSelIdx]]
					a.quickOpen = false
					a.quickQuery = ""
					a.pushHistory()
					if jumpLine > 0 {
						a.navigateTo(target, jumpLine, 1)
					} else {
						a.openFileTab(target)
					}
					return
				}
			}

			ui.Scroll(c).Grow(1).FillWidth().Children(func() {
				ui.Column(c).Padding(6).Gap(2).Children(func() {
					if len(matches) == 0 {
						ui.Text(c, "未找到匹配文件").FontSize(12).TextColor(p.TextMuted).Padding(12, 10)
						return
					}
					for i, rel := range matches {
						idx := i
						sel := idx == a.quickSelIdx
						row := ui.Row(c.Key(rel)).Height(30).Padding(0, 10).Gap(8).AlignItems(ui.Center).Radius(theme.RadiusRow)
						if sel {
							row.Background(p.Selected)
						} else if row.Hovered() {
							row.Background(p.Hover)
						}
						row.Children(func() {
							theme.DrawFileIcon(c, filepath.Base(rel), p)
							ui.Text(c, filepath.Base(rel)).FontSize(12).Bold().TextColor(p.Text)
							ui.Text(c, filepath.ToSlash(filepath.Dir(rel))).FontSize(11).TextColor(p.TextDim).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							if jumpLine > 0 && sel {
								ui.Textf(c, ":%d", jumpLine).FontSize(10.5).Bold().TextColor(p.Accent)
							}
						})
						if row.Clicked() {
							a.quickOpen = false
							a.quickQuery = ""
							a.pushHistory()
							if jumpLine > 0 {
								a.navigateTo(absMap[rel], jumpLine, 1)
							} else {
								a.openFileTab(absMap[rel])
							}
						}
					}
				})
			})
		})
	})
}

func fuzzyMatchSubseq(text, query string) bool {
	if strings.Contains(text, query) {
		return true
	}
	qi := 0
	for i := 0; i < len(text) && qi < len(query); i++ {
		if text[i] == query[qi] {
			qi++
		}
	}
	return qi == len(query)
}

func (a *App) runMainInTerminal(pkg string) {
	if pkg == "" {
		pkg = "."
	}
	a.showBottom = true
	a.bottomTab = bottomTerminal
	label := "run · " + filepath.Base(pkg)
	if pkg == "." {
		label = "run · " + filepath.Base(a.eng.RootDir())
	}
	sess := a.spawnTerminalSession(label)
	cmd := "go run "
	if strings.Contains(a.eng.LSPStatus(), "-mod=readonly") {
		cmd += "-mod=readonly "
	}
	cmd += pkg + "\n"
	if sess != nil && sess.term != nil {
		go func(t *terminal.Terminal, line string) {
			time.Sleep(180 * time.Millisecond)
			t.Send([]byte(line))
		}(sess.term, cmd)
	}
	a.statusMsg = "正在终端运行: " + strings.TrimSpace(cmd)
}

func (a *App) launchDebugCurrentPkg(mode string) {
	pkg := "."
	if tab := a.currentTab(); tab != nil && tab.doc.RelPath != "" && !strings.HasPrefix(tab.doc.RelPath, "..") {
		dir := filepath.ToSlash(filepath.Dir(tab.doc.RelPath))
		if dir != "." && dir != "" {
			pkg = "./" + dir
		}
	}
	a.launchDebugPackage(mode, pkg)
}

func (a *App) launchDebugPackage(mode, pkg string) {
	if pkg == "" {
		pkg = "."
	}
	a.showBottom = true
	a.bottomTab = bottomDebug
	a.statusMsg = fmt.Sprintf("正在启动 dlv (%s) %s...", mode, pkg)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, err := a.eng.DebugLaunch(ctx, dap.LaunchConfig{
			Mode:    mode,
			Program: pkg,
		})
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			if err != nil {
				a.statusMsg = "启动调试失败: " + err.Error()
			} else {
				a.statusMsg = fmt.Sprintf("正在调试 %s (%s)", pkg, mode)
			}
		})
	}()
}

func (a *App) attachDebugPID(pid int) {
	a.showBottom = true
	a.bottomTab = bottomDebug
	a.statusMsg = fmt.Sprintf("正在 Attach Delve 到进程 PID %d...", pid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_, err := a.eng.DebugLaunch(ctx, dap.LaunchConfig{
			Mode:      "attach",
			ProcessID: pid,
		})
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			if err != nil {
				a.statusMsg = fmt.Sprintf("Attach PID %d 失败: %v", pid, err)
			} else {
				a.statusMsg = fmt.Sprintf("已附加 Delve 调试进程 PID %d", pid)
			}
		})
	}()
}

func (a *App) controlDebug(action string) {
	a.selectedFrameID = 0
	a.expandedVars = make(map[int]bool)
	a.varChildren = make(map[int][]dap.Variable)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := a.eng.DebugControl(ctx, action)
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			if err != nil {
				a.statusMsg = "Debug " + action + ": " + err.Error()
			}
		})
	}()
}

func (a *App) triggerSmartStepInto() {
	frameID := a.selectedFrameID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		targets, err := a.eng.DebugStepInTargets(ctx, frameID)
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			if err != nil || len(targets) <= 1 {
				if len(targets) == 1 {
					tid := targets[0].ID
					go func() {
						ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
						defer cancel2()
						_, _ = a.eng.DebugStepInTarget(ctx2, tid)
					}()
				} else {
					a.controlDebug("step_in")
				}
				return
			}
			a.smartStepTargets = targets
			a.smartStepOpen = true
		})
	}()
}

func (a *App) smartStepModal(c *ui.Context, p theme.Palette) {
	if !a.smartStepOpen || len(a.smartStepTargets) == 0 {
		return
	}
	wincFloatingCard(c, p, &a.smartStepOpen, 400, func() {
		ui.Column(c).FillWidth().Padding(10, 12).Gap(6).Children(func() {
			ui.Text(c, "智能步入目标 (Smart Step Into · ⇧F7)").FontSize(12).Bold().TextColor(p.Text)
			for i, tgt := range a.smartStepTargets {
				t := tgt
				row := ui.Row(c.Key(fmt.Sprintf("sst-%d-%d", i, t.ID))).Height(26).Padding(0, 8).Gap(8).
					AlignItems(ui.Center).Radius(theme.RadiusRow)
				if row.Hovered() {
					row.Background(p.Hover)
				}
				row.Children(func() {
					theme.DrawIcon(c, theme.IconSmartStep, 12, p.AIViolet)
					ui.Text(c, t.Label).FontSize(12).TextColor(p.Text).Grow(1)
				})
				if row.Clicked() {
					a.smartStepOpen = false
					a.selectedFrameID = 0
					a.expandedVars = make(map[int]bool)
					a.varChildren = make(map[int][]dap.Variable)
					go func() {
						ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
						defer cancel()
						_, _ = a.eng.DebugStepInTarget(ctx, t.ID)
					}()
				}
			}
		})
	})
}

func (a *App) runDebugEval(expr string) {
	frameID := a.selectedFrameID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		res, err := a.eng.DebugEval(ctx, expr, frameID)
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			if err != nil {
				a.evalOutput = "err: " + err.Error()
				a.evalHistory = append([]evalHistoryItem{{Expr: expr, Output: err.Error(), IsErr: true}}, a.evalHistory...)
			} else {
				out := res.Result
				if res.Type != "" {
					out = fmt.Sprintf("%s (%s)", res.Result, res.Type)
				}
				a.evalOutput = fmt.Sprintf("%s => %s", res.Expression, out)
				a.evalHistory = append([]evalHistoryItem{{Expr: res.Expression, Output: out}}, a.evalHistory...)
			}
			if len(a.evalHistory) > 30 {
				a.evalHistory = a.evalHistory[:30]
			}
		})
	}()
}

func (a *App) runCurrentPkgTests() {
	pkg := "./..."
	if tab := a.currentTab(); tab != nil && tab.doc.RelPath != "" && !strings.HasPrefix(tab.doc.RelPath, "..") {
		dir := filepath.ToSlash(filepath.Dir(tab.doc.RelPath))
		if dir != "." && dir != "" {
			pkg = "./" + dir
		}
	}
	a.showBottom = true
	a.bottomTab = bottomTests
	a.statusMsg = "正在运行 go test " + pkg + "..."
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		rep, err := a.eng.RunTests(ctx, gotools.TestRequest{Package: pkg})
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			if err != nil {
				a.statusMsg = "测试运行失败: " + err.Error()
			} else {
				a.statusMsg = fmt.Sprintf("Tests %s: %d 通过, %d 失败", pkg, rep.Passed, rep.Failed)
			}
		})
	}()
}

func (a *App) runCurrentPkgProfile(kind string) {
	pkg := "."
	if tab := a.currentTab(); tab != nil && tab.doc.RelPath != "" && !strings.HasPrefix(tab.doc.RelPath, "..") {
		dir := filepath.ToSlash(filepath.Dir(tab.doc.RelPath))
		if dir != "." && dir != "" {
			pkg = "./" + dir
		}
	}
	a.showBottom = true
	a.bottomTab = bottomProfiler
	a.statusMsg = fmt.Sprintf("正在采集 %s (%s)...", pkg, kind)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		_, err := a.eng.RunProfile(ctx, gotools.ProfileRequest{Kind: kind, Package: pkg})
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			if err != nil {
				a.statusMsg = "Profile: " + err.Error()
			} else {
				a.statusMsg = "性能采样完成: " + pkg
			}
		})
	}()
}
