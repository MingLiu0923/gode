package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"gode/internal/config"
	"gode/internal/dap"
	"gode/internal/theme"
)

func (a *App) activeRunConfig() *config.RunConfig {
	for i := range a.runConfigs.Configs {
		if a.runConfigs.Configs[i].Name == a.runConfigs.Active {
			return &a.runConfigs.Configs[i]
		}
	}
	if len(a.runConfigs.Configs) > 0 {
		a.runConfigs.Active = a.runConfigs.Configs[0].Name
		return &a.runConfigs.Configs[0]
	}
	return nil
}

func (a *App) persistRunConfigs() {
	if a.cfgPath != config.DefaultPath() {
		return
	}
	_ = config.SaveRunConfigs(a.eng.RootDir(), a.runConfigs)
}

func (a *App) openRunConfigModal(prefill *config.RunConfig) {
	a.runConfigOpen = true
	if prefill != nil {
		// Check if matching package+mode already exists; otherwise append.
		for i, rc := range a.runConfigs.Configs {
			if rc.Package == prefill.Package && rc.Mode == prefill.Mode {
				a.runConfigSelIdx = i
				a.runConfigs.Active = rc.Name
				return
			}
		}
		a.runConfigs.Configs = append(a.runConfigs.Configs, *prefill)
		a.runConfigSelIdx = len(a.runConfigs.Configs) - 1
		a.runConfigs.Active = prefill.Name
		a.persistRunConfigs()
		return
	}
	if len(a.runConfigs.Configs) == 0 {
		pkg := "."
		mode := "debug"
		if tab := a.currentTab(); tab != nil && tab.doc.RelPath != "" {
			dir := filepath.ToSlash(filepath.Dir(filepath.ToSlash(tab.doc.RelPath)))
			if dir != "." && dir != "" {
				pkg = "./" + dir
			}
			if strings.HasSuffix(tab.doc.RelPath, "_test.go") {
				mode = "test"
			}
		}
		a.runConfigs.Configs = []config.RunConfig{{
			Name:    filepath.Base(a.eng.RootDir()) + " (" + pkg + ")",
			Mode:    mode,
			Package: pkg,
		}}
		a.runConfigs.Active = a.runConfigs.Configs[0].Name
		a.runConfigSelIdx = 0
		a.persistRunConfigs()
	} else {
		for i, rc := range a.runConfigs.Configs {
			if rc.Name == a.runConfigs.Active {
				a.runConfigSelIdx = i
				break
			}
		}
	}
}

// runConfigInTerminal executes rc inside the built-in Ghostty terminal with Env, BuildFlags, WorkDir, and Args.
func (a *App) runConfigInTerminal(rc config.RunConfig) {
	pkg := strings.TrimSpace(rc.Package)
	if pkg == "" {
		pkg = "."
	}
	workDir := a.eng.RootDir()
	if wd := strings.TrimSpace(rc.WorkDir); wd != "" {
		if filepath.IsAbs(wd) {
			workDir = wd
		} else {
			workDir = filepath.Join(a.eng.RootDir(), wd)
		}
	}
	a.showBottom = true
	a.bottomTab = bottomTerminal
	title := "run · " + rc.Name
	if strings.TrimSpace(rc.Name) == "" {
		title = "run · " + filepath.Base(pkg)
	}
	sess := a.spawnTerminalSessionInDir(title, workDir)

	var sb strings.Builder
	for k, v := range config.ParseEnvMap(rc.Env) {
		sb.WriteString(fmt.Sprintf("%s=%q ", k, v))
	}
	if rc.Mode == "test" {
		sb.WriteString("go test -v ")
	} else {
		sb.WriteString("go run ")
	}
	flags := strings.TrimSpace(rc.BuildFlags)
	if flags == "" && strings.Contains(a.eng.LSPStatus(), "-mod=readonly") {
		flags = "-mod=readonly"
	}
	if flags != "" {
		sb.WriteString(flags + " ")
	}
	sb.WriteString(pkg)
	if args := strings.TrimSpace(rc.Args); args != "" {
		sb.WriteString(" " + args)
	}
	cmdLine := sb.String() + "\n"
	if sess != nil && sess.term != nil {
		go func(t *terminal.Terminal, line string) {
			time.Sleep(180 * time.Millisecond)
			t.Send([]byte(line))
		}(sess.term, cmdLine)
	}
	a.statusMsg = "正在运行配置: " + rc.Name
}

// debugRunConfig launches Delve DAP using rc's exact Mode, Package, Args, Env, BuildFlags, and WorkDir.
func (a *App) debugRunConfig(rc config.RunConfig) {
	pkg := strings.TrimSpace(rc.Package)
	if pkg == "" {
		pkg = "."
	}
	mode := rc.Mode
	if mode != "test" {
		mode = "debug"
	}
	a.showBottom = true
	a.bottomTab = bottomDebug
	a.statusMsg = fmt.Sprintf("正在调试配置 %s (%s)...", rc.Name, pkg)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, err := a.eng.DebugLaunch(ctx, dap.LaunchConfig{
			Mode:       mode,
			Program:    pkg,
			Args:       config.SplitArgs(rc.Args),
			Env:        config.ParseEnvMap(rc.Env),
			WorkDir:    strings.TrimSpace(rc.WorkDir),
			BuildFlags: strings.TrimSpace(rc.BuildFlags),
		})
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			if err != nil {
				a.statusMsg = "启动调试失败: " + err.Error()
			} else {
				a.statusMsg = fmt.Sprintf("正在调试 %s (%s)", rc.Name, mode)
			}
		})
	}()
}

// runConfigModal renders GoLand's Run/Debug Configurations editor modal.
func (a *App) runConfigModal(c *ui.Context, p theme.Palette) {
	if !a.runConfigOpen {
		return
	}
	if a.runConfigSelIdx >= len(a.runConfigs.Configs) {
		a.runConfigSelIdx = max(0, len(a.runConfigs.Configs)-1)
	}

	wincDialog(c, p, &a.runConfigOpen, 700, 470, true, func() {
		ui.Column(c).Fill().Children(func() {
			// Header
			ui.Row(c).Height(42).Padding(0, 14).Gap(8).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				theme.DrawIcon(c, theme.IconPlay, 12.5, p.GitAdd)
				ui.Text(c, "运行与调试配置 (Run / Debug Configurations)").FontSize(13).Bold().TextColor(p.Text).Grow(1)
				if wincPillBtn(c, p, "rc-add", "+ 新建配置", false) {
					n := len(a.runConfigs.Configs) + 1
					rc := config.RunConfig{
						Name:    fmt.Sprintf("Go Build #%d", n),
						Mode:    "debug",
						Package: ".",
					}
					a.runConfigs.Configs = append(a.runConfigs.Configs, rc)
					a.runConfigSelIdx = len(a.runConfigs.Configs) - 1
					a.runConfigs.Active = rc.Name
					a.persistRunConfigs()
				}
				if wincIconBtn(c, p, "rc-close", theme.IconClose, 22, false, false, "关闭") {
					a.runConfigOpen = false
				}
			})

			// Body: left config list + right form
			ui.Row(c).Grow(1).FillWidth().AlignItems(ui.Stretch).Children(func() {
				// Left sidebar list
				ui.Column(c).Width(205).Shrink(0).FillHeight().Background(p.GroupBg).
					BorderWidth(0, 1, 0, 0).BorderColor(p.Border).Padding(8).Gap(3).Children(func() {
					ui.Scroll(c).Grow(1).FillWidth().Children(func() {
						ui.Column(c).Gap(2).Children(func() {
							for i, rc := range a.runConfigs.Configs {
								idx := i
								sel := idx == a.runConfigSelIdx
								row := ui.Row(c.Key(fmt.Sprintf("rc-item-%d", idx))).Height(28).Padding(0, 8).Gap(6).
									AlignItems(ui.Center).Radius(theme.RadiusRow)
								if sel {
									row.Background(p.CurrentFile)
								} else if row.Hovered() {
									row.Background(p.Hover)
								}
								row.Children(func() {
									ic := theme.IconPlay
									col := p.GitAdd
									if rc.Mode == "test" {
										ic = theme.IconTest
										col = p.Accent
									}
									theme.DrawIcon(c, ic, 11, col)
									lbl := ui.Text(c, rc.Name).FontSize(11.5).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
									if sel {
										lbl.Bold().TextColor(p.Text)
									} else {
										lbl.TextColor(p.TextMuted)
									}
								})
								if row.Clicked() {
									a.runConfigSelIdx = idx
									a.runConfigs.Active = rc.Name
									a.persistRunConfigs()
								}
							}
						})
					})
				})

				// Right editor form
				ui.Column(c).Grow(1).MinWidth(0).FillHeight().Padding(14, 16).Gap(10).Children(func() {
					if len(a.runConfigs.Configs) == 0 {
						ui.Text(c, "点击右上角「+ 新建配置」创建运行参数与环境变量。").FontSize(12).TextColor(p.TextMuted)
						return
					}
					rc := &a.runConfigs.Configs[a.runConfigSelIdx]
					fieldRow := func(label string, val *string, placeholder string) {
						ui.Row(c).Gap(10).AlignItems(ui.Center).FillWidth().Children(func() {
							ui.Text(c, label).FontSize(11.5).TextColor(p.TextMuted).Width(92)
							ui.TextInput(c, val).Grow(1).Placeholder(placeholder)
						})
					}

					prevName := rc.Name
					fieldRow("配置名称", &rc.Name, "例如: API Server")
					if rc.Name != prevName {
						a.runConfigs.Active = rc.Name
					}
					ui.Row(c).Gap(10).AlignItems(ui.Center).FillWidth().Children(func() {
						ui.Text(c, "运行类型").FontSize(11.5).TextColor(p.TextMuted).Width(92)
						if wincPillBtn(c, p, "rc-mode-main", "Go Main (go run / debug)", rc.Mode != "test") {
							rc.Mode = "debug"
						}
						if wincPillBtn(c, p, "rc-mode-test", "Go Test (go test)", rc.Mode == "test") {
							rc.Mode = "test"
						}
					})
					fieldRow("目标包路径", &rc.Package, "./cmd/server 或 .")
					fieldRow("程序参数 Args", &rc.Args, "--port=8080 --config=dev.yaml")
					fieldRow("环境变量 Env", &rc.Env, "APP_ENV=local;DEBUG=1")
					fieldRow("Build Flags", &rc.BuildFlags, "-tags=integration -race")
					fieldRow("工作目录 Cwd", &rc.WorkDir, "留空默认当前工作区根目录")
				})
			})

			// Footer
			ui.Row(c).Height(50).Padding(0, 14).Gap(8).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
				if len(a.runConfigs.Configs) > 0 {
					if wincDangerBtn(c, p, "rc-del", "删除配置") {
						a.runConfigs.Configs = append(a.runConfigs.Configs[:a.runConfigSelIdx], a.runConfigs.Configs[a.runConfigSelIdx+1:]...)
						if a.runConfigSelIdx >= len(a.runConfigs.Configs) {
							a.runConfigSelIdx = max(0, len(a.runConfigs.Configs)-1)
						}
						if len(a.runConfigs.Configs) > 0 {
							a.runConfigs.Active = a.runConfigs.Configs[a.runConfigSelIdx].Name
						} else {
							a.runConfigs.Active = ""
						}
						a.persistRunConfigs()
					}
				}
				ui.Box(c).Grow(1)
				if wincPillBtn(c, p, "rc-save", "保存", false) {
					a.persistRunConfigs()
					a.runConfigOpen = false
					a.statusMsg = "已保存运行配置"
				}
				if len(a.runConfigs.Configs) > 0 {
					cur := a.runConfigs.Configs[a.runConfigSelIdx]
					if wincPillBtn(c, p, "rc-dbg-now", "Debug 调试", false) {
						a.persistRunConfigs()
						a.runConfigOpen = false
						a.debugRunConfig(cur)
					}
					if wincPillBtn(c, p, "rc-run-now", "▶ 运行", true) {
						a.persistRunConfigs()
						a.runConfigOpen = false
						a.runConfigInTerminal(cur)
					}
				}
			})
		})
	})
}
