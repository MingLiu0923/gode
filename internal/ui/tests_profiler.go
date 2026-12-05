package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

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
			filterChip("all", "全部", total, p.TextMuted)
			filterChip("pass", "通过", passed, p.Success)
			filterChip("fail", "失败", failed, p.Error)
			filterChip("skip", "跳过", skipped, p.TextDim)

			ui.Box(c).Grow(1)
			if rep != nil && len(rep.Coverage) > 0 {
				covLabel := fmt.Sprintf("覆盖率 %.1f%%", rep.CoveragePct)
				if wincPillBtn(c, p, "tests-cov-overlay", covLabel, a.testShowCovOverlay) {
					a.testShowCovOverlay = !a.testShowCovOverlay
				}
			}
			ui.Checkbox(c, &a.testRace, "-race")
			ui.Checkbox(c, &a.testCoverage, "-cover")
			if a.testRunning {
				if wincDangerBtn(c, p, "tests-cancel", "⏹ 停止") {
					if a.testCancel != nil {
						a.testCancel()
					}
					a.testRunning = false
					a.statusMsg = "已取消正在运行的 Go 测试"
				}
			} else {
				if wincPillBtn(c, p, "tests-run-pkg", "▶ 运行当前包", true) {
					a.runTestsFiltered(a.currentPkgPattern(), "")
				}
				if wincPillBtn(c, p, "tests-run-all", "▶ 运行全部 (./...)", false) {
					a.runTestsFiltered("./...", "")
				}
			}
		})

		if a.testRunning && a.testStreamLine != "" {
			ui.Row(c).Height(22).Padding(0, 12).Gap(8).AlignItems(ui.Center).
				Background(p.Accent.Alpha(0.08)).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Text(c, "● 正在执行测试").FontSize(10.5).Bold().TextColor(p.Accent)
				ui.Text(c, a.testStreamLine).FontSize(10.5).TextColor(p.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			})
		}

		if rep == nil {
			ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
				theme.DrawIcon(c, theme.IconTest, 22, p.TextDim)
				ui.Text(c, "Go 测试树就绪 (go test -json)").FontSize(13).Bold().TextColor(p.Text)
				ui.Text(c, "点击上方「运行当前包」或「运行全部」，也可让 AI Agent 通过 go_test_run 触发并实时同步结果。").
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

		// Split Body: Left Tree (380px) | Right Output Log
		ui.Row(c).Grow(1).FillWidth().AlignItems(ui.Stretch).Children(func() {
			// Left: Hierarchical Package -> Test -> Subtest Tree
			ui.Scroll(c).Width(390).Shrink(0).FillHeight().BorderWidth(0, 1, 0, 0).BorderColor(p.Border).Children(func() {
				ui.Column(c).Padding(6).Gap(3).FillWidth().Children(func() {
					if rep.BuildErr != "" {
						ui.Row(c).Padding(6, 8).Radius(theme.RadiusRow).Background(p.Error.Alpha(0.12)).Children(func() {
							ui.Text(c, "编译错误 (Build Failed)").FontSize(11.5).Bold().TextColor(p.Error)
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

								if sel || row.Hovered() {
									if wincColoredIconBtn(c, p, "trun:"+key, theme.IconPlay, 20, p.Success, "重跑此测试") {
										actionHit = true
										a.runTestsFiltered(a.pkgImportToLocal(item.Package), "^"+regexp.QuoteMeta(item.Name)+"$")
									}
									if wincColoredIconBtn(c, p, "tdbg:"+key, theme.IconDebug, 20, p.AIViolet, "用 Delve 调试此测试") {
										actionHit = true
										a.debugSingleTest(a.pkgImportToLocal(item.Package), item.Name)
									}
								}
							})
							row.ContextMenu(func(m *ui.Menu) {
								pkg := a.pkgImportToLocal(item.Package)
								pat := "^" + regexp.QuoteMeta(item.Name) + "$"
								if m.Item("运行此测试").Chosen() {
									a.runTestsFiltered(pkg, pat)
								}
								if m.Item("使用 -race 运行此测试").Chosen() {
									prev := a.testRace
									a.testRace = true
									a.runTestsFiltered(pkg, pat)
									a.testRace = prev
								}
								if m.Item("用 Delve 调试此测试").Chosen() {
									a.debugSingleTest(pkg, item.Name)
								}
								m.Separator()
								if m.Item("复制测试名称").Chosen() {
									c.WriteClipboard(item.Name)
									a.statusMsg = "已复制 " + item.Name
								}
								if m.Item("复制失败日志").Disabled(strings.TrimSpace(item.Output) == "").Chosen() {
									c.WriteClipboard(item.Output)
									a.statusMsg = "已复制测试日志"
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
						if wincPillBtn(c, p, "sel-test-run", "▶ 重跑", false) {
							a.runTestsFiltered(a.pkgImportToLocal(sc.Package), "^"+regexp.QuoteMeta(sc.Name)+"$")
						}
						if wincPillBtn(c, p, "sel-test-dbg", "调试", true) {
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
							ui.Text(c, "选择左侧测试用例查看输出。").FontSize(11.5).TextColor(p.TextMuted)
							return
						}
						if strings.TrimSpace(selectedCase.Output) == "" {
							ui.Textf(c, "✓ %s 通过 (%.3fs)，无失败日志。", selectedCase.Name, selectedCase.Elapsed).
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

// profilerPanelView renders the dedicated `Profiler (pprof)` panel with CPU/Heap/Goroutines
// mode chips, ranked hotspot flame-bars, detail pane, and Copy-Hotspots-for-Agent button.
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

			modeChip("cpu", "CPU 采样")
			modeChip("mem", "Heap 内存")
			modeChip("goroutine", "Goroutines / Block")

			ui.Box(c).Grow(1)
			if prof != nil && len(prof.Top) > 0 {
				if wincPillBtn(c, p, "prof-copy-agent", "复制热点给 Agent", false) {
					c.WriteClipboard(formatProfileForAgent(prof))
					a.statusMsg = "已复制 pprof Top 热点 Markdown 到剪贴板"
				}
			}
			if wincPillBtn(c, p, "prof-capture", "⚡ 开始采样", true) {
				a.runCurrentPkgProfile(a.profileKind)
			}
		})

		if prof == nil || len(prof.Top) == 0 {
			ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
				theme.DrawIcon(c, theme.IconProfiler, 22, p.TextDim)
				ui.Text(c, "Go pprof 性能剖析器就绪").FontSize(13).Bold().TextColor(p.Text)
				ui.Text(c, "点击右上角「⚡ 开始采样」自动运行当前包 Benchmark 并解析 Top-25 热点，或通过 MCP 调用 go_profile。").
					FontSize(11.5).TextColor(p.TextMuted)
			})
			return
		}

		if a.selectedProfIdx >= len(prof.Top) {
			a.selectedProfIdx = 0
		}

		ui.Row(c).Grow(1).FillWidth().AlignItems(ui.Stretch).Children(func() {
			// Left: Ranked Hotspots with proportional heat bars
			ui.Scroll(c).Grow(1).MinWidth(0).FillHeight().BorderWidth(0, 1, 0, 0).BorderColor(p.Border).Children(func() {
				ui.Column(c).Padding(6, 10).Gap(3).FillWidth().Children(func() {
					for i, entry := range prof.Top {
						idx := i
						sel := a.selectedProfIdx == idx
						pct := parsePct(entry.FlatPct)
						if pct == 0 {
							pct = parsePct(entry.CumPct)
						}
						barCol := p.Accent
						if pct >= 25 {
							barCol = p.Error
						} else if pct >= 10 {
							barCol = p.Warning
						}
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
							a.selectedProfIdx = idx
							if entry.File != "" {
								if target := a.resolveWorkspaceFile(entry.File); target != "" {
									a.pushHistory()
									a.navigateTo(target, entry.Line, 1)
									a.statusMsg = fmt.Sprintf("跳转到热点源码 %s:%d", filepath.Base(target), entry.Line)
								}
							}
						}
					}
				})
			})

			// Right: Selected Hotspot Detail Card
			cur := prof.Top[a.selectedProfIdx]
			ui.Column(c).Width(310).Shrink(0).FillHeight().Background(p.GroupBg).Padding(10, 12).Gap(8).Children(func() {
				ui.Text(c, "热点函数详情").FontSize(11).Bold().TextColor(p.TextDim)
				ui.Column(c).FillWidth().Padding(8, 10).Gap(6).Background(p.CardBg).
					Radius(theme.RadiusTab).BorderWidth(1).BorderColor(p.Border).Children(func() {
					ui.Text(c, cur.Function).FontSize(12).Bold().TextColor(p.Text)
					ui.Row(c).Gap(12).Children(func() {
						ui.Textf(c, "Flat: %s (%s)", cur.Flat, cur.FlatPct).FontSize(11).Bold().TextColor(p.Warning)
						ui.Textf(c, "Cum: %s (%s)", cur.Cum, cur.CumPct).FontSize(11).TextColor(p.Accent)
					})
					ui.Textf(c, "累计占比 (Sum): %s", cur.SumPct).FontSize(10.5).TextColor(p.TextMuted)
					if cur.File != "" {
						ui.Textf(c, "源码位置: %s:%d", cur.File, cur.Line).FontSize(10.5).TextColor(p.TextDim)
						if wincPillBtn(c, p, "prof-jump-src", "跳转到热点源码", false) {
							if target := a.resolveWorkspaceFile(cur.File); target != "" {
								a.pushHistory()
								a.navigateTo(target, cur.Line, 1)
							} else {
								a.statusMsg = "该热点位于标准库或第三方依赖: " + cur.File
							}
						}
					}
				})
				if prof.Summary != "" {
					ui.Text(c, "采样摘要").FontSize(11).Bold().TextColor(p.TextDim)
					ui.Text(c, prof.Summary).FontSize(10.5).TextColor(p.TextMuted)
				}
			})
		})
	})
}

func (a *App) currentPkgPattern() string {
	if tab := a.currentTab(); tab != nil && tab.doc.RelPath != "" && !strings.HasPrefix(tab.doc.RelPath, "..") {
		dir := filepath.ToSlash(filepath.Dir(tab.doc.RelPath))
		if dir != "." && dir != "" {
			return "./" + dir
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
	a.statusMsg = fmt.Sprintf("正在运行 go test %s...", pkg)
	go func() {
		defer cancel()
		rep, err := a.eng.RunTests(ctx, gotools.TestRequest{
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
				a.statusMsg = "测试运行失败: " + err.Error()
			} else {
				a.selectedTestKey = ""
				if cov && len(rep.Coverage) > 0 {
					a.testShowCovOverlay = true
					a.statusMsg = fmt.Sprintf("Tests %s: %d 通过, %d 失败 · 覆盖率 %.1f%%", pkg, rep.Passed, rep.Failed, rep.CoveragePct)
				} else {
					a.statusMsg = fmt.Sprintf("Tests %s: %d 通过, %d 失败", pkg, rep.Passed, rep.Failed)
				}
			}
		})
	}()
}

func (a *App) debugSingleTest(pkg, testName string) {
	if pkg == "" {
		pkg = "."
	}
	a.showBottom = true
	a.bottomTab = bottomDebug
	a.statusMsg = fmt.Sprintf("正在启动 Delve 调试 %s...", testName)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, err := a.eng.DebugLaunch(ctx, dap.LaunchConfig{
			Mode:    "test",
			Program: pkg,
			Args:    []string{"-test.run", "^" + regexp.QuoteMeta(testName) + "$"},
		})
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			if err != nil {
				a.statusMsg = "启动测试调试失败: " + err.Error()
			} else {
				a.statusMsg = "正在调试测试: " + testName
			}
		})
	}()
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
