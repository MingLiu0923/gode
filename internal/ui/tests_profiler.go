package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/plugins/loading"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"

	"gode/internal/ai"
	"gode/internal/dap"
	"gode/internal/gotools"
	"gode/internal/theme"
)

var testLogFileLineRe = regexp.MustCompile(`([A-Za-z0-9_./-]+\.go):(\d+)`)

// testsPanelView renders the dedicated Go `Tests` tree panel with Package → Test → Subtest
// hierarchy, Pass/Fail/All filter chips, per-test Rerun & Debug buttons, and clickable log links.
func (a *App) testsPanelView(c *ui.Context, p theme.Palette) {
	rep := a.eng.LastTestReport()

	ui.Column(c).Grow(1).FillWidth().Children(func() {
		// Top Test Runner Toolbar
		ui.Row(c).Height(32).Padding(0, 10).Gap(6).AlignItems(ui.Center).Background(p.GroupBg).
			BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			filterChip := func(id, label string, count int, col ui.Color) {
				active := a.testFilter == id
				chip := ui.Row(c.Key("tf:"+id)).Height(22).Padding(0, 8).Gap(4).AlignItems(ui.Center).Radius(5)
				if active {
					chip.Background(p.Selected)
				} else if chip.Hovered() {
					chip.Background(p.Hover)
				}
				chip.Children(func() {
					txt := ui.Text(c, label).FontSize(11)
					if active {
						txt.Bold().TextColor(p.Text)
					} else {
						txt.TextColor(p.TextMuted)
					}
					if rep != nil {
						ui.Textf(c, "%d", count).FontSize(10.5).Bold().TextColor(col)
					}
				})
				if chip.Clicked() {
					a.testFilter = id
				}
			}

			total := 0
			passed, failed, skipped := 0, 0, 0
			if rep != nil {
				total = len(rep.Cases)
				passed, failed, skipped = rep.Passed, rep.Failed, rep.Skipped
			}
			filterChip("all", a.tr("全部", "All"), total, p.TextMuted)
			filterChip("pass", a.tr("通过", "Pass"), passed, p.Success)
			filterChip("fail", a.tr("失败", "Fail"), failed, p.Error)
			filterChip("skip", a.tr("跳过", "Skip"), skipped, p.TextDim)

			ui.Box(c).Grow(1)
			if rep != nil && len(rep.Coverage) > 0 {
				covLabel := fmt.Sprintf(a.tr("覆盖率 %.1f%%", "Coverage %.1f%%"), rep.CoveragePct)
				if wincPillBtn(c, p, "tests-cov-overlay", covLabel, a.testShowCovOverlay) {
					a.testShowCovOverlay = !a.testShowCovOverlay
				}
			}
			ui.Checkbox(c, &a.testRace, "-race")
			ui.Checkbox(c, &a.testCoverage, "-cover")
			if a.testRunning {
				ui.Row(c.Key("tests-running-pill")).Gap(5).AlignItems(ui.Center).Padding(0, 4).Children(func() {
					loading.Arc(c, loading.Options{Size: 12, Color: p.Accent}).Label(a.tr("测试运行中", "Running tests"))
					ui.Text(c, a.tr("运行中", "Running")).FontSize(10.5).TextColor(p.Accent)
				})
				if wincDangerBtn(c, p, "tests-cancel", a.tr("⏹ 停止", "⏹ Stop")) {
					if a.testCancel != nil {
						a.testCancel()
					}
					a.testRunning = false
					a.statusMsg = a.tr("已取消正在运行的 Go 测试", "Cancelled running Go tests")
				}
			} else {
				if wincPillBtn(c, p, "tests-run-pkg", a.tr("▶ 运行当前包", "▶ Run Package"), true) {
					a.runTestsFiltered(a.currentPkgPattern(), "")
				}
				if wincPillBtn(c, p, "tests-run-all", a.tr("▶ 运行全部 (./...)", "▶ Run All (./...)"), false) {
					a.runTestsFiltered("./...", "")
				}
			}
		})

		if a.testRunning {
			ui.Row(c.Key("tests-stream-bar")).Height(24).Padding(0, 12).Gap(8).AlignItems(ui.Center).
				Background(p.Accent.Alpha(0.08)).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				loading.Arc(c, loading.Options{Size: 12, Color: p.Accent}).Label(a.tr("正在执行测试", "Running tests"))
				ui.Text(c, a.tr("正在执行测试", "Running tests")).FontSize(10.5).Bold().TextColor(p.Accent)
				if a.testStreamLine != "" {
					ui.Text(c, a.testStreamLine).FontSize(10.5).TextColor(p.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				}
			})
		}

		if rep == nil {
			ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
				theme.DrawIcon(c, theme.IconTest, 22, p.TextDim)
				ui.Text(c, a.tr("Go 测试树就绪 (go test -json)", "Go Test Runner Ready (go test -json)")).FontSize(13).Bold().TextColor(p.Text)
				ui.Text(c, a.tr("点击上方「运行当前包」或「运行全部」，也可让 AI Agent 通过 go_test_run 触发并实时同步结果。",
					"Click Run Package or Run All above, or let an AI Agent invoke go_test_run to stream results live.")).
					FontSize(11.5).TextColor(p.TextMuted)
			})
			return
		}

		// Group cases by package while preserving execution order
		type pkgGroup struct {
			pkg   string
			cases []gotools.TestCaseResult
			pass  int
			fail  int
		}
		var groups []*pkgGroup
		byPkg := make(map[string]*pkgGroup)
		var selectedCase *gotools.TestCaseResult

		for i := range rep.Cases {
			tc := rep.Cases[i]
			if a.testFilter != "" && a.testFilter != "all" && tc.Status != a.testFilter {
				continue
			}
			g, ok := byPkg[tc.Package]
			if !ok {
				g = &pkgGroup{pkg: tc.Package}
				byPkg[tc.Package] = g
				groups = append(groups, g)
			}
			g.cases = append(g.cases, tc)
			if tc.Status == "pass" {
				g.pass++
			} else if tc.Status == "fail" {
				g.fail++
			}
			key := tc.Package + "::" + tc.Name
			if a.selectedTestKey == "" && tc.Status == "fail" {
				a.selectedTestKey = key
			}
			if a.selectedTestKey == key {
				cp := tc
				selectedCase = &cp
			}
		}
		if selectedCase == nil && len(groups) > 0 && len(groups[0].cases) > 0 {
			cp := groups[0].cases[0]
			selectedCase = &cp
			a.selectedTestKey = cp.Package + "::" + cp.Name
		}

		// Split Body: Left Tree (390px) | Right Output Log
		ui.Row(c).Grow(1).FillWidth().AlignItems(ui.Stretch).Children(func() {
			// Left: Hierarchical Package -> Test -> Subtest Tree
			ui.Scroll(c).Width(390).Shrink(0).FillHeight().BorderWidth(0, 1, 0, 0).BorderColor(p.Border).Children(func() {
				ui.Column(c).Padding(6).Gap(3).FillWidth().Children(func() {
					if rep.BuildErr != "" {
						ui.Row(c).Padding(6, 8).Radius(theme.RadiusRow).Background(p.Error.Alpha(0.12)).Children(func() {
							ui.Text(c, a.tr("编译错误 (Build Failed)", "Build Failed")).FontSize(11.5).Bold().TextColor(p.Error)
						})
					}
					for _, g := range groups {
						grp := g
						shortPkg := grp.pkg
						if idx := strings.LastIndex(shortPkg, "/"); idx >= 0 {
							shortPkg = shortPkg[idx+1:]
						}
						// Package header row
						ui.Row(c.Key("tpkg:"+grp.pkg)).Height(24).Padding(0, 6).Gap(6).AlignItems(ui.Center).
							Radius(theme.RadiusRow).Background(p.GroupBg).Children(func() {
							theme.DrawIcon(c, theme.IconFolderOpen, 11.5, p.Accent)
							ui.Text(c, shortPkg).FontSize(11).Bold().TextColor(p.Text).Grow(1)
							ui.Textf(c, "✓%d", grp.pass).FontSize(10).TextColor(p.Success)
							if grp.fail > 0 {
								ui.Textf(c, "✕%d", grp.fail).FontSize(10).Bold().TextColor(p.Error)
							}
						})

						for _, tc := range grp.cases {
							item := tc
							key := item.Package + "::" + item.Name
							sel := a.selectedTestKey == key
							depth := strings.Count(item.Name, "/")
							displayName := item.Name
							if slash := strings.LastIndex(item.Name, "/"); slash >= 0 {
								displayName = item.Name[slash+1:]
							}
							indent := float32(10 + depth*14)

							row := ui.Row(c.Key("tc:"+key)).Height(26).Padding(0, 6, 0, indent).Gap(6).
								AlignItems(ui.Center).Radius(theme.RadiusRow)
							if sel {
								row.Background(p.Selected)
							} else if row.Hovered() {
								row.Background(p.Hover)
							}

							var actionHit bool
							row.Children(func() {
								stCol := p.Success
								stMark := "✓"
								if item.Status == "fail" {
									stCol = p.Error
									stMark = "✕"
								} else if item.Status == "skip" {
									stCol = p.TextDim
									stMark = "⊘"
								}
								ui.Text(c, stMark).FontSize(11).Bold().TextColor(stCol)
								lbl := ui.Text(c, displayName).FontSize(11.5).Grow(1)
								if sel {
									lbl.Bold().TextColor(p.Text)
								} else {
									lbl.TextColor(p.TextMuted)
								}
								ui.Textf(c, "%.2fs", item.Elapsed).FontSize(10).TextColor(p.TextDim)

								if item.Status == "fail" {
									aiBtn := ui.Row(c.Key("tai:"+key)).Height(18).Padding(0, 5).Gap(2).AlignItems(ui.Center).
										Radius(4).Background(p.AIViolet.Alpha(0.15)).Cursor(ui.CursorPointer)
									if aiBtn.Hovered() {
										aiBtn.Background(p.AIViolet.Alpha(0.26))
									}
									aiBtn.Children(func() {
										theme.DrawIcon(c, theme.IconAI, 9.5, p.AIViolet)
										ui.Text(c, a.tr("AI 修复", "AI Fix")).FontSize(9.5).Bold().TextColor(p.AIViolet).SingleLine()
									})
									if aiBtn.Clicked() {
										actionHit = true
										a.sendFailingTestToAI(item)
									}
								}
								if sel || row.Hovered() {
									if wincColoredIconBtn(c, p, "trun:"+key, theme.IconPlay, 20, p.Success, a.tr("重跑此测试", "Rerun Test")) {
										actionHit = true
										a.runTestsFiltered(a.pkgImportToLocal(item.Package), "^"+regexp.QuoteMeta(item.Name)+"$")
									}
									if wincColoredIconBtn(c, p, "tdbg:"+key, theme.IconDebug, 20, p.AIViolet, a.tr("用 Delve 调试此测试", "Debug Test with Delve")) {
										actionHit = true
										a.debugSingleTest(a.pkgImportToLocal(item.Package), item.Name)
									}
								}
							})
							row.ContextMenu(func(m *ui.Menu) {
								pkg := a.pkgImportToLocal(item.Package)
								pat := "^" + regexp.QuoteMeta(item.Name) + "$"
								if m.Item(a.tr("运行此测试", "Run This Test")).Chosen() {
									a.runTestsFiltered(pkg, pat)
								}
								if m.Item(a.tr("使用 -race 运行此测试", "Run with -race")).Chosen() {
									prev := a.testRace
									a.testRace = true
									a.runTestsFiltered(pkg, pat)
									a.testRace = prev
								}
								if m.Item(a.tr("用 Delve 调试此测试", "Debug with Delve")).Chosen() {
									a.debugSingleTest(pkg, item.Name)
								}
								m.Separator()
								if m.Item(a.tr("复制测试名称", "Copy Test Name")).Chosen() {
									c.WriteClipboard(item.Name)
									a.statusMsg = a.tr("已复制 ", "Copied ") + item.Name
								}
								if m.Item(a.tr("复制失败日志", "Copy Test Output")).Disabled(strings.TrimSpace(item.Output) == "").Chosen() {
									c.WriteClipboard(item.Output)
									a.statusMsg = a.tr("已复制测试日志", "Copied test output")
								}
							})
							if row.Clicked() && !actionHit {
								a.selectedTestKey = key
							}
						}
					}
				})
			})

			// Right: Selected Test Output & Clickable file:line links
			ui.Column(c).Grow(1).MinWidth(0).FillHeight().Children(func() {
				if selectedCase != nil {
					sc := *selectedCase
					ui.Row(c).Height(30).Padding(0, 10).Gap(8).AlignItems(ui.Center).Background(p.GroupBg).
						BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
						ui.Text(c, sc.Name).FontSize(11.5).Bold().TextColor(p.Text).Grow(1)
						ui.Textf(c, "%.3fs", sc.Elapsed).FontSize(10.5).TextColor(p.TextDim)
						if sc.Status == "fail" {
							aiFix := ui.Row(c.Key("sel-test-aifix")).Height(22).Padding(0, 8).Gap(4).AlignItems(ui.Center).
								Radius(5).Background(p.AIViolet.Alpha(0.16)).BorderWidth(1).BorderColor(p.AIViolet.Alpha(0.35)).Cursor(ui.CursorPointer)
							if aiFix.Hovered() {
								aiFix.Background(p.AIViolet.Alpha(0.28))
							}
							aiFix.Children(func() {
								theme.DrawIcon(c, theme.IconAI, 10.5, p.AIViolet)
								ui.Text(c, a.tr("AI 修复", "Fix with AI")).FontSize(10.5).Bold().TextColor(p.AIViolet).SingleLine()
							})
							if aiFix.Clicked() {
								a.sendFailingTestToAI(sc)
							}
						}
						if wincPillBtn(c, p, "sel-test-run", a.tr("▶ 重跑", "▶ Rerun"), false) {
							a.runTestsFiltered(a.pkgImportToLocal(sc.Package), "^"+regexp.QuoteMeta(sc.Name)+"$")
						}
						if wincPillBtn(c, p, "sel-test-dbg", a.tr("调试", "Debug"), true) {
							a.debugSingleTest(a.pkgImportToLocal(sc.Package), sc.Name)
						}
					})
				}
				ui.Scroll(c).Grow(1).FillWidth().Children(func() {
					ui.Column(c).Padding(8, 12).Gap(3).FillWidth().Children(func() {
						if rep.BuildErr != "" {
							for i, line := range strings.Split(rep.BuildErr, "\n") {
								a.testOutputLine(c, p, fmt.Sprintf("berr-%d", i), line, p.Error)
							}
							return
						}
						if selectedCase == nil {
							ui.Text(c, a.tr("选择左侧测试用例查看输出。", "Select a test case on the left to inspect output.")).
								FontSize(11.5).TextColor(p.TextMuted)
							return
						}
						if strings.TrimSpace(selectedCase.Output) == "" {
							ui.Textf(c, a.tr("✓ %s 通过 (%.3fs)，无失败日志。", "✓ %s passed (%.3fs) with no failure logs."),
								selectedCase.Name, selectedCase.Elapsed).
								FontSize(11.5).TextColor(p.Success)
							return
						}
						for i, line := range strings.Split(selectedCase.Output, "\n") {
							col := p.TextMuted
							if strings.Contains(line, "FAIL") || strings.Contains(line, "Error") || strings.Contains(line, "panic") {
								col = p.Error
							}
							a.testOutputLine(c, p, fmt.Sprintf("tout-%d", i), line, col)
						}
					})
				})
			})
		})
	})
}

func (a *App) sendFailingTestToAI(tc gotools.TestCaseResult) {
	out := strings.TrimSpace(tc.Output)
	if len(out) > 8000 {
		out = out[:8000] + "\n... [truncated]"
	}
	var snippet strings.Builder
	fmt.Fprintf(&snippet, "Package: %s\nTest: %s\nOutput:\n%s\n", tc.Package, tc.Name, out)
	prompt := fmt.Sprintf(a.tr("请定位并修复失败的 Go 测试 `%s`（包 `%s`），修改缓冲区代码后重跑测试验证。", "Diagnose and fix failing Go test `%s` in package `%s`, edit live buffers, and re-run to verify."), tc.Name, tc.Package)
	a.openAIWithPrompt(prompt, []ai.ContextAttachment{{
		Kind:    "test_failure",
		Label:   "FAIL " + tc.Name,
		Content: snippet.String(),
	}}, false)
}

func (a *App) testOutputLine(c *ui.Context, p theme.Palette, key, line string, col ui.Color) {
	m := testLogFileLineRe.FindStringSubmatch(line)
	if len(m) == 3 {
		fileRef := m[1]
		lineNum, _ := strconv.Atoi(m[2])
		row := ui.Row(c.Key(key)).Padding(1, 4).Radius(3)
		if row.Hovered() {
			row.Background(p.Hover)
		}
		row.Children(func() {
			ui.Text(c, line).FontSize(11).TextColor(p.Accent)
		})
		if row.Clicked() {
			if abs := a.resolveWorkspaceFile(fileRef); abs != "" {
				a.pushHistory()
				a.navigateTo(abs, lineNum, 1)
			}
		}
		return
	}
	ui.Text(c.Key(key), line).FontSize(11).TextColor(col)
}

func (a *App) isProfilingActive() bool {
	return strings.HasPrefix(a.statusMsg, "正在采集 ") || strings.HasPrefix(a.statusMsg, "Profiling ")
}

func (a *App) selectProfileHotspot(prof *gotools.ProfileReport, idx int, jump bool) {
	if prof == nil || idx < 0 || idx >= len(prof.Top) {
		return
	}
	a.selectedProfIdx = idx
	if !jump {
		return
	}
	entry := prof.Top[idx]
	if entry.File != "" {
		if target := a.resolveWorkspaceFile(entry.File); target != "" {
			a.pushHistory()
			a.navigateTo(target, entry.Line, 1)
			a.statusMsg = fmt.Sprintf(a.tr("跳转到热点源码 %s:%d", "Jumped to hotspot %s:%d"), filepath.Base(target), entry.Line)
		}
	}
}

// profilerPanelView renders the dedicated `Profiler (pprof)` panel with CPU/Heap/Goroutines
// mode chips, an interactive ui/chart Top Functions bar chart, ranked hotspot table, detail pane,
// and Copy-Hotspots-for-Agent button.
func (a *App) profilerPanelView(c *ui.Context, p theme.Palette) {
	prof := a.eng.LastProfileReport()
	if a.profileKind == "" {
		a.profileKind = "cpu"
	}

	ui.Column(c).Grow(1).FillWidth().Children(func() {
		// Top Profiler Toolbar
		ui.Row(c).Height(32).Padding(0, 10).Gap(6).AlignItems(ui.Center).Background(p.GroupBg).
			BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			modeChip := func(id, label string) {
				active := a.profileKind == id
				chip := ui.Row(c.Key("pmode:"+id)).Height(22).Padding(0, 9).AlignItems(ui.Center).Radius(5)
				if active {
					chip.Background(p.Selected)
				} else if chip.Hovered() {
					chip.Background(p.Hover)
				}
				chip.Children(func() {
					txt := ui.Text(c, label).FontSize(11)
					if active {
						txt.Bold().TextColor(p.Text)
					} else {
						txt.TextColor(p.TextMuted)
					}
				})
				if chip.Clicked() {
					a.profileKind = id
				}
			}

			modeChip("cpu", a.tr("CPU 采样", "CPU Profile"))
			modeChip("mem", a.tr("Heap 内存", "Heap Memory"))
			modeChip("goroutine", a.tr("Goroutines / Block", "Goroutines / Block"))

			ui.Box(c).Grow(1)
			if a.isProfilingActive() {
				ui.Row(c.Key("prof-sampling-ind")).Gap(5).AlignItems(ui.Center).Padding(0, 6).Children(func() {
					loading.Arc(c, loading.Options{Size: 12, Color: p.Accent}).Label(a.tr("采样中", "Profiling"))
					ui.Text(c, a.tr("采样中...", "Profiling...")).FontSize(10.5).TextColor(p.Accent)
				})
			}
			if prof != nil && len(prof.Top) > 0 {
				if wincPillBtn(c, p, "prof-copy-agent", a.tr("复制热点给 Agent", "Copy Hotspots for Agent"), false) {
					c.WriteClipboard(formatProfileForAgent(prof))
					a.statusMsg = a.tr("已复制 pprof Top 热点 Markdown 到剪贴板", "Copied pprof Top hotspots Markdown to clipboard")
				}
			}
			if wincPillBtn(c, p, "prof-capture", a.tr("⚡ 开始采样", "⚡ Capture Profile"), true) {
				a.runCurrentPkgProfile(a.profileKind)
			}
		})

		if prof == nil || len(prof.Top) == 0 {
			ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
				if a.isProfilingActive() {
					loading.Arc(c, loading.Options{Size: 22, Color: p.Accent}).Label(a.tr("采样中", "Profiling"))
					ui.Text(c, a.tr("正在运行 Benchmark 并采集 pprof 样本...", "Running benchmarks and capturing pprof samples...")).
						FontSize(12.5).Bold().TextColor(p.Text)
					return
				}
				theme.DrawIcon(c, theme.IconProfiler, 22, p.TextDim)
				ui.Text(c, a.tr("Go pprof 性能剖析器就绪", "Go pprof Profiler Ready")).FontSize(13).Bold().TextColor(p.Text)
				ui.Text(c, a.tr("点击右上角「⚡ 开始采样」自动运行当前包 Benchmark 并解析 Top-25 热点，或通过 MCP 调用 go_profile。",
					"Click ⚡ Capture Profile to benchmark the active package and parse Top-25 hotspots, or invoke go_profile via MCP.")).
					FontSize(11.5).TextColor(p.TextMuted)
			})
			return
		}

		if a.selectedProfIdx >= len(prof.Top) {
			a.selectedProfIdx = 0
		}

		ui.Row(c).Grow(1).FillWidth().AlignItems(ui.Stretch).Children(func() {
			// Left: Interactive Top Functions Chart + Ranked Hotspots Table
			ui.Column(c).Grow(1).MinWidth(0).FillHeight().BorderWidth(0, 1, 0, 0).BorderColor(p.Border).Children(func() {
				a.profilerTopChartView(c, p, prof)

				ui.Scroll(c.Key("prof-hotspots-scroll")).Grow(1).FillWidth().Children(func() {
					ui.Column(c).Padding(6, 10).Gap(3).FillWidth().Children(func() {
						for i, entry := range prof.Top {
							idx := i
							sel := a.selectedProfIdx == idx
							pct := parsePct(entry.FlatPct)
							if pct == 0 {
								pct = parsePct(entry.CumPct)
							}
							barCol := profileHeatColor(p, pct)
							barW := float32(pct * 1.4)
							if barW < 4 {
								barW = 4
							}
							if barW > 140 {
								barW = 140
							}

							row := ui.Row(c.Key(fmt.Sprintf("pentry-%d", idx))).Height(26).Padding(0, 8).Gap(8).
								AlignItems(ui.Center).Radius(theme.RadiusRow)
							if sel {
								row.Background(p.CurrentFile)
							} else if row.Hovered() {
								row.Background(p.Hover)
							}
							row.Children(func() {
								ui.Textf(c, "#%d", idx+1).FontSize(10).TextColor(p.TextDim).Width(22)
								// Proportional heat bar
								ui.Box(c).Width(140).Height(8).Radius(4).Background(p.Hover).Children(func() {
									ui.Box(c).Width(barW).Height(8).Radius(4).Background(barCol)
								})
								ui.Text(c, entry.FlatPct).FontSize(11).Bold().TextColor(barCol).Width(52)
								ui.Text(c, entry.CumPct).FontSize(11).TextColor(p.TextMuted).Width(52)
								ui.Text(c, entry.Function).FontSize(11.5).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
								if entry.File != "" {
									ui.Textf(c, "%s:%d", filepath.Base(entry.File), entry.Line).FontSize(10.5).TextColor(p.TextDim)
								}
							})
							if row.Clicked() {
								a.selectProfileHotspot(prof, idx, true)
							}
						}
					})
				})
			})

			// Right: Selected Hotspot Detail Card
			cur := prof.Top[a.selectedProfIdx]
			ui.Column(c).Width(310).Shrink(0).FillHeight().Background(p.GroupBg).Padding(10, 12).Gap(8).Children(func() {
				ui.Text(c, a.tr("热点函数详情", "Hotspot Details")).FontSize(11).Bold().TextColor(p.TextDim)
				ui.Column(c).FillWidth().Padding(8, 10).Gap(6).Background(p.CardBg).
					Radius(theme.RadiusTab).BorderWidth(1).BorderColor(p.Border).Children(func() {
					ui.Text(c, cur.Function).FontSize(12).Bold().TextColor(p.Text)
					ui.Row(c).Gap(12).Children(func() {
						ui.Textf(c, "Flat: %s (%s)", cur.Flat, cur.FlatPct).FontSize(11).Bold().TextColor(p.Warning)
						ui.Textf(c, "Cum: %s (%s)", cur.Cum, cur.CumPct).FontSize(11).TextColor(p.Accent)
					})
					ui.Textf(c, a.tr("累计占比 (Sum): %s", "Cumulative Sum: %s"), cur.SumPct).FontSize(10.5).TextColor(p.TextMuted)
					if cur.File != "" {
						ui.Textf(c, a.tr("源码位置: %s:%d", "Source: %s:%d"), cur.File, cur.Line).FontSize(10.5).TextColor(p.TextDim)
						if wincPillBtn(c, p, "prof-jump-src", a.tr("跳转到热点源码", "Jump to Source"), false) {
							if target := a.resolveWorkspaceFile(cur.File); target != "" {
								a.pushHistory()
								a.navigateTo(target, cur.Line, 1)
							} else {
								a.statusMsg = a.tr("该热点位于标准库或第三方依赖: ", "Hotspot is in stdlib or external dependency: ") + cur.File
							}
						}
					}
				})
				if prof.Summary != "" {
					ui.Text(c, a.tr("采样摘要", "Profile Summary")).FontSize(11).Bold().TextColor(p.TextDim)
					ui.Text(c, prof.Summary).FontSize(10.5).TextColor(p.TextMuted)
				}
			})
		})
	})
}

func profileHeatColor(p theme.Palette, pct float64) ui.Color {
	switch {
	case pct >= 25:
		return p.Error
	case pct >= 10:
		return p.Warning
	default:
		return p.Accent
	}
}

func shortProfileFuncLabel(rank int, fn string) string {
	s := strings.TrimSpace(fn)
	if slash := strings.LastIndexByte(s, '/'); slash >= 0 && slash+1 < len(s) {
		s = s[slash+1:]
	}
	if dot := strings.LastIndexByte(s, '.'); dot >= 0 && dot+1 < len(s) {
		s = s[dot+1:]
	}
	const maxRunes = 10
	if utf8.RuneCountInString(s) > maxRunes {
		rs := []rune(s)
		s = string(rs[:maxRunes-1]) + "…"
	}
	if s == "" {
		return fmt.Sprintf("#%d", rank+1)
	}
	return fmt.Sprintf("#%d %s", rank+1, s)
}

// profilerTopChartView renders an interactive ui/chart bar plot of the top pprof
// hotspot functions (Flat% solid foreground over Cum% translucent backdrop).
func (a *App) profilerTopChartView(c *ui.Context, p theme.Palette, prof *gotools.ProfileReport) {
	if prof == nil || len(prof.Top) == 0 {
		return
	}

	topN := min(len(prof.Top), 10)
	labels := make([]string, topN)
	flatVals := make([]float64, topN)
	cumVals := make([]float64, topN)
	maxVal := 0.0

	for i := 0; i < topN; i++ {
		e := prof.Top[i]
		labels[i] = shortProfileFuncLabel(i, e.Function)
		flatVals[i] = parsePct(e.FlatPct)
		cumVals[i] = parsePct(e.CumPct)
		if flatVals[i] > maxVal {
			maxVal = flatVals[i]
		}
		if cumVals[i] > maxVal {
			maxVal = cumVals[i]
		}
	}
	if maxVal <= 0 {
		maxVal = 10
	}

	x := chart.NewBand(labels...).Padding(0.28, 0.10)
	y := chart.NewLinear(0, maxVal).Nice(4)
	y.Format = func(v float64) string { return fmt.Sprintf("%.0f%%", v) }
	ticks := y.Ticks(4)

	ui.Column(c.Key("prof-chart-card")).FillWidth().Padding(8, 12, 6, 12).Gap(6).
		Background(p.GroupBg.Alpha(0.65)).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			ui.Text(c, a.tr("Top 热点函数分布", "Top Functions Flame/Bar Chart")).FontSize(11).Bold().TextColor(p.Text)
			ui.Textf(c, "(%s · Top %d)", strings.ToUpper(prof.Kind), topN).FontSize(10).TextColor(p.TextDim)
			ui.Box(c).Grow(1)
			// Legend: Flat% & Cum%
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Width(8).Height(8).Radius(2).Background(p.Accent)
				ui.Text(c, "Flat%").FontSize(10).TextColor(p.TextMuted)
			})
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Width(8).Height(8).Radius(2).Background(p.Accent.Alpha(0.25)).BorderWidth(1).BorderColor(p.Accent.Alpha(0.6))
				ui.Text(c, "Cum%").FontSize(10).TextColor(p.TextMuted)
			})
		})

		axisLabel := func(side chart.Side, tick chart.Tick) {
			ui.Text(c, tick.Label).NoWrap().FontSize(9.5).TextColor(p.TextDim)
		}

		chart.Plot(c.Key("pprof-top-chart"), chart.Axes{
			Left:   ticks,
			Bottom: x.Ticks(),
			Label:  axisLabel,
		}, func(area ui.Element) {
			area.Draw(func(painter *ui.Painter, r ui.Rect) {
				gridCol := p.Border.Alpha(0.55)
				for _, tick := range ticks {
					ty := chart.Y(r, tick.At)
					painter.Line(r.X, ty, r.X+r.W, ty, 1, gridCol)
				}
			})

			for i := 0; i < topN; i++ {
				idx := i
				entry := prof.Top[idx]
				flatV := flatVals[idx]
				cumV := cumVals[idx]
				primaryV := flatV
				if primaryV <= 0 {
					primaryV = cumV
				}
				topV := max(flatV, cumV)
				barCol := profileHeatColor(p, primaryV)
				sel := a.selectedProfIdx == idx
				tip := fmt.Sprintf("#%d %s\nFlat: %s (%s) · Cum: %s (%s)",
					idx+1, entry.Function, entry.Flat, entry.FlatPct, entry.Cum, entry.CumPct)

				if cumV > 0 {
					cumBar := chart.Rect(c.Key(fmt.Sprintf("pchart-cum-%d", idx)), x.Band(idx), y.Span(0, cumV)).
						Radius(3).Background(barCol.Alpha(0.22)).Cursor(ui.CursorPointer).Tooltip(tip)
					if sel {
						cumBar.BorderWidth(1).BorderColor(barCol)
					}
					if cumBar.Clicked() {
						a.selectProfileHotspot(prof, idx, false)
					}
				}

				if primaryV > 0 {
					flatBar := chart.Rect(c.Key(fmt.Sprintf("pchart-flat-%d", idx)), x.Band(idx), y.Span(0, primaryV)).
						Radius(3).Background(barCol).Cursor(ui.CursorPointer).Tooltip(tip).
						Label(fmt.Sprintf("#%d %s %.1f%%", idx+1, entry.Function, primaryV))
					if sel {
						flatBar.BorderWidth(1.5).BorderColor(p.Text)
					}
					if flatBar.Clicked() {
						a.selectProfileHotspot(prof, idx, false)
					}
				}

				if topV > 0 {
					chart.Anchor(c.Key(fmt.Sprintf("pchart-val-%d", idx)), x.At(idx), y.At(topV), ui.Center, ui.End, func() {
						ui.Textf(c, "%.0f%%", primaryV).NoWrap().FontSize(9.5).TextColor(p.TextMuted).Margin(0, 0, 2, 0)
					})
				}
			}
		}).Height(118).Gap(6).FillWidth().Label(a.tr("pprof 热点分布图", "pprof Top Hotspots Chart"))
	})
}

func (a *App) currentPkgPattern() string {
	if tab := a.currentTab(); tab != nil && tab.doc.AbsPath != "" {
		_, localRel := a.gitRepoPathFor(tab.doc.AbsPath)
		if localRel != "" && !strings.HasPrefix(localRel, "..") {
			dir := filepath.ToSlash(filepath.Dir(localRel))
			if dir != "." && dir != "" {
				return "./" + dir
			}
			return "."
		}
	}
	return "./..."
}

func (a *App) pkgImportToLocal(importPath string) string {
	// Map module import path back to relative workspace directory when possible.
	for _, f := range a.files {
		dir := filepath.ToSlash(filepath.Dir(f.RelPath))
		if dir != "." && strings.HasSuffix(importPath, "/"+dir) {
			return "./" + dir
		}
	}
	return "."
}

func (a *App) resolveWorkspaceFile(fileRef string) string {
	slash := filepath.ToSlash(fileRef)
	for _, f := range a.files {
		rel := filepath.ToSlash(f.RelPath)
		if rel == slash || strings.HasSuffix(rel, "/"+slash) || filepath.Base(rel) == slash {
			return f.AbsPath
		}
	}
	return ""
}

func (a *App) runTestsFiltered(pkg, runRegex string) {
	a.runTestsFilteredInRoot(a.activeProjectRoot(), pkg, runRegex)
}

func (a *App) runTestsFilteredInRoot(rootDir, pkg, runRegex string) {
	if pkg == "" {
		pkg = "./..."
	}
	if a.testCancel != nil {
		a.testCancel()
	}
	race := a.testRace
	cov := a.testCoverage
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	a.testCancel = cancel
	a.testRunning = true
	a.testStreamLine = fmt.Sprintf("go test %s...", pkg)
	a.showBottom = true
	a.bottomTab = bottomTests
	a.statusMsg = fmt.Sprintf(a.tr("正在运行 go test %s...", "Running go test %s..."), pkg)
	go func() {
		defer cancel()
		rep, err := a.eng.RunTestsInRoot(ctx, rootDir, gotools.TestRequest{
			Package:  pkg,
			Run:      runRegex,
			Race:     race,
			Coverage: cov,
			OnLine: func(line string) {
				if a.win != nil {
					a.win.Update(func() {
						a.testStreamLine = line
					})
				}
			},
		})
		if a.win == nil {
			a.testRunning = false
			return
		}
		a.win.Update(func() {
			a.testRunning = false
			a.testStreamLine = ""
			if err != nil {
				a.statusMsg = a.tr("测试运行失败: ", "Tests failed: ") + err.Error()
			} else {
				a.selectedTestKey = ""
				if cov && len(rep.Coverage) > 0 {
					a.testShowCovOverlay = true
					a.statusMsg = fmt.Sprintf(a.tr("Tests %s: %d 通过, %d 失败 · 覆盖率 %.1f%%", "Tests %s: %d passed, %d failed · Coverage %.1f%%"),
						pkg, rep.Passed, rep.Failed, rep.CoveragePct)
				} else {
					a.statusMsg = fmt.Sprintf(a.tr("Tests %s: %d 通过, %d 失败", "Tests %s: %d passed, %d failed"),
						pkg, rep.Passed, rep.Failed)
				}
			}
		})
	}()
}

func (a *App) debugSingleTest(pkg, testName string) {
	if pkg == "" {
		pkg = "."
	}
	a.launchDebugConfig(testName, dap.LaunchConfig{
		Mode:    "test",
		Program: pkg,
		Args:    []string{"-test.run", "^" + regexp.QuoteMeta(testName) + "$"},
	})
}

func parsePct(s string) float64 {
	s = strings.TrimSpace(strings.TrimSuffix(s, "%"))
	v, _ := strconv.ParseFloat(s, 64)
	return v
}

func formatProfileForAgent(rep *gotools.ProfileReport) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "## Gode pprof (%s) Hotspots\n", strings.ToUpper(rep.Kind))
	if rep.Summary != "" {
		fmt.Fprintf(&sb, "%s\n\n", rep.Summary)
	}
	sb.WriteString("| # | Flat | Flat% | Cum | Cum% | Function |\n")
	sb.WriteString("|---|------|-------|-----|------|----------|\n")
	limit := len(rep.Top)
	if limit > 15 {
		limit = 15
	}
	for i := 0; i < limit; i++ {
		e := rep.Top[i]
		fmt.Fprintf(&sb, "| %d | %s | %s | %s | %s | `%s` |\n",
			i+1, e.Flat, e.FlatPct, e.Cum, e.CumPct, e.Function)
	}
	return sb.String()
}
