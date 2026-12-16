package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"gode/internal/buildinfo"
	"gode/internal/theme"
)

type aboutUIState struct {
	mdOpts            *markdown.Options
	mdThemeSig        string
	notesLang         string // "", "zh", "en", "all"
	changelogExpanded bool
}

const defaultVisibleChangelogReleases = 5

var (
	relaunchAppFunc       = buildinfo.Relaunch
	quitAppFunc           = func() { mygo.App.Quit() }
	forceExitAppFunc      = os.Exit
	relaunchWatchdogDelay = 4 * time.Second

	relaunchMu       sync.Mutex
	relaunchWatchdog *time.Timer
	relaunchStarted  atomic.Bool
)

func updateCheckMessage(err error) string {
	var limited *buildinfo.RateLimitError
	if errors.As(err, &limited) {
		return fmt.Sprintf(tr("GitHub API 已限流，发布页暂时不可用。请在 %s 后重试。", "GitHub API rate limit reached and the release page is unavailable. Try again after %s."), limited.RetryAt.Local().Format("15:04:05"))
	}
	return err.Error()
}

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

	run := func(publish func(func())) {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		check := buildinfo.CheckForUpdates
		if !manual {
			check = buildinfo.CheckForUpdatesOnStartup
		}
		res, err := check(ctx, curVer, repoDir)
		publish(func() {
			a.updateChecking = false
			a.updateChecked = err == nil
			if err != nil {
				a.updateErr = updateCheckMessage(err)
				if manual {
					a.statusMsg = "检查更新失败: " + a.updateErr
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
		})
	}
	if a.isHeadless() {
		run(func(fn func()) { fn() })
		return
	}
	go run(a.postUI)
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

	run := func(publish func(func())) {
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
			publish(func() {
				a.updateDLProgress = pct
				a.updateDLText = label
			})
		})
		publish(func() {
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
		})
	}
	if a.isHeadless() {
		run(func(fn func()) { fn() })
		return
	}
	go run(a.postUI)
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
	if a.winClosed.Load() {
		return
	}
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

	hasWin := a.windowSnapshot() != nil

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
	} else if a.isHeadless() {
		doRelaunch()
	} else {
		cancelPendingRelaunchUI()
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
					ui.Text(c, "检查失败: "+a.updateErr).FontSize(11).TextColor(p.Error).Wrap()
				case a.updateResult.HasUpdate:
					ui.Textf(c, "发现新版本 %s（当前版本 %s）", a.updateResult.Latest, a.updateResult.Current).
						FontSize(11).Bold().TextColor(p.Success)
				case a.updateChecked:
					ui.Textf(c, "✓ 当前已是最新版本 (%s)", info.Label()).FontSize(11).TextColor(p.Success)
				default:
					ui.Text(c, "启动时自动静默检查，也可随时手动检测最新版本").FontSize(11).TextColor(p.TextMuted)
				}
			})
			if a.updateErr != "" && !a.updateChecking && repoErr == nil {
				if wincPillBtn(c, p, "about-release-fallback", a.tr("打开发布页", "Open releases"), false) {
					if err := buildinfo.OpenURL(repoURL + "/releases/latest"); err != nil {
						a.statusMsg = err.Error()
					}
				}
			}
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
						ui.Text(c, "未找到可验证的本机安装包，请前往 GitHub Releases 页面下载").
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
				effectiveLang := a.effectiveAboutNotesLang()
				renderedNotes, isBilingual := filterBilingualReleaseMarkdown(notes, effectiveLang)
				mdOpts := a.ensureAboutMarkdownOptions(c, p)
				ui.Column(c).FillWidth().Padding(10, 12).Gap(8).Background(p.CardBg).Radius(theme.RadiusRow).
					BorderWidth(1).BorderColor(p.Border).Children(func() {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, a.tr("发布说明 (Release Notes)", "Release Notes")).FontSize(11).Bold().TextColor(p.TextDim).Grow(1)
						if isBilingual {
							a.aboutLangPills(c, p, "about-rel-lang", effectiveLang)
						}
					})
					markdown.View(c.Key("about-release-notes:"+a.updateResult.Latest+":"+effectiveLang), renderedNotes, mdOpts).FillWidth()
				})
			}
		})
	}

	// 3. Embedded Changelog Highlights (Native Markdown + Bilingual Toggle + Full History Expansion)
	if cl := strings.TrimSpace(buildinfo.Changelog()); cl != "" {
		effectiveLang := a.effectiveAboutNotesLang()
		renderedCL, totalReleases, clBilingual := formatChangelogMarkdown(cl, effectiveLang, a.about.changelogExpanded)
		mdOpts := a.ensureAboutMarkdownOptions(c, p)
		settingsCard(c, p, a.tr("更新日志 (CHANGELOG.md)", "Changelog (CHANGELOG.md)"), func() {
			ui.Column(c).Padding(12, 14).Gap(10).FillWidth().Children(func() {
				if clBilingual {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						shownCount := totalReleases
						if !a.about.changelogExpanded && shownCount > defaultVisibleChangelogReleases {
							shownCount = defaultVisibleChangelogReleases
						}
						ui.Textf(c, a.tr("显示最近 %d / %d 个版本", "Showing %d of %d releases"), shownCount, totalReleases).
							FontSize(10.5).TextColor(p.TextDim).Grow(1)
						a.aboutLangPills(c, p, "about-cl-lang", effectiveLang)
					})
				}
				markdown.View(c.Key(fmt.Sprintf("about-changelog:%s:%v", effectiveLang, a.about.changelogExpanded)), renderedCL, mdOpts).FillWidth()
				if totalReleases > defaultVisibleChangelogReleases {
					toggleLabel := fmt.Sprintf(
						a.tr("展开全部历史版本（共 %d 个版本）", "Show all releases (%d total)"),
						totalReleases,
					)
					if a.about.changelogExpanded {
						toggleLabel = fmt.Sprintf(
							a.tr("收起历史版本（仅显示最近 %d 个）", "Collapse history (show latest %d)"),
							defaultVisibleChangelogReleases,
						)
					}
					ui.Row(c).FillWidth().Padding(4, 0, 0, 0).Children(func() {
						if wincPillBtn(c, p, "about-cl-toggle", toggleLabel, false) {
							a.about.changelogExpanded = !a.about.changelogExpanded
						}
					})
				}
			})
		})
	}
}

func (a *App) effectiveAboutNotesLang() string {
	switch a.about.notesLang {
	case "zh", "en", "all":
		return a.about.notesLang
	default:
		if UILocale() == "en" {
			return "en"
		}
		return "zh"
	}
}

func (a *App) ensureAboutMarkdownOptions(c *ui.Context, p theme.Palette) *markdown.Options {
	sig := fmt.Sprintf("%s:%v", p.ID, p.Dark)
	if a.about.mdOpts == nil {
		services := c.Services()
		a.about.mdOpts = &markdown.Options{
			WrapCode: true,
			OnLink: func(dest string) {
				dest = strings.TrimSpace(dest)
				if strings.HasPrefix(dest, "http://") || strings.HasPrefix(dest, "https://") {
					services.OpenURL(dest)
				}
			},
		}
	}
	if a.about.mdThemeSig != sig || a.about.mdOpts.Theme == nil {
		a.about.mdOpts.Theme = buildMarkdownTheme(p, 12)
		a.about.mdThemeSig = sig
	}
	return a.about.mdOpts
}

func (a *App) aboutLangPills(c *ui.Context, p theme.Palette, keyPrefix, activeLang string) {
	opts := []struct {
		id    string
		label string
	}{
		{id: "zh", label: "中文"},
		{id: "en", label: "English"},
		{id: "all", label: a.tr("全部", "All")},
	}
	ui.Row(c.Key(keyPrefix)).Gap(3).Padding(2).Radius(6).Background(p.GroupBg).
		BorderWidth(1).BorderColor(p.Border).Shrink(0).Children(func() {
		for _, opt := range opts {
			active := activeLang == opt.id
			btn := ui.Row(c.Key(keyPrefix+":"+opt.id)).Height(20).Padding(0, 8).Center().
				Radius(4).Cursor(ui.CursorPointer)
			if active {
				btn.Background(p.AccentFill.Alpha(0.22))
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
				a.about.notesLang = opt.id
			}
		}
	})
}

type mdSubSection struct {
	kind    string // "preamble", "zh", "en", "other"
	heading string
	lines   []string
}

func classifyBilingualHeading(line string) (kind string, ok bool) {
	trimmed := strings.TrimSpace(line)
	var title string
	switch {
	case strings.HasPrefix(trimmed, "### "):
		title = strings.TrimSpace(strings.TrimPrefix(trimmed, "### "))
	case strings.HasPrefix(trimmed, "## "):
		title = strings.TrimSpace(strings.TrimPrefix(trimmed, "## "))
	default:
		return "", false
	}
	title = strings.Trim(title, "#* ")
	lower := strings.ToLower(title)
	switch {
	case title == "中文" || strings.HasPrefix(title, "中文") || lower == "chinese" || strings.HasPrefix(lower, "zh"):
		return "zh", true
	case lower == "english" || strings.HasPrefix(lower, "english"):
		return "en", true
	default:
		return "other", true
	}
}

func isMarkdownFenceLine(trimmed string) bool {
	return strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~")
}

// filterBilingualReleaseMarkdown detects `### 中文` / `### English` sections inside
// release notes and filters according to lang ("zh", "en", or "all"), while leaving
// single-language notes untouched.
func filterBilingualReleaseMarkdown(md, lang string) (string, bool) {
	norm := strings.ReplaceAll(strings.TrimSpace(md), "\r\n", "\n")
	if norm == "" {
		return "", false
	}
	var sections []mdSubSection
	cur := mdSubSection{kind: "preamble"}
	hasZH, hasEN := false, false
	inFence := false
	for _, line := range strings.Split(norm, "\n") {
		trimmed := strings.TrimSpace(line)
		if isMarkdownFenceLine(trimmed) {
			inFence = !inFence
		}
		if !inFence {
			if kind, ok := classifyBilingualHeading(line); ok {
				if len(cur.lines) > 0 || cur.heading != "" {
					sections = append(sections, cur)
				}
				if kind == "zh" {
					hasZH = true
				} else if kind == "en" {
					hasEN = true
				}
				cur = mdSubSection{kind: kind, heading: line}
				continue
			}
		}
		cur.lines = append(cur.lines, line)
	}
	if len(cur.lines) > 0 || cur.heading != "" {
		sections = append(sections, cur)
	}
	if !hasZH || !hasEN {
		return norm, false
	}
	if lang == "all" {
		return norm, true
	}
	var out []string
	for _, sec := range sections {
		switch sec.kind {
		case "zh":
			if lang != "zh" {
				continue
			}
			body := strings.TrimSpace(strings.Join(sec.lines, "\n"))
			if body != "" {
				out = append(out, body)
			}
		case "en":
			if lang != "en" {
				continue
			}
			body := strings.TrimSpace(strings.Join(sec.lines, "\n"))
			if body != "" {
				out = append(out, body)
			}
		default:
			body := strings.TrimSpace(strings.Join(sec.lines, "\n"))
			if sec.heading != "" {
				if body != "" {
					out = append(out, sec.heading+"\n\n"+body)
				} else {
					out = append(out, sec.heading)
				}
			} else if body != "" {
				out = append(out, body)
			}
		}
	}
	if len(out) == 0 {
		return norm, true
	}
	return strings.Join(out, "\n\n"), true
}

// formatChangelogMarkdown splits CHANGELOG.md into version entries, applies
// bilingual filtering to any entry containing both Chinese and English sections,
// and optionally limits the rendered entries to the latest few releases.
func formatChangelogMarkdown(raw, lang string, showAll bool) (rendered string, totalReleases int, hasBilingual bool) {
	norm := strings.ReplaceAll(strings.TrimSpace(raw), "\r\n", "\n")
	if norm == "" {
		return "", 0, false
	}
	type releaseBlock struct {
		heading string
		lines   []string
	}
	var blocks []releaseBlock
	var cur *releaseBlock
	inFence := false
	for _, line := range strings.Split(norm, "\n") {
		trimmed := strings.TrimSpace(line)
		if isMarkdownFenceLine(trimmed) {
			inFence = !inFence
		}
		if !inFence && cur == nil && strings.HasPrefix(trimmed, "# ") {
			// Skip top-level "# Changelog" title because the card header already displays it.
			continue
		}
		if !inFence && strings.HasPrefix(trimmed, "## ") {
			blocks = append(blocks, releaseBlock{heading: trimmed})
			cur = &blocks[len(blocks)-1]
			continue
		}
		if cur != nil {
			cur.lines = append(cur.lines, line)
		}
	}
	if len(blocks) == 0 {
		filtered, bi := filterBilingualReleaseMarkdown(norm, lang)
		return filtered, 1, bi
	}
	totalReleases = len(blocks)
	visible := blocks
	if !showAll && len(visible) > defaultVisibleChangelogReleases {
		visible = visible[:defaultVisibleChangelogReleases]
	}
	parts := make([]string, 0, len(visible))
	for _, b := range visible {
		body := strings.TrimSpace(strings.Join(b.lines, "\n"))
		filtered, bi := filterBilingualReleaseMarkdown(body, lang)
		if bi {
			hasBilingual = true
		}
		if filtered != "" {
			parts = append(parts, b.heading+"\n\n"+filtered)
		} else {
			parts = append(parts, b.heading)
		}
	}
	return strings.Join(parts, "\n\n"), totalReleases, hasBilingual
}
