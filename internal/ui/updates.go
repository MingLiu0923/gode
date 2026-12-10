package ui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gode/internal/buildinfo"
	"gode/internal/theme"
)

var (
	relaunchAppFunc       = buildinfo.Relaunch
	quitAppFunc           = func() { mygo.App.Quit() }
	forceExitAppFunc      = os.Exit
	relaunchWatchdogDelay = 4 * time.Second

	relaunchMu       sync.Mutex
	relaunchWatchdog *time.Timer
	relaunchStarted  atomic.Bool
)

// checkForUpdatesAsync checks GitHub Releases (banmashushu/gode) for a newer version.
// When manual is false (startup check), network errors are kept quiet in the status bar.
func (a *App) checkForUpdatesAsync(manual bool) {
	if a.updateChecking {
		return
	}
	a.updateChecking = true
	a.updateActionErr = ""
	if manual {
		a.updateErr = ""
		a.statusMsg = "正在检查 Gode 更新..."
	}
	curVer := buildinfo.Current().Version
	repoDir := ""
	if a.eng != nil {
		repoDir = a.eng.RootDir()
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		res, err := buildinfo.CheckForUpdates(ctx, curVer, repoDir)
		apply := func() {
			a.updateChecking = false
			a.updateChecked = true
			if err != nil {
				if manual {
					a.updateErr = err.Error()
					a.statusMsg = "检查更新失败: " + err.Error()
				}
				return
			}
			a.updateErr = ""
			a.updateResult = res
			if res.HasUpdate {
				a.statusMsg = fmt.Sprintf("发现 Gode 新版本 %s（可在「设置 → 关于 Gode 与更新」升级）", res.Latest)
			} else if manual {
				a.statusMsg = fmt.Sprintf("当前已是最新版本 (%s)", res.Current)
			}
		}
		if a.win != nil {
			a.win.Update(apply)
		} else {
			apply()
		}
	}()
}

// startSelfUpdateAsync downloads the platform release archive, verifies its SHA256
// checksum against SHA256SUMS.txt, and atomically replaces the installed binary/bundle.
func (a *App) startSelfUpdateAsync() {
	if a.updateDownloading || !a.updateResult.HasUpdate || a.updateResult.AssetURL == "" {
		return
	}
	a.updateDownloading = true
	a.updateActionErr = ""
	a.updateDLProgress = 0
	a.updateDLText = "正在连接 GitHub Releases..."
	res := a.updateResult

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		needsRelaunch, err := buildinfo.DownloadAndApplyUpdate(ctx, res, func(done, total int64) {
			var pct float32
			label := fmt.Sprintf("已下载 %.1f MB", float64(done)/(1024*1024))
			if total > 0 {
				pct = float32(done) / float32(total)
				if pct > 1 {
					pct = 1
				}
				label = fmt.Sprintf("正在下载 %s (%.1f / %.1f MB · %d%%)",
					res.AssetName,
					float64(done)/(1024*1024),
					float64(total)/(1024*1024),
					int(pct*100),
				)
			}
			applyProg := func() {
				a.updateDLProgress = pct
				a.updateDLText = label
			}
			if a.win != nil {
				a.win.Update(applyProg)
			} else {
				applyProg()
			}
		})
		finish := func() {
			a.updateDownloading = false
			if err != nil {
				a.updateActionErr = err.Error()
				a.updateDLText = ""
				a.statusMsg = "自动更新失败: " + err.Error()
				return
			}
			a.updateDLProgress = 1
			a.updateNeedsRelaunch = needsRelaunch
			if needsRelaunch {
				dlText := fmt.Sprintf("已校验 SHA256 并就绪 %s，点击「立即重启」完成更新", res.Latest)
				statusText := fmt.Sprintf("Gode %s 已就绪，重启后生效", res.Latest)
				a.updateDLText = dlText
				a.statusMsg = statusText
				for _, other := range snapshotWindowApps() {
					if other == nil || other == a {
						continue
					}
					otherApp := other
					otherApp.postUI(func() {
						otherApp.updateResult = res
						otherApp.updateNeedsRelaunch = true
						otherApp.updateDLProgress = 1
						otherApp.updateDLText = dlText
						otherApp.statusMsg = statusText
					})
				}
			} else {
				a.updateDLText = fmt.Sprintf("已启动 %s 安装程序", res.Latest)
				a.statusMsg = a.updateDLText
			}
		}
		if a.win != nil {
			a.win.Update(finish)
		} else {
			finish()
		}
	}()
}

func stopRelaunchWatchdog() {
	relaunchMu.Lock()
	if relaunchWatchdog != nil {
		relaunchWatchdog.Stop()
		relaunchWatchdog = nil
	}
	relaunchMu.Unlock()
}

func cancelPendingRelaunchUI() {
	stopRelaunchWatchdog()
	relaunchStarted.Store(false)
	buildinfo.CancelPendingRelaunch()
	for _, app := range snapshotWindowApps() {
		if app == nil {
			continue
		}
		target := app
		target.postUI(func() {
			target.updateRelaunching = false
		})
	}
}

// relaunchAfterUpdate preserves all open workspace windows/sessions, arms the
// post-exit updater/relaunch helper, and triggers a graceful application quit
// off the current UI render frame so AppKit/MyGo never deadlocks on restart.
func (a *App) relaunchAfterUpdate() {
	if !relaunchStarted.CompareAndSwap(false, true) {
		return
	}
	a.updateRelaunching = true
	a.updateActionErr = ""
	a.statusMsg = "正在保存会话并重启 Gode..."
	a.updateDLText = "正在保存会话并准备重启..."
	for _, other := range snapshotWindowApps() {
		if other == nil || other == a {
			continue
		}
		target := other
		target.postUI(func() {
			target.updateRelaunching = true
			target.statusMsg = "正在保存会话并重启 Gode..."
		})
	}

	a.winMu.RLock()
	hasWin := a.win != nil
	a.winMu.RUnlock()

	doRelaunch := func() {
		// Freeze open_windows.json with every open window before quitting.
		MarkAppQuitting()

		// Save workspace sessions for every open window (deduplicated).
		seen := make(map[*App]bool)
		for _, app := range snapshotWindowApps() {
			if app != nil && !seen[app] {
				seen[app] = true
				app.saveSession()
			}
		}
		if !seen[a] {
			a.saveSession()
		}

		// When RestoreLastWorkspace is enabled, pass "" so the relaunched Gode
		// restores ALL open project windows from open_windows.json instead of
		// collapsing down to a single CLI-target directory.
		workspaceDir := ""
		if !a.cfg.RestoreLastWorkspace && a.eng != nil {
			workspaceDir = a.eng.RootDir()
		}

		if err := relaunchAppFunc(workspaceDir); err != nil {
			cancelPendingRelaunchUI()
			clearAppQuitting()
			a.updateRelaunching = false
			a.updateActionErr = "重启失败: " + err.Error()
			a.statusMsg = a.updateActionErr
			return
		}

		// Failsafe watchdog: if AppKit / fullscreen teardown stalls during Quit(),
		// exit cleanly after relaunchWatchdogDelay so the detached post-exit helper
		// swaps the .app bundle and relaunches without hanging forever.
		if hasWin && relaunchWatchdogDelay > 0 {
			relaunchMu.Lock()
			if relaunchWatchdog != nil {
				relaunchWatchdog.Stop()
			}
			relaunchWatchdog = time.AfterFunc(relaunchWatchdogDelay, func() {
				forceExitAppFunc(0)
			})
			relaunchMu.Unlock()
		}
		quitAppFunc()
	}

	if hasWin {
		a.postUI(doRelaunch)
	} else {
		doRelaunch()
	}
}

func (a *App) settingsAboutPage(c *ui.Context, p theme.Palette) {
	info := buildinfo.Current()
	repoSlug, repoErr := buildinfo.ReleaseRepo()
	if repoErr != nil || repoSlug == "" {
		repoSlug = buildinfo.DefaultReleaseRepo
	}
	repoURL := "https://github.com/" + repoSlug

	// 1. Version & Author Identity Card
	settingsCard(c, p, "版本与作者信息", func() {
		ui.Row(c).Padding(12, 14).Gap(12).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			ui.Column(c).Grow(1).Gap(3).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "Gode IDE").FontSize(14).Bold().TextColor(p.Text)
					ui.Row(c).Height(20).Padding(0, 7).Center().Radius(4).Background(p.AccentFill.Alpha(0.16)).Children(func() {
						ui.Text(c, info.Label()).FontSize(11).Bold().TextColor(p.Accent)
					})
				})
				ui.Textf(c, "Runtime: %s (%s/%s) · 构建时间: %s", info.GoVersion, info.OS, info.Arch, info.ShortBuildTime()).
					FontSize(11).TextColor(p.TextMuted)
				ui.Text(c, "Author: banmashushu · MIT License · GitHub: "+repoSlug).
					FontSize(11).TextColor(p.TextDim)
			})
			if wincPillBtn(c, p, "about-open-repo", "打开 GitHub", false) {
				if err := buildinfo.OpenURL(repoURL); err != nil {
					a.statusMsg = "打开浏览器失败: " + err.Error()
				}
			}
			if wincPillBtn(c, p, "about-copy-diag", "复制诊断信息", false) {
				goPath, _ := exec.LookPath("go")
				goplsPath, _ := exec.LookPath("gopls")
				dlvPath, _ := exec.LookPath("dlv")
				gitPath, _ := exec.LookPath("git")
				c.WriteClipboard(info.Diagnostics(goPath, goplsPath, dlvPath, gitPath))
				a.statusMsg = "已复制 Gode 诊断信息到剪贴板"
			}
		})

		// Update Check Action Row
		ui.Row(c).Padding(12, 14).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, "软件更新 (GitHub Releases)").FontSize(12.5).Bold().TextColor(p.Text)
				switch {
				case a.updateChecking:
					ui.Textf(c, "正在向 %s 查询最新版本...", repoSlug).FontSize(11).TextColor(p.Accent)
				case a.updateErr != "":
					ui.Text(c, "检查失败: "+a.updateErr).FontSize(11).TextColor(p.Error)
				case a.updateResult.HasUpdate:
					ui.Textf(c, "发现新版本 %s（当前版本 %s）", a.updateResult.Latest, a.updateResult.Current).
						FontSize(11).Bold().TextColor(p.Success)
				case a.updateChecked:
					ui.Textf(c, "✓ 当前已是最新版本 (%s)", info.Label()).FontSize(11).TextColor(p.Success)
				default:
					ui.Text(c, "启动时自动静默检查，也可随时手动检测最新版本").FontSize(11).TextColor(p.TextMuted)
				}
			})
			checkLabel := "检查更新"
			if a.updateChecking {
				checkLabel = "检查中..."
			}
			if wincPillBtn(c, p, "about-check-update", checkLabel, !a.updateResult.HasUpdate) && !a.updateChecking {
				a.checkForUpdatesAsync(true)
			}
		})
	})

	// 2. Available Update Card (Release Notes + SHA256 Self-Update / Browser Download)
	if a.updateResult.HasUpdate {
		ui.Column(c).FillWidth().Padding(14).Gap(10).Background(p.AccentFill.Alpha(0.10)).Radius(theme.RadiusBar).
			BorderWidth(1).BorderColor(p.Accent.Alpha(0.42)).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).Gap(2).Children(func() {
					ui.Textf(c, "新版本可用：%s", a.updateResult.Latest).FontSize(13.5).Bold().TextColor(p.Text)
					if a.updateResult.AssetName != "" {
						ui.Textf(c, "已匹配本机安装包：%s（下载后自动校验 SHA256）", a.updateResult.AssetName).
							FontSize(11).TextColor(p.TextMuted)
					} else {
						ui.Text(c, "当前版本为标签发布或无自动替换包，请前往 GitHub Releases 页面下载").
							FontSize(11).TextColor(p.TextMuted)
					}
				})
				if a.updateNeedsRelaunch {
					btnTxt := "立即重启应用更新"
					if a.updateRelaunching {
						btnTxt = "正在重启..."
					}
					if wincPillBtn(c, p, "about-relaunch", btnTxt, true) && !a.updateRelaunching {
						a.relaunchAfterUpdate()
					}
				} else if a.updateResult.AssetURL != "" {
					btnTxt := "一键下载并更新"
					if a.updateDownloading {
						btnTxt = "正在下载安装..."
					}
					if wincPillBtn(c, p, "about-self-update", btnTxt, true) && !a.updateDownloading {
						a.startSelfUpdateAsync()
					}
				}
				if a.updateResult.ReleaseURL != "" {
					if wincPillBtn(c, p, "about-open-rel", "前往 Release 页面", false) {
						if err := buildinfo.OpenURL(a.updateResult.ReleaseURL); err != nil {
							a.updateActionErr = "打开浏览器失败: " + err.Error()
						}
					}
				}
			})

			if a.updateDownloading || a.updateDLText != "" {
				ui.Column(c).FillWidth().Gap(5).Children(func() {
					if a.updateDLText != "" {
						ui.Text(c, a.updateDLText).FontSize(11).TextColor(p.Text)
					}
					if a.updateDownloading {
						pct := a.updateDLProgress
						if pct < 0.04 {
							pct = 0.04
						}
						ui.Row(c).FillWidth().Height(6).Radius(3).Background(p.Border).Children(func() {
							ui.Box(c).FillHeight().Grow(pct).Radius(3).Background(p.Accent)
							if pct < 1 {
								ui.Box(c).FillHeight().Grow(1 - pct)
							}
						})
					}
				})
			}

			if a.updateActionErr != "" {
				ui.Text(c, "⚠ "+a.updateActionErr).FontSize(11).TextColor(p.Error)
			}

			if notes := strings.TrimSpace(a.updateResult.ReleaseNotes); notes != "" {
				ui.Column(c).FillWidth().Padding(10, 12).Gap(4).Background(p.CardBg).Radius(theme.RadiusRow).
					BorderWidth(1).BorderColor(p.Border).Children(func() {
					ui.Text(c, "发布说明 (Release Notes)").FontSize(11).Bold().TextColor(p.TextDim)
					for idx, line := range strings.Split(notes, "\n") {
						if idx >= 18 {
							ui.Text(c, "… 完整说明请点击「前往 Release 页面」查看").FontSize(10.5).TextColor(p.TextDim)
							break
						}
						trimmed := strings.TrimSpace(line)
						if trimmed == "" {
							continue
						}
						ui.Text(c, trimmed).FontSize(11).TextColor(p.TextMuted)
					}
				})
			}
		})
	}

	// 3. Embedded Changelog Highlights
	if cl := strings.TrimSpace(buildinfo.Changelog()); cl != "" {
		settingsCard(c, p, "更新日志 (CHANGELOG.md)", func() {
			ui.Column(c).Padding(12, 14).Gap(4).FillWidth().Children(func() {
				shown := 0
				for _, line := range strings.Split(cl, "\n") {
					trimmed := strings.TrimSpace(line)
					if trimmed == "" || trimmed == "# Changelog" {
						continue
					}
					if shown >= 24 {
						ui.Text(c, "… 查看完整历史请打开仓库 CHANGELOG.md").FontSize(10.5).TextColor(p.TextDim)
						break
					}
					if strings.HasPrefix(trimmed, "## ") {
						ui.Text(c, strings.TrimPrefix(trimmed, "## ")).FontSize(12).Bold().TextColor(p.Text).Padding(4, 0, 2, 0)
					} else {
						ui.Text(c, trimmed).FontSize(11).TextColor(p.TextMuted)
					}
					shown++
				}
			})
		})
	}
}
