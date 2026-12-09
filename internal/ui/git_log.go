package ui

import (
	"context"
	"fmt"
	"hash/fnv"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"

	"gode/internal/git"
	"gode/internal/keymap"
	"gode/internal/theme"
)

// Exact 8-color multi-lane commit graph palette matching Winc's parallel branch graph.
var gitGraphLaneColors = [8]ui.Color{
	ui.Hex("#3B82F6"), // Blue
	ui.Hex("#22C55E"), // Green
	ui.Hex("#A855F7"), // Purple
	ui.Hex("#F59E0B"), // Amber
	ui.Hex("#EF4444"), // Red
	ui.Hex("#06B6D4"), // Cyan
	ui.Hex("#EC4899"), // Pink
	ui.Hex("#14B8A6"), // Teal
}

var (
	gitAvatarDarkPalette = [10]ui.Color{
		ui.Hex("#F5A6A6"),
		ui.Hex("#C4B5FD"),
		ui.Hex("#93C5FD"),
		ui.Hex("#86EFAC"),
		ui.Hex("#FCD34D"),
		ui.Hex("#F9A8D4"),
		ui.Hex("#67E8F9"),
		ui.Hex("#FDA4AF"),
		ui.Hex("#A5B4FC"),
		ui.Hex("#5EEAD4"),
	}
	gitAvatarLightPalette = [10]ui.Color{
		ui.Hex("#DC4C64"),
		ui.Hex("#7C3AED"),
		ui.Hex("#2563EB"),
		ui.Hex("#16A34A"),
		ui.Hex("#D97706"),
		ui.Hex("#DB2777"),
		ui.Hex("#0891B2"),
		ui.Hex("#E11D48"),
		ui.Hex("#4F46E5"),
		ui.Hex("#0D9488"),
	}
)

type gitLogUIState struct {
	detailHidden   bool
	draggingDetail bool
	listHandle     ui.Handle
	searchHandle   ui.Handle

	tagOpen bool
	tagName string
	tagRef  string
	tagMsg  string
}

var (
	gitLogStateMu sync.Mutex
	gitLogStates  = map[*App]*gitLogUIState{}
)

func (a *App) gitLogState() *gitLogUIState {
	gitLogStateMu.Lock()
	defer gitLogStateMu.Unlock()
	st, ok := gitLogStates[a]
	if !ok {
		st = &gitLogUIState{}
		gitLogStates[a] = st
	}
	return st
}

func gitLaneColor(_ theme.Palette, lane int) ui.Color {
	idx := ((lane % len(gitGraphLaneColors)) + len(gitGraphLaneColors)) % len(gitGraphLaneColors)
	return gitGraphLaneColors[idx]
}

func authorInitial(name string) string {
	for _, r := range strings.TrimSpace(name) {
		if !unicode.IsSpace(r) {
			return string(unicode.ToUpper(r))
		}
	}
	return "?"
}

func drawAuthorAvatar(c *ui.Context, p theme.Palette, author string, size float32) {
	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.ToLower(strings.TrimSpace(author))))
	idx := int(h.Sum32()) % len(gitAvatarDarkPalette)

	bg := gitAvatarDarkPalette[idx]
	fg := ui.Hex("#151821")
	if !p.Dark {
		bg = gitAvatarLightPalette[idx]
		fg = ui.Hex("#FFFFFF")
	}
	fontSize := size * 0.56
	if fontSize < 8.5 {
		fontSize = 8.5
	}
	ui.Row(c).Width(size).Height(size).Shrink(0).Center().Radius(size / 2).Background(bg).Children(func() {
		ui.Text(c, authorInitial(author)).FontSize(fontSize).Bold().TextColor(fg).SingleLine()
	})
}

func shortCommitHash(hash string) string {
	hash = strings.TrimSpace(hash)
	if len(hash) > 7 {
		return hash[:7]
	}
	return hash
}

func formatCommitRowDate(dateISO, fallback string) string {
	if strings.TrimSpace(dateISO) != "" {
		if t, err := time.Parse(time.RFC3339, dateISO); err == nil {
			lt := t.Local()
			if lt.Year() == time.Now().Year() {
				return lt.Format("01-02 15:04")
			}
			return lt.Format("06-01-02")
		}
	}
	return fallback
}

func formatCommitDetailDate(dateISO, fallback string) string {
	if strings.TrimSpace(dateISO) != "" {
		if t, err := time.Parse(time.RFC3339, dateISO); err == nil {
			return t.Local().Format("2006-01-02 15:04")
		}
	}
	return fallback
}

func (a *App) hasActiveGitLogFilters() bool {
	if strings.TrimSpace(a.gitLogQuery) != "" {
		return true
	}
	if a.gitBranchFilter != "" && a.gitBranchFilter != "ALL" {
		return true
	}
	if strings.TrimSpace(a.gitLogAuthorFilter) != "" {
		return true
	}
	if strings.TrimSpace(a.gitLogDateFilter) != "" {
		return true
	}
	if strings.TrimSpace(a.gitLogPathFilter) != "" {
		return true
	}
	return false
}

func (a *App) clearGitLogFilters() {
	a.gitLogQuery = ""
	a.gitBranchFilter = "ALL"
	a.gitLogAuthorFilter = ""
	a.gitLogDateFilter = ""
	a.gitLogPathFilter = ""
	a.refreshGit()
}

func (a *App) selectGitCommit(sha string) {
	changed := a.gitSelectedSHA != sha
	a.gitSelectedSHA = sha
	if a.gitRepo == nil || sha == "" {
		a.gitSelectedFiles = nil
		return
	}
	repo := a.gitRepo
	if a.win == nil {
		a.gitSelectedFiles = repo.CommitFiles(context.Background(), sha)
		return
	}
	if changed {
		a.gitSelectedFiles = nil
	}
	win := a.win
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		files := repo.CommitFiles(ctx, sha)
		win.Update(func() {
			if a.gitSelectedSHA == sha && a.gitRepo == repo {
				a.gitSelectedFiles = files
			}
		})
	}()
}

func (a *App) selectGitCommitByHash(hash string) {
	hash = strings.TrimSpace(hash)
	if hash == "" {
		return
	}
	for _, cm := range a.gitCommits {
		if cm.FullSHA == hash || cm.SHA == hash || strings.HasPrefix(cm.FullSHA, hash) {
			a.selectGitCommit(cm.SHA)
			return
		}
	}
	a.copyTextFallback(hash)
	a.notifyToast(a.tr("提交不在当前筛选列表", "Commit Not in Current List"),
		a.tr("已复制提交号 ", "Copied SHA ")+shortCommitHash(hash), "info")
}

func (a *App) stepGitCommitSelection(delta int) {
	if len(a.gitCommits) == 0 {
		return
	}
	curIdx := -1
	for i, cm := range a.gitCommits {
		if cm.SHA == a.gitSelectedSHA {
			curIdx = i
			break
		}
	}
	nextIdx := curIdx + delta
	if curIdx < 0 {
		nextIdx = 0
	}
	if nextIdx < 0 {
		nextIdx = 0
	}
	if nextIdx >= len(a.gitCommits) {
		nextIdx = len(a.gitCommits) - 1
	}
	if nextIdx != curIdx {
		a.selectGitCommit(a.gitCommits[nextIdx].SHA)
	}
}

// gitLogIslandView renders Winc's complete Full-Width Bottom Git Log Island Card:
// single-row unified 34px header with search + 4 interactive filter dropdowns,
// collapsible branch tree, true multi-lane parallel commit graph, and detail card.
func (a *App) gitLogIslandView(c *ui.Context, p theme.Palette) {
	uiSt := a.gitLogState()

	ui.Column(c.Key("gitlog-island")).Fill().Radius(theme.RadiusIsland).
		Background(p.CardBg).BorderWidth(1).BorderColor(p.Border).Clip().Children(func() {
		// Single-Row Unified Top Header (34px)
		ui.Row(c.Key("gitlog-island-hdr")).Height(34).Padding(0, 8).Gap(6).
			AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			// Active Git Log tab pill with close ×
			ui.Row(c.Key("gl-tab-pill")).Height(24).Padding(0, 5, 0, 8).Gap(5).
				AlignItems(ui.Center).Radius(theme.RadiusTab).Background(p.Hover).Shrink(0).Children(func() {
				theme.DrawIcon(c, theme.IconGit, 11.5, p.Accent)
				ui.Text(c, a.tr("Git 日志", "Git Log")).FontSize(11.5).Bold().TextColor(p.Text).SingleLine()
				closeBtn := ui.Row(c.Key("gl-tab-close")).Width(16).Height(16).Center().Radius(4).
					Cursor(ui.CursorPointer).Label(a.tr("关闭 Git 日志", "Close Git Log")).
					Transition(theme.HoverTransition())
				if closeBtn.Hovered() {
					closeBtn.Background(p.CurrentFile)
				}
				closeBtn.Children(func() {
					theme.DrawIcon(c, theme.IconClose, 8.5, p.TextMuted)
				})
				if closeBtn.Clicked() {
					a.showGitLog = false
					a.gitLogMax = false
				}
			})

			wincSep(c, p)

			if a.gitStatus.IsRepo {
				if wincIconBtn(c, p, "gl-bt-toggle", theme.IconSidebar, 22, a.branchTreeOpen, false, a.tr("展开/折叠分支树", "Toggle Branch Tree")) {
					a.branchTreeOpen = !a.branchTreeOpen
				}

				// Compact Search Input + 4 Filter Dropdown Chips
				a.gitLogFilterControls(c, p, uiSt, 224)
			}

			ui.Box(c).Grow(1)

			// Right side: commit count + refresh + detail toggle + maximize + collapse
			ui.Row(c).Gap(3).AlignItems(ui.Center).Shrink(0).Children(func() {
				if a.gitStatus.IsRepo {
					cntText := fmt.Sprintf(a.tr("%d 条提交", "%d commits"), len(a.gitCommits))
					if len(a.gitCommits) >= 120 {
						cntText = a.tr("120+ 条提交", "120+ commits")
					}
					ui.Text(c, cntText).FontSize(10.5).TextColor(p.TextDim).Padding(0, 4, 0, 0).SingleLine()

					if wincIconBtn(c, p, "gl-refresh", theme.IconRefresh, 22, false, false, a.tr("刷新提交历史", "Refresh Git Log")) {
						a.refreshGit()
					}
					if wincIconBtn(c, p, "gl-detail-toggle", theme.IconDockR, 22, !uiSt.detailHidden, false, a.tr("显示/隐藏提交详情", "Toggle Commit Details")) {
						uiSt.detailHidden = !uiSt.detailHidden
					}
					wincSep(c, p)
				}
				if wincIconBtn(c, p, "gl-max", theme.IconMax, 22, a.gitLogMax, false, a.tr("最大化 / 还原", "Maximize / Restore")) {
					a.gitLogMax = !a.gitLogMax
				}
				if wincIconBtn(c, p, "gl-collapse", theme.IconChevD, 22, false, false, a.tr("收起 Git 日志", "Collapse Git Log")) {
					a.showGitLog = false
					a.gitLogMax = false
				}
			})
		})

		// 3-Column Body
		a.gitLogBodyView(c, p, false)
	})
}

// gitLogPanelView renders the 3-column Git Log view standalone (callable from bottomDrawerView).
func (a *App) gitLogPanelView(c *ui.Context, p theme.Palette) {
	a.gitLogBodyView(c, p, true)
}

func (a *App) gitLogFilterControls(c *ui.Context, p theme.Palette, uiSt *gitLogUIState, searchW float32) {
	sf := ui.SearchField(c.Key("gl-search-field"), &a.gitLogQuery).
		Bind(&uiSt.searchHandle).
		Width(searchW).Height(24).Shrink(0).
		Label(a.tr("筛选提交", "Filter Commits")).
		Placeholder(fmt.Sprintf(a.tr("按说明或提交号筛选 (%s)", "Filter by message or SHA (%s)"), keymap.DisplayStroke("⌘F")))
	if sf.Changed() || sf.Submitted() {
		a.refreshGit()
	}

	filterChip := func(key, label, val string, active bool, menuFn func(m *ui.Menu)) {
		chip := ui.Row(c.Key(key)).Height(23).Padding(0, 6).Gap(4).
			AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).Shrink(0).
			Transition(theme.HoverTransition())
		if active {
			chip.Background(p.Accent.Alpha(0.14)).BorderWidth(1).BorderColor(p.Accent.Alpha(0.35))
			if chip.Hovered() {
				chip.Background(p.Accent.Alpha(0.22))
			}
		} else if chip.Hovered() {
			chip.Background(p.Hover)
		}
		chip.Children(func() {
			ui.Text(c, label).FontSize(11).TextColor(p.TextDim).SingleLine()
			valTxt := ui.Text(c, val).FontSize(11).MaxWidth(96).SingleLine().Ellipsis("…")
			if active {
				valTxt.Bold().TextColor(p.Accent)
			} else {
				valTxt.TextColor(p.TextMuted)
			}
			theme.DrawIcon(c, theme.IconChevD, 8.5, p.TextDim)
		})
		chip.Menu(menuFn)
	}

	// 0. Multi-Root Repo Selector Chip
	if a.eng != nil && a.eng.IsMultiRoot() {
		roots := a.eng.WorkspaceRoots()
		activeDir := filepath.Clean(a.activeGitRootDir())
		repoVal := filepath.Base(activeDir)
		for _, r := range roots {
			if filepath.Clean(r.Dir) == activeDir {
				repoVal = r.Name
				break
			}
		}
		filterChip("gl-flt-repo", a.tr("仓库", "Repo"), repoVal, true, func(m *ui.Menu) {
			for _, r := range roots {
				rc := r
				lbl := rc.Name
				if st, ok := a.gitStatusByRoot[filepath.Clean(rc.Dir)]; ok && st.IsRepo && st.Branch != "" {
					lbl += "  (" + st.Branch + ")"
				}
				if m.Item(lbl).Checked(filepath.Clean(rc.Dir) == activeDir).Chosen() {
					a.setActiveGitRoot(rc.Dir)
				}
			}
		})
	}

	// 1. Branch Filter Chip
	brVal := a.tr("全部", "All")
	brActive := false
	switch a.gitBranchFilter {
	case "", "ALL":
		brVal = a.tr("全部", "All")
	case "--branches":
		brVal = a.tr("本地", "Local")
		brActive = true
	case "--remotes":
		brVal = a.tr("远程", "Remote")
		brActive = true
	default:
		brVal = a.gitBranchFilter
		brActive = true
	}
	filterChip("gl-flt-branch", a.tr("分支", "Branch"), brVal, brActive, func(m *ui.Menu) {
		m.MaxWidth(260)
		if m.Item(a.tr("全部分支", "All Branches")).Checked(a.gitBranchFilter == "" || a.gitBranchFilter == "ALL").Chosen() {
			a.gitBranchFilter = "ALL"
			a.refreshGit()
		}
		if m.Item(a.tr("仅本地分支", "Local Branches")).Checked(a.gitBranchFilter == "--branches").Chosen() {
			a.gitBranchFilter = "--branches"
			a.refreshGit()
		}
		if m.Item(a.tr("仅远程分支", "Remote Branches")).Checked(a.gitBranchFilter == "--remotes").Chosen() {
			a.gitBranchFilter = "--remotes"
			a.refreshGit()
		}
		sortMode := a.branchSortMode()
		if len(a.gitLocalBranches) > 0 {
			m.Separator()
			sortedLocal := git.SortBranches(a.gitLocalBranches, sortMode)
			limit := len(sortedLocal)
			if limit > 25 {
				limit = 25
			}
			for _, b := range sortedLocal[:limit] {
				name := b.Name
				if m.Item(name).Checked(a.gitBranchFilter == name).Chosen() {
					a.gitBranchFilter = name
					a.refreshGit()
				}
			}
		}
		if len(a.gitRemoteBranches) > 0 {
			m.Separator()
			sortedRemote := git.SortBranches(a.gitRemoteBranches, sortMode)
			limit := len(sortedRemote)
			if limit > 15 {
				limit = 15
			}
			for _, b := range sortedRemote[:limit] {
				name := b.Name
				if m.Item(name).Checked(a.gitBranchFilter == name).Chosen() {
					a.gitBranchFilter = name
					a.refreshGit()
				}
			}
		}
		if len(a.gitTags) > 0 {
			m.Separator()
			limit := len(a.gitTags)
			if limit > 10 {
				limit = 10
			}
			for _, tg := range a.gitTags[:limit] {
				tag := tg
				if m.Item("# " + tag).Checked(a.gitBranchFilter == tag).Chosen() {
					a.gitBranchFilter = tag
					a.refreshGit()
				}
			}
		}
	})

	// 2. Author Filter Chip
	auVal := a.tr("全部", "All")
	auActive := strings.TrimSpace(a.gitLogAuthorFilter) != ""
	if auActive {
		auVal = a.gitLogAuthorFilter
	}
	filterChip("gl-flt-author", a.tr("作者", "Author"), auVal, auActive, func(m *ui.Menu) {
		m.MaxWidth(240)
		if m.Item(a.tr("全部作者", "All Authors")).Checked(!auActive).Chosen() {
			a.gitLogAuthorFilter = ""
			a.refreshGit()
		}
		if len(a.gitLogAuthors) > 0 {
			m.Separator()
			for _, au := range a.gitLogAuthors {
				author := au
				if m.Item(author).Checked(a.gitLogAuthorFilter == author).Chosen() {
					a.gitLogAuthorFilter = author
					a.refreshGit()
				}
			}
		}
	})

	// 3. Date Filter Chip
	dateVal := a.tr("全部", "All")
	dateActive := strings.TrimSpace(a.gitLogDateFilter) != ""
	switch a.gitLogDateFilter {
	case "24 hours ago":
		dateVal = a.tr("24 小时", "24h")
	case "7 days ago":
		dateVal = a.tr("7 天", "7d")
	case "30 days ago":
		dateVal = a.tr("30 天", "30d")
	default:
		if dateActive {
			dateVal = a.gitLogDateFilter
		}
	}
	filterChip("gl-flt-date", a.tr("日期", "Date"), dateVal, dateActive, func(m *ui.Menu) {
		opts := []struct {
			label string
			val   string
		}{
			{a.tr("全部日期", "All Time"), ""},
			{a.tr("最近 24 小时", "Last 24 Hours"), "24 hours ago"},
			{a.tr("最近 7 天", "Last 7 Days"), "7 days ago"},
			{a.tr("最近 30 天", "Last 30 Days"), "30 days ago"},
		}
		for _, opt := range opts {
			o := opt
			if m.Item(o.label).Checked(a.gitLogDateFilter == o.val).Chosen() {
				a.gitLogDateFilter = o.val
				a.refreshGit()
			}
		}
	})

	// 4. Path Filter Chip
	pathVal := a.tr("全部", "All")
	pathActive := strings.TrimSpace(a.gitLogPathFilter) != ""
	if pathActive {
		pathVal = filepath.Base(a.gitLogPathFilter)
	}
	filterChip("gl-flt-path", a.tr("路径", "Path"), pathVal, pathActive, func(m *ui.Menu) {
		m.MaxWidth(280)
		if m.Item(a.tr("全部路径", "All Paths")).Checked(!pathActive).Chosen() {
			a.gitLogPathFilter = ""
			a.refreshGit()
		}
		if rel := filepath.ToSlash(a.activeRelPath()); rel != "" {
			m.Separator()
			if m.Item(a.tr("当前文件: ", "Current File: ") + filepath.Base(rel)).Checked(a.gitLogPathFilter == rel).Chosen() {
				a.gitLogPathFilter = rel
				a.refreshGit()
			}
			if dir := filepath.ToSlash(filepath.Dir(rel)); dir != "" && dir != "." {
				if m.Item(a.tr("当前目录: ", "Current Dir: ") + dir).Checked(a.gitLogPathFilter == dir).Chosen() {
					a.gitLogPathFilter = dir
					a.refreshGit()
				}
			}
		}
		if pathActive {
			m.Separator()
			if m.Item(a.tr("清除路径筛选 (", "Clear Path (") + a.gitLogPathFilter + ")").Chosen() {
				a.gitLogPathFilter = ""
				a.refreshGit()
			}
		}
	})

	// 5. Clear Filters Chip (only when any filter is active)
	if a.hasActiveGitLogFilters() {
		clr := ui.Row(c.Key("gl-flt-clear")).Height(22).Padding(0, 7).Gap(4).
			AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).Shrink(0).
			Background(p.Error.Alpha(0.12)).Transition(theme.HoverTransition())
		if clr.Hovered() {
			clr.Background(p.Error.Alpha(0.22))
		}
		clr.Children(func() {
			theme.DrawIcon(c, theme.IconClose, 8.5, p.Error)
			ui.Text(c, a.tr("清除筛选", "Clear")).FontSize(10.5).Bold().TextColor(p.Error).SingleLine()
		})
		if clr.Clicked() {
			a.clearGitLogFilters()
		}
	}
}

func (a *App) gitLogBodyView(c *ui.Context, p theme.Palette, standaloneToolbar bool) {
	if !a.gitStatus.IsRepo {
		ui.Column(c).Grow(1).FillWidth().Center().Gap(6).Children(func() {
			theme.DrawIcon(c, theme.IconGit, 18, p.TextDim)
			ui.Text(c, a.tr("当前工作区不是 Git 仓库", "Workspace is not a Git repository")).FontSize(12).TextColor(p.TextMuted)
		})
		return
	}
	if a.btCollapsed == nil {
		a.btCollapsed = make(map[string]bool)
	}
	uiSt := a.gitLogState()

	// Scoped keyboard navigation inside Git Log list
	uiSt.listHandle.OnShortcut(c, 0, ui.KeyUp, func() {
		a.stepGitCommitSelection(-1)
	})
	uiSt.listHandle.OnShortcut(c, 0, ui.KeyDown, func() {
		a.stepGitCommitSelection(+1)
	})
	uiSt.listHandle.OnShortcut(c, ui.Cmd, ui.KeyC, func() {
		for _, cm := range a.gitCommits {
			if cm.SHA == a.gitSelectedSHA {
				a.copyTextFallback(cm.FullSHA)
				a.notifyToast(a.tr("已复制提交号", "SHA Copied"), cm.FullSHA, "info")
				break
			}
		}
	})
	uiSt.listHandle.OnShortcut(c, ui.Cmd, ui.KeyF, func() {
		uiSt.searchHandle.Focus(c)
	})

	ui.Column(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
		if standaloneToolbar {
			ui.Row(c.Key("gitlog-standalone-flt")).Height(32).Padding(0, 10).Gap(6).
				AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				a.gitLogFilterControls(c, p, uiSt, 180)
				ui.Box(c).Grow(1)
				ui.Textf(c, a.tr("%d 条提交", "%d commits"), len(a.gitCommits)).FontSize(10.5).TextColor(p.TextDim).SingleLine()
			})
		}

		ui.Row(c).Grow(1).FillWidth().MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			// Column 1: Collapsible Branch Tree (200px)
			if a.branchTreeOpen {
				a.gitLogBranchTreeCol(c, p, uiSt)
			}

			// Column 2: True Multi-Lane Parallel Commit Graph + Commit Rows
			a.gitLogGraphCol(c, p, uiSt)

			// Column 3: Resizable Commit Detail & Changed Files Card
			if !uiSt.detailHidden {
				if a.gitLogDetailW < 220 {
					a.gitLogDetailW = 320
				}
				uiSt.draggingDetail = wincVerticalSash(c, p, "gitlog-detail-sash", &a.gitLogDetailW, 240, 560, 320, true)
				a.gitLogDetailCol(c, p, uiSt)
			} else {
				uiSt.draggingDetail = false
			}
		})
	})

	// Floating Rename Branch / Create Tag dialogs
	a.gitLogModals(c, p, uiSt)
}

func (a *App) gitLogBranchTreeCol(c *ui.Context, p theme.Palette, uiSt *gitLogUIState) {
	ui.Column(c.Key("gitlog-bt-col")).Width(200).Shrink(0).FillHeight().
		Background(p.GroupBg).BorderWidth(0, 1, 0, 0).BorderColor(p.Border).
		Transition(theme.SidebarTransition()).Children(func() {
		ui.Scroll(c).Grow(1).FillWidth().Children(func() {
			ui.Column(c).Padding(6, 5).Gap(1).FillWidth().Children(func() {
				// Top 3 Winc quick filter shortcuts: 全部分支 / 本地分支 / 远程分支
				quickRow := func(key, label, filterVal string, sel bool) {
					r := ui.Row(c.Key(key)).Height(25).Padding(0, 8, 0, 10).Gap(6).
						AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
						Transition(theme.HoverTransition())
					if sel {
						r.Background(p.CurrentFile)
					} else if r.Hovered() {
						r.Background(p.Hover)
					}
					r.Children(func() {
						txt := ui.Text(c, label).FontSize(12).Grow(1).SingleLine()
						if sel {
							txt.Bold().TextColor(p.Text)
						} else {
							txt.TextColor(p.TextMuted)
						}
					})
					if r.Clicked() {
						a.gitBranchFilter = filterVal
						a.refreshGit()
					}
				}
				quickRow("bt-all", a.tr("全部分支", "All Branches"), "ALL", a.gitBranchFilter == "" || a.gitBranchFilter == "ALL")
				quickRow("bt-local-only", a.tr("本地分支", "Local Branches"), "--branches", a.gitBranchFilter == "--branches")
				quickRow("bt-remote-only", a.tr("远程分支", "Remote Branches"), "--remotes", a.gitBranchFilter == "--remotes")

				ui.Box(c).Height(1).FillWidth().Background(p.Border).Margin(5, 4)

				sortMode := a.branchSortMode()
				localInfo := make(map[string]git.BranchInfo, len(a.gitLocalBranches))
				for _, b := range a.gitLocalBranches {
					localInfo[b.Name] = b
				}
				remoteInfo := make(map[string]git.BranchInfo, len(a.gitRemoteBranches))
				for _, b := range a.gitRemoteBranches {
					remoteInfo[b.Name] = b
				}

				// Compact branch sort order toggle synced with Branch Picker
				ui.Row(c.Key("bt-sort-row")).Height(22).Padding(0, 6).Gap(4).AlignItems(ui.Center).Children(func() {
					ui.Text(c, a.tr("排序", "Sort")).FontSize(10).TextColor(p.TextDim).Grow(1).SingleLine()
					lbl := a.tr("名称 A-Z", "A-Z")
					tip := a.tr("按名称自然排序，当前分支置顶（点击切换为按最近切换）", "Sorted by name with current branch pinned (click for recent)")
					if sortMode == git.BranchSortRecent {
						lbl = a.tr("最近切换", "Recent")
						tip = a.tr("按最近切换与提交时间排序，切换后的分支排在最上面（点击切换为按名称）", "Sorted by recent checkout & commit (click for name)")
					}
					sb := ui.Row(c.Key("bt-sort-btn")).Height(18).Padding(0, 6).Gap(3).AlignItems(ui.Center).
						Radius(4).Background(p.CardBg).BorderWidth(1).BorderColor(p.Border).
						Cursor(ui.CursorPointer).Shrink(0).Tooltip(tip).Transition(theme.HoverTransition())
					if sb.Hovered() {
						sb.Background(p.Hover).BorderColor(p.Accent.Alpha(0.4))
					}
					sb.Children(func() {
						theme.DrawIcon(c, iconSortOrder, 9.5, p.Accent)
						ui.Text(c, lbl).FontSize(9.5).Bold().TextColor(p.TextMuted).SingleLine()
					})
					if sb.Clicked() {
						a.toggleBranchSortMode()
					}
				})

				// Local branches ('/' prefix tree, consistently sorted)
				a.branchTreeGroup(c, p, "_local", a.tr("本地", "Local"), len(a.gitLocalBranches), nil, func() {
					a.renderPrefixTree(c, p, uiSt, git.BuildSortedPrefixTree(a.gitLocalBranches, sortMode), localInfo, sortMode, "local", 1, true)
				})

				// Remote branches ('/' prefix tree, consistently sorted)
				if len(a.gitRemoteBranches) > 0 {
					a.branchTreeGroup(c, p, "_remote", a.tr("远程", "Remote"), len(a.gitRemoteBranches), nil, func() {
						a.renderPrefixTree(c, p, uiSt, git.BuildSortedPrefixTree(a.gitRemoteBranches, sortMode), remoteInfo, sortMode, "remote", 1, false)
					})
				}

				// Tags (with quick + Create Tag action)
				a.branchTreeGroup(c, p, "_tags", a.tr("标签", "Tags"), len(a.gitTags), func() bool {
					if wincIconBtn(c, p, "btag-add", theme.IconPlus, 17, false, false, a.tr("新建标签", "Create Tag")) {
						uiSt.tagOpen = true
						uiSt.tagName = ""
						uiSt.tagRef = "HEAD"
						uiSt.tagMsg = ""
						return true
					}
					return false
				}, func() {
					if len(a.gitTags) == 0 {
						ui.Text(c, a.tr("暂无标签", "No tags")).FontSize(11).TextColor(p.TextDim).Padding(2, 8, 2, 22)
						return
					}
					for _, tg := range a.gitTags {
						tag := tg
						sel := a.gitBranchFilter == tag
						r := ui.Row(c.Key("btag:"+tag)).Height(23).Padding(0, 8, 0, 20).Gap(5).
							AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
							Transition(theme.HoverTransition())
						if sel {
							r.Background(p.CurrentFile)
						} else if r.Hovered() {
							r.Background(p.Hover)
						}
						r.Children(func() {
							ui.Text(c, "#").FontSize(10.5).Bold().TextColor(p.Warning)
							ui.Text(c, tag).FontSize(11.5).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						})
						r.ContextMenu(func(m *ui.Menu) {
							t := tag
							if m.Item(a.tr("按此标签筛选提交", "Filter by Tag")).Chosen() {
								a.gitBranchFilter = t
								a.refreshGit()
							}
							if m.Item(a.tr("检出此标签 (Checkout)", "Checkout Tag")).Chosen() {
								a.runGitOp(a.tr("检出标签 ", "Checkout ")+t, func(ctx context.Context) error {
									return a.gitRepo.Checkout(ctx, t)
								})
							}
							if m.Item(a.tr("新建标签...", "Create Tag...")).Chosen() {
								uiSt.tagOpen = true
								uiSt.tagName = ""
								uiSt.tagRef = t
								uiSt.tagMsg = ""
							}
							m.Separator()
							if m.Item(a.tr("复制标签名", "Copy Tag Name")).Chosen() {
								c.WriteClipboard(t)
								a.notifyToast(a.tr("已复制标签名", "Tag Copied"), t, "info")
							}
							if m.Item(a.tr("删除标签 (Delete Tag)", "Delete Tag")).Danger().Chosen() {
								a.runGitOp(a.tr("删除标签 ", "Delete Tag ")+t, func(ctx context.Context) error {
									return a.gitRepo.DeleteTag(ctx, t)
								})
							}
						})
						if r.Clicked() {
							a.gitBranchFilter = tag
							a.refreshGit()
						}
					}
				})

				// Worktrees
				if len(a.gitWorktrees) > 0 {
					a.branchTreeGroup(c, p, "_wt", a.tr("工作树", "Worktrees"), len(a.gitWorktrees), func() bool {
						if wincIconBtn(c, p, "bwt-add", theme.IconPlus, 17, false, false, a.tr("新建工作树", "New Worktree")) {
							a.openNewBranchForm(true)
							return true
						}
						return false
					}, func() {
						curRoot := filepath.Clean(a.gitRepo.Root())
						for _, wt := range a.gitWorktrees {
							w := wt
							isCur := filepath.Clean(w.Path) == curRoot
							r := ui.Row(c.Key("bwt:"+w.Path)).Height(23).Padding(0, 8, 0, 18).Gap(5).
								AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
								Transition(theme.HoverTransition())
							if r.Hovered() {
								r.Background(p.Hover)
							}
							r.Children(func() {
								icCol := p.AIViolet
								if isCur {
									icCol = p.Accent
								}
								theme.DrawIcon(c, theme.IconFolder, 10.5, icCol)
								lbl := w.Name
								if w.Main {
									lbl = a.tr("主工作树", "Main")
								}
								t := ui.Text(c, lbl).FontSize(11.5).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
								if isCur {
									t.Bold().TextColor(p.Text)
								} else {
									t.TextColor(p.TextMuted)
								}
								if w.DirtyCount > 0 {
									ui.Textf(c, "•%d", w.DirtyCount).FontSize(9.5).TextColor(p.Warning)
								}
								if w.Ahead > 0 {
									ui.Textf(c, "↑%d", w.Ahead).FontSize(9.5).Bold().TextColor(p.Accent)
								}
							})
							r.ContextMenu(func(m *ui.Menu) {
								wtPath := w.Path
								wtName := w.Name
								if m.Item(a.tr("切换到此工作树", "Switch to Worktree")).Disabled(isCur).Chosen() {
									a.switchWorkspace(wtPath)
								}
								if m.Item(a.tr("在新窗口打开", "Open in New Window")).Chosen() {
									a.openWorkspaceInNewWindow(wtPath)
								}
								m.Separator()
								if m.Item(a.tr("移除工作树", "Remove Worktree")).Disabled(w.Main || isCur).Danger().Chosen() {
									a.runGitOp(a.tr("移除工作树 ", "Remove Worktree ")+wtName, func(ctx context.Context) error {
										return a.gitRepo.RemoveWorktree(ctx, wtPath, false)
									})
								}
							})
							if r.Clicked() && !isCur {
								a.switchWorkspace(w.Path)
							}
						}
					})
				}
			})
		})
	})
}

// drawCommitGraphCell paints one row of Winc's true multi-lane parallel commit graph
// with seamless vertical pass-through lanes, smooth 90° quarter-circle Bezier bends,
// and halo-ringed commit nodes.
func drawCommitGraphCell(pt *ui.Painter, r ui.Rect, g git.GraphRow, p theme.Palette, rowBg ui.Color, isHead, isMerge bool) {
	const (
		lanePadLeft = float32(12)
		laneStep    = float32(13)
		maxDrawCol  = 11
		lineW       = float32(1.75)
	)
	laneX := func(col int) float32 {
		if col < 0 {
			col = 0
		}
		if col > maxDrawCol {
			col = maxDrawCol
		}
		return r.X + lanePadLeft + float32(col)*laneStep
	}
	top := r.Y
	bottom := r.Y + r.H
	cy := r.Y + r.H*0.5

	// 1. Vertical pass-through active lanes (seamless top -> bottom)
	for _, lane := range g.ActiveLanes {
		if lane.Col > maxDrawCol {
			continue
		}
		x := laneX(lane.Col)
		col := gitLaneColor(p, lane.Color)
		pt.Line(x, top-0.5, x, bottom+0.5, lineW, col)
	}

	// 2. Incoming edges: (FromCol, top) -> (ToCol, cy)
	for _, edge := range g.IncomingEdges {
		fx := laneX(edge.FromCol)
		tx := laneX(edge.ToCol)
		col := gitLaneColor(p, edge.Color)
		if fx == tx {
			pt.Line(fx, top-0.5, tx, cy, lineW, col)
			continue
		}
		dx := tx - fx
		absDX := dx
		sign := float32(1)
		if dx < 0 {
			absDX = -dx
			sign = -1
		}
		rad := (cy - top) * 0.72
		if absDX < rad {
			rad = absDX
		}
		k := rad * 0.55228475
		path := &ui.Path{}
		path.Cap(ui.RoundCap)
		path.MoveTo(fx, top)
		if cy-rad > top {
			path.LineTo(fx, cy-rad)
		}
		path.CubeTo(fx, cy-rad+k, fx+sign*(rad-k), cy, fx+sign*rad, cy)
		if absDX > rad {
			path.LineTo(tx, cy)
		}
		pt.StrokePath(path, lineW, col)
	}

	// 3. Outgoing edges: (FromCol, cy) -> (ToCol, bottom)
	for _, edge := range g.OutgoingEdges {
		fx := laneX(edge.FromCol)
		tx := laneX(edge.ToCol)
		col := gitLaneColor(p, edge.Color)
		if fx == tx {
			pt.Line(fx, cy, tx, bottom+0.5, lineW, col)
			continue
		}
		dx := tx - fx
		absDX := dx
		sign := float32(1)
		if dx < 0 {
			absDX = -dx
			sign = -1
		}
		rad := (bottom - cy) * 0.72
		if absDX < rad {
			rad = absDX
		}
		k := rad * 0.55228475
		path := &ui.Path{}
		path.Cap(ui.RoundCap)
		path.MoveTo(fx, cy)
		if absDX > rad {
			path.LineTo(tx-sign*rad, cy)
		}
		path.CubeTo(tx-sign*(rad-k), cy, tx, cy+rad-k, tx, cy+rad)
		if cy+rad < bottom {
			path.LineTo(tx, bottom)
		}
		pt.StrokePath(path, lineW, col)
	}

	// 4. Commit node circle on top with clean background halo ring
	cx := laneX(g.Column)
	nodeCol := gitLaneColor(p, g.Color)

	halo := &ui.Path{}
	halo.Circle(cx, cy, 5.1)
	pt.FillPath(halo, rowBg)

	if isHead || isMerge {
		ring := &ui.Path{}
		ring.Circle(cx, cy, 4.0)
		pt.StrokePath(ring, 1.6, nodeCol)
		inner := &ui.Path{}
		inner.Circle(cx, cy, 1.9)
		pt.FillPath(inner, nodeCol)
	} else {
		dot := &ui.Path{}
		dot.Circle(cx, cy, 3.6)
		pt.FillPath(dot, nodeCol)
	}
}

func (a *App) drawRefDecorationPill(c *ui.Context, p theme.Palette, key string, dec git.RefDecoration) {
	var fg, bg, border ui.Color
	switch dec.Kind {
	case "head":
		fg = p.Accent
		bg = p.Accent.Alpha(0.18)
		border = p.Accent.Alpha(0.45)
	case "local":
		fg = p.Accent
		bg = p.Accent.Alpha(0.12)
		border = p.Accent.Alpha(0.25)
	case "remote":
		fg = p.TextMuted
		bg = p.Hover
		border = p.Border
	case "tag":
		fg = p.Warning
		bg = p.Warning.Alpha(0.15)
		border = p.Warning.Alpha(0.35)
	default:
		fg = p.TextMuted
		bg = p.Hover
		border = p.Border
	}

	pill := ui.Row(c.Key(key)).Height(18).Padding(0, 6).Gap(4).Center().
		Radius(4).Background(bg).BorderWidth(1).BorderColor(border).Shrink(0)
	pill.Children(func() {
		switch dec.Kind {
		case "head", "local":
			theme.DrawIcon(c, theme.IconGit, 9.5, fg)
		case "remote":
			theme.DrawIcon(c, theme.IconGlobe, 9.5, fg)
		case "tag":
			ui.Text(c, "#").FontSize(9.5).Bold().TextColor(fg)
		}
		txt := ui.Text(c, dec.Name).FontSize(10).TextColor(fg).MaxWidth(128).SingleLine().Ellipsis("…")
		if dec.IsHead || dec.Kind == "head" || dec.Kind == "tag" {
			txt.Bold()
		}
	})
}

func (a *App) gitLogGraphCol(c *ui.Context, p theme.Palette, uiSt *gitLogUIState) {
	maxLanes := 1
	if len(a.gitCommits) > 0 {
		if a.gitCommits[0].Graph.MaxLanes > 0 {
			maxLanes = a.gitCommits[0].Graph.MaxLanes
		} else {
			for _, cm := range a.gitCommits {
				if cm.Graph.LaneCount > maxLanes {
					maxLanes = cm.Graph.LaneCount
				}
			}
		}
	}
	if maxLanes > 12 {
		maxLanes = 12
	}
	graphW := float32(12 + (maxLanes-1)*13 + 16)
	if graphW < 30 {
		graphW = 30
	}
	if graphW > 168 {
		graphW = 168
	}

	col := ui.Column(c.Key("gitlog-graph-col")).Bind(&uiSt.listHandle).Focusable().
		Grow(1).MinWidth(260).FillHeight().Transition(theme.SidebarTransition())
	col.Children(func() {
		ui.Scroll(c).Grow(1).FillWidth().Children(func() {
			// Gap(0) keeps multi-lane vertical lines 100% seamless across adjacent commit rows!
			ui.Column(c).Padding(2, 4, 4, 4).Gap(0).FillWidth().Children(func() {
				if len(a.gitCommits) == 0 {
					ui.Column(c).FillWidth().Padding(28).Center().Gap(6).Children(func() {
						theme.DrawIcon(c, theme.IconGit, 18, p.TextDim)
						ui.Text(c, a.tr("无匹配提交", "No matching commits")).FontSize(12).TextColor(p.TextDim)
						if a.hasActiveGitLogFilters() {
							if wincPillBtn(c, p, "gl-empty-clear", a.tr("清除筛选条件", "Clear Filters"), false) {
								a.clearGitLogFilters()
							}
						}
					})
					return
				}

				for _, cm := range a.gitCommits {
					cmCopy := cm
					sel := cmCopy.SHA == a.gitSelectedSHA
					row := ui.Row(c.Key("cm:"+cmCopy.FullSHA)).Height(28).Padding(0, 10, 0, 4).Gap(7).
						AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
						Transition(theme.HoverTransition())
					hovered := row.Hovered()
					rowBg := p.CardBg
					if sel {
						row.Background(p.CurrentFile)
						rowBg = p.CurrentFile
					} else if hovered {
						row.Background(p.Hover)
						rowBg = p.Hover
					}

					isHead := false
					for _, dec := range cmCopy.Decorations {
						if dec.IsHead || dec.Kind == "head" {
							isHead = true
							break
						}
					}
					isMerge := len(cmCopy.Parents) > 1

					row.Children(func() {
						// 1. Multi-Lane Parallel Commit Graph Cell
						graphBox := ui.Box(c.Key("gr:" + cmCopy.FullSHA)).Width(graphW).Height(28).Shrink(0).Clip()
						gRow := cmCopy.Graph
						bg := rowBg
						headFlag := isHead
						mergeFlag := isMerge
						graphBox.Draw(func(pt *ui.Painter, r ui.Rect) {
							drawCommitGraphCell(pt, r, gRow, p, bg, headFlag, mergeFlag)
						})

						// 2. Commit Subject (left-aligned cleanly right after graph)
						subj := ui.Text(c, cmCopy.Subject).FontSize(12).Grow(1).MinWidth(48).SingleLine().Ellipsis("…")
						if sel {
							subj.Bold().TextColor(p.Text)
						} else {
							subj.TextColor(p.Text)
						}

						// 3. Structured Ref Decoration Pills (HEAD, local, remote with globe, amber tag)
						if len(cmCopy.Decorations) > 0 {
							ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
								limit := len(cmCopy.Decorations)
								if limit > 3 {
									limit = 3
								}
								for di, dec := range cmCopy.Decorations[:limit] {
									a.drawRefDecorationPill(c, p, fmt.Sprintf("dec:%s:%d", cmCopy.SHA, di), dec)
								}
								if len(cmCopy.Decorations) > limit {
									ui.Row(c).Height(18).Padding(0, 5).Center().Radius(4).Background(p.Hover).Children(func() {
										ui.Textf(c, "+%d", len(cmCopy.Decorations)-limit).FontSize(9.5).TextColor(p.TextDim)
									})
								}
							})
						}

						// 4. Right-aligned Author Initial Avatar + Author Name + Date
						ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
							drawAuthorAvatar(c, p, cmCopy.Author, 16)
							ui.Text(c, cmCopy.Author).FontSize(11).TextColor(p.TextMuted).Width(92).SingleLine().Ellipsis("…")
							ui.Row(c).Width(74).Justify(ui.End).Shrink(0).Children(func() {
								ui.Text(c, formatCommitRowDate(cmCopy.DateISO, cmCopy.TimeAgo)).
									FontSize(10.5).TextColor(p.TextDim).SingleLine()
							})
						})
					})

					row.ContextMenu(func(m *ui.Menu) {
						sha := cmCopy.FullSHA
						short := cmCopy.SHA
						subj := cmCopy.Subject
						firstParent := ""
						if len(cmCopy.Parents) > 0 {
							firstParent = cmCopy.Parents[0]
						}
						if m.Item(a.tr("查看此提交差异 (View Commit Diff)", "View Commit Diff")).Chosen() {
							a.openCommitDiffTab(sha, short, firstParent, subj)
						}
						if pf := filepath.ToSlash(strings.TrimSpace(a.gitLogPathFilter)); pf != "" {
							if m.Item(a.tr("查看 ", "View ") + filepath.Base(pf) + a.tr(" 在此提交的差异", " Diff in Commit")).Chosen() {
								a.openCommitFileDiffTab(sha, short, firstParent, subj, pf, "")
							}
						}
						m.Separator()
						if m.Item(a.tr("检出此提交 (Checkout)", "Checkout Commit")).Chosen() {
							a.runGitOp(a.tr("检出提交 ", "Checkout ")+short, func(ctx context.Context) error {
								return a.gitRepo.Checkout(ctx, sha)
							})
						}
						if m.Item(a.tr("拣选此提交 (Cherry-Pick)", "Cherry-Pick Commit")).Chosen() {
							a.runGitOp("Cherry-Pick "+short, func(ctx context.Context) error {
								return a.gitRepo.CherryPick(ctx, sha)
							})
						}
						if m.Item(a.tr("还原此提交 (Revert)", "Revert Commit")).Chosen() {
							a.runGitOp(a.tr("还原提交 ", "Revert ")+short, func(ctx context.Context) error {
								return a.gitRepo.RevertCommit(ctx, sha)
							})
						}
						m.Submenu(a.tr("重置到此提交 (Reset)", "Reset Current Branch to Here"), func(sub *ui.Menu) {
							if sub.Item(a.tr("软重置 (--soft)", "Soft (--soft)")).Chosen() {
								a.runGitOp("Reset --soft "+short, func(ctx context.Context) error {
									return a.gitRepo.Reset(ctx, sha, "soft")
								})
							}
							if sub.Item(a.tr("混合重置 (--mixed)", "Mixed (--mixed)")).Chosen() {
								a.runGitOp("Reset --mixed "+short, func(ctx context.Context) error {
									return a.gitRepo.Reset(ctx, sha, "mixed")
								})
							}
							sub.Separator()
							if sub.Item(a.tr("硬重置 (--hard，丢弃更改)", "Hard (--hard, discard changes)")).Danger().Chosen() {
								a.runGitOp("Reset --hard "+short, func(ctx context.Context) error {
									return a.gitRepo.Reset(ctx, sha, "hard")
								})
							}
						})
						m.Separator()
						if m.Item(a.tr("在此提交创建分支...", "Create Branch Here...")).Chosen() {
							a.openNewBranchForm(false)
							a.newBranchBase = short
						}
						if m.Item(a.tr("在此提交创建标签...", "Create Tag Here...")).Chosen() {
							uiSt.tagOpen = true
							uiSt.tagName = ""
							uiSt.tagRef = short
							uiSt.tagMsg = ""
						}
						m.Separator()
						if m.Item(a.tr("复制完整提交号", "Copy Full Commit SHA")).Chosen() {
							c.WriteClipboard(sha)
							a.notifyToast(a.tr("已复制提交号", "SHA Copied"), sha, "info")
						}
						if m.Item(a.tr("复制短提交号 (", "Copy Short SHA (") + short + ")").Chosen() {
							c.WriteClipboard(short)
							a.notifyToast(a.tr("已复制短提交号", "Short SHA Copied"), short, "info")
						}
						if m.Item(a.tr("复制提交信息", "Copy Commit Subject")).Chosen() {
							c.WriteClipboard(subj)
							a.notifyToast(a.tr("已复制提交信息", "Message Copied"), subj, "info")
						}
					})

					if row.Clicked() {
						uiSt.listHandle.Focus(c)
						a.selectGitCommit(cmCopy.SHA)
					}
				}
			})
		})
	})
}

func (a *App) gitLogDetailCol(c *ui.Context, p theme.Palette, uiSt *gitLogUIState) {
	detailW := a.gitLogDetailW
	if detailW < 220 {
		detailW = 320
	}
	trans := theme.SidebarTransition()
	if uiSt.draggingDetail {
		trans = theme.NoTransition()
	}

	ui.Column(c.Key("gitlog-detail-col")).Width(detailW).Shrink(0).FillHeight().
		BorderWidth(0, 0, 0, 1).BorderColor(p.Border).Transition(trans).Children(func() {
		var selected *git.Commit
		for i := range a.gitCommits {
			if a.gitCommits[i].SHA == a.gitSelectedSHA {
				selected = &a.gitCommits[i]
				break
			}
		}
		if selected == nil {
			ui.Column(c).Grow(1).FillWidth().Center().Gap(4).Children(func() {
				ui.Text(c, a.tr("选择左侧提交查看详情", "Select a commit to view details")).FontSize(12).TextColor(p.TextDim)
			})
			return
		}

		// Scrollable Detail + Changed Files Card
		ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
			ui.Column(c.Key("cmdet:"+selected.SHA)).Padding(12, 14, 12, 14).Gap(10).FillWidth().
				Transition(theme.DetailFadeTransition()).Children(func() {
				// 1. Full Commit Subject & Multi-line Body
				ui.Column(c).FillWidth().Gap(5).Children(func() {
					ui.Text(c, selected.Subject).FontSize(13).Bold().TextColor(p.Text)
					if selected.Body != "" {
						ui.Text(c, selected.Body).FontSize(11.5).TextColor(p.TextMuted)
					}
				})

				// 2. Ref Decoration Pills (if present)
				if len(selected.Decorations) > 0 {
					ui.Row(c).FillWidth().Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
						for di, dec := range selected.Decorations {
							a.drawRefDecorationPill(c, p, fmt.Sprintf("detdec:%s:%d", selected.SHA, di), dec)
						}
					})
				}

				// 3. Author Avatar + Name + Email + Full ISO Date
				ui.Column(c).FillWidth().Gap(4).Padding(2, 0).Children(func() {
					ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
						drawAuthorAvatar(c, p, selected.Author, 18)
						ui.Text(c, selected.Author).FontSize(11.5).Bold().TextColor(p.Text).SingleLine().Ellipsis("…")
						if selected.AuthorEmail != "" {
							ui.Text(c, selected.AuthorEmail).FontSize(11).TextColor(p.TextDim).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						}
					})
					ui.Text(c, formatCommitDetailDate(selected.DateISO, selected.TimeAgo)).
						FontSize(11).TextColor(p.TextMuted).SingleLine()
				})

				// 4. Clickable SHA Metadata Grid (提交 / 父提交 / 子提交)
				shaLinkChip := func(key, label, tip string, onClick func()) {
					chip := ui.Row(c.Key(key)).Height(19).Padding(0, 5).Center().Radius(4).
						Cursor(ui.CursorPointer).Label(tip).Transition(theme.HoverTransition())
					if chip.Hovered() {
						chip.Background(p.Accent.Alpha(0.14))
					}
					chip.Children(func() {
						ui.Text(c, label).FontSize(11).Bold().TextColor(p.Accent).SingleLine()
					})
					if chip.Clicked() {
						onClick()
					}
				}

				ui.Column(c).FillWidth().Gap(4).Padding(8, 10).Radius(theme.RadiusBar).
					Background(p.GroupBg).BorderWidth(1).BorderColor(p.Border).Children(func() {
					// Commit SHA + Parents on compact rows
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
						ui.Text(c, a.tr("提交", "Commit")).FontSize(11).TextColor(p.TextDim).SingleLine()
						fullSHA := selected.FullSHA
						shaLinkChip("det-sha:"+selected.SHA, selected.SHA, a.tr("复制完整提交号", "Copy Full SHA"), func() {
							c.WriteClipboard(fullSHA)
							a.statusMsg = a.tr("已复制 ", "Copied ") + fullSHA
							a.notifyToast(a.tr("已复制提交号", "SHA Copied"), fullSHA, "info")
						})

						if len(selected.Parents) > 0 {
							ui.Text(c, a.tr("父提交", "Parents")).FontSize(11).TextColor(p.TextDim).Padding(0, 0, 0, 6).SingleLine()
							for pi, pSHA := range selected.Parents {
								parent := pSHA
								shaLinkChip(fmt.Sprintf("det-par:%s:%d", selected.SHA, pi), shortCommitHash(parent),
									a.tr("跳转到父提交 ", "Jump to parent ")+shortCommitHash(parent), func() {
										a.selectGitCommitByHash(parent)
									})
							}
						}
					})

					// Child commits (from reverse graph edges)
					if len(selected.Children) > 0 {
						ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Wrap().Children(func() {
							ui.Text(c, a.tr("子提交", "Children")).FontSize(11).TextColor(p.TextDim).SingleLine()
							for ci, cSHA := range selected.Children {
								child := cSHA
								shaLinkChip(fmt.Sprintf("det-ch:%s:%d", selected.SHA, ci), shortCommitHash(child),
									a.tr("跳转到子提交 ", "Jump to child ")+shortCommitHash(child), func() {
										a.selectGitCommitByHash(child)
									})
							}
						})
					}

					// Quick action pills
					ui.Row(c).FillWidth().Gap(5).Padding(4, 0, 0, 0).Wrap().Children(func() {
						sha := selected.FullSHA
						short := selected.SHA
						if wincPillBtn(c, p, "cm-cp:"+short, "Cherry-Pick", false) {
							a.runGitOp("Cherry-Pick "+short, func(ctx context.Context) error {
								return a.gitRepo.CherryPick(ctx, sha)
							})
						}
						if wincPillBtn(c, p, "cm-br:"+short, a.tr("新建分支", "New Branch"), false) {
							a.openNewBranchForm(false)
							a.newBranchBase = short
						}
						if wincPillBtn(c, p, "cm-tag:"+short, a.tr("新建标签", "New Tag"), false) {
							uiSt.tagOpen = true
							uiSt.tagName = ""
							uiSt.tagRef = short
							uiSt.tagMsg = ""
						}
					})
				})

				// 5. Changed Files Section
				ui.Row(c).Padding(2, 2, 0, 2).Gap(5).AlignItems(ui.Center).Children(func() {
					ui.Text(c, a.tr("变更文件", "Changed Files")).FontSize(11).Bold().TextColor(p.TextMuted)
					ui.Row(c).Height(15).Padding(0, 5).Center().Radius(7.5).Background(p.Hover).Children(func() {
						ui.Textf(c, "%d", len(a.gitSelectedFiles)).FontSize(9.5).Bold().TextColor(p.TextMuted)
					})
					ui.Box(c).Grow(1)
					if len(a.gitSelectedFiles) > 0 {
						sha := selected.FullSHA
						short := selected.SHA
						subj := selected.Subject
						parent := ""
						if len(selected.Parents) > 0 {
							parent = selected.Parents[0]
						}
						if diffMicroTextBtn(c, p, "cm-all-diff:"+short, a.tr("查看全部差异", "View All Diff"), false, a.tr("在 Diff 标签页中查看此提交的全部变更文件", "View all changed files of this commit")) {
							a.openCommitDiffTab(sha, short, parent, subj)
						}
					}
				})

				ui.Column(c).FillWidth().Gap(1).Children(func() {
					if len(a.gitSelectedFiles) == 0 {
						ui.Text(c, a.tr("此提交无文件变更", "No file changes in this commit")).
							FontSize(11).TextColor(p.TextDim).Padding(4, 2)
						return
					}
					firstParent := ""
					if len(selected.Parents) > 0 {
						firstParent = selected.Parents[0]
					}
					for _, cf := range a.gitSelectedFiles {
						f := cf
						base := filepath.Base(f.RelPath)
						dir := formatCompactParentDir(filepath.Dir(f.RelPath))
						tip := f.RelPath
						if f.OldPath != "" && f.OldPath != f.RelPath {
							tip = f.OldPath + " → " + f.RelPath
						}
						r := ui.Row(c.Key("cfdet:"+selected.SHA+":"+f.RelPath)).Height(25).Padding(0, 6).Gap(5).
							AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
							Tooltip(tip).Transition(theme.HoverTransition())
						if a.activeDiffKey == "diff:commitfile:"+selected.FullSHA+":"+f.RelPath {
							r.Background(p.CurrentFile)
						} else if r.Hovered() {
							r.Background(p.Hover)
						}
						r.Children(func() {
							col := p.GitMod
							switch f.Status {
							case "A":
								col = p.GitAdd
							case "D":
								col = p.GitDel
							case "R", "C":
								col = p.AIViolet
							}
							theme.DrawFileIcon(c, base, p)
							ui.Text(c, base).FontSize(11.5).TextColor(p.Text).Shrink(1).MinWidth(32).SingleLine().Ellipsis("…")
							if dir != "" {
								ui.Text(c, dir).FontSize(10.5).TextColor(p.TextDim).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							} else {
								ui.Box(c).Grow(1)
							}
							if f.Binary {
								ui.Text(c, "BIN").FontSize(9.5).Bold().TextColor(p.TextDim).SingleLine()
							} else {
								if f.Added > 0 {
									ui.Textf(c, "+%d", f.Added).FontSize(10).Bold().TextColor(p.GitAdd).SingleLine()
								}
								if f.Deleted > 0 {
									ui.Textf(c, "-%d", f.Deleted).FontSize(10).Bold().TextColor(p.GitDel).SingleLine()
								}
							}
							ui.Row(c).Width(13).Center().Children(func() {
								ui.Text(c, f.Status).FontSize(10).Bold().TextColor(col)
							})
						})
						r.ContextMenu(func(m *ui.Menu) {
							rel := f.RelPath
							oldP := f.OldPath
							sha := selected.FullSHA
							short := selected.SHA
							subj := selected.Subject
							parent := firstParent
							abs := filepath.Join(a.gitRepo.Root(), filepath.FromSlash(rel))
							if m.Item(a.tr("查看此提交差异 (Commit Diff)", "View Commit File Diff")).Chosen() {
								a.openCommitFileDiffTab(sha, short, parent, subj, rel, oldP)
							}
							if m.Item(a.tr("查看整次提交差异 (Full Commit)", "View Full Commit Diff")).Chosen() {
								a.openCommitDiffTab(sha, short, parent, subj)
							}
							m.Separator()
							if m.Item(a.tr("打开当前源文件", "Open Source File")).Disabled(f.Status == "D").Chosen() {
								a.openFileTab(abs)
							}
							if m.Item(a.tr("查看工作区差异 (Working Diff)", "View Working Diff")).Disabled(f.Status == "D").Chosen() {
								a.openDiffTab(rel, false)
							}
							if m.Item(a.tr("查看此文件提交历史", "Filter Log by This File")).Chosen() {
								a.openFileHistory(rel)
							}
							m.Separator()
							if m.Item(a.tr("复制相对路径", "Copy Relative Path")).Chosen() {
								c.WriteClipboard(rel)
								a.notifyToast(a.tr("已复制路径", "Path Copied"), rel, "info")
							}
						})
						if r.Clicked() {
							a.openCommitFileDiffTab(selected.FullSHA, selected.SHA, firstParent, selected.Subject, f.RelPath, f.OldPath)
						}
					}
				})
			})
		})

		// Subtle bottom keyboard hint bar matching Winc's detail footer
		ui.Row(c.Key("gitlog-detail-hints")).Height(26).Padding(0, 12).Gap(8).
			AlignItems(ui.Center).Background(p.GroupBg).
			BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
			keycap := func(keys, desc string) {
				ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Row(c).Height(16).Padding(0, 5).Center().Radius(3.5).
						Background(p.Hover).BorderWidth(1).BorderColor(p.Border).Children(func() {
						ui.Text(c, keys).FontSize(9.5).Bold().TextColor(p.TextMuted).SingleLine()
					})
					ui.Text(c, desc).FontSize(10).TextColor(p.TextDim).SingleLine()
				})
			}
			keycap("↑/↓", a.tr("选择提交", "Navigate"))
			keycap(keymap.DisplayStroke("⌘C"), a.tr("复制 SHA", "Copy SHA"))
			keycap(keymap.DisplayStroke("⌘F"), a.tr("筛选", "Filter"))
		})
	})
}

func (a *App) branchTreeGroup(c *ui.Context, p theme.Palette, key, title string, count int, trailing func() bool, body func()) {
	open := !a.btCollapsed[key]
	var actionClicked bool
	head := ui.Row(c.Key("btg:"+key)).Height(24).Padding(2, 6, 0, 6).Gap(5).
		AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
		Transition(theme.HoverTransition())
	hovered := head.Hovered()
	if hovered {
		head.Background(p.Hover)
	}
	head.Children(func() {
		chev := theme.IconChevR
		if open {
			chev = theme.IconChevD
		}
		theme.DrawIcon(c, chev, 9, p.TextDim)
		ui.Text(c, title).FontSize(11).Bold().TextColor(p.TextDim).Grow(1).SingleLine()
		if hovered && trailing != nil {
			wrap := ui.Row(c.Key("btga:" + key)).Gap(2).AlignItems(ui.Center).Shrink(0)
			wrap.Children(func() {
				if trailing() {
					actionClicked = true
				}
			})
			if wrap.Clicked() {
				actionClicked = true
			}
		}
		ui.Row(c).Height(15).Padding(0, 5).Center().Radius(7.5).Background(p.Hover).Shrink(0).Children(func() {
			ui.Textf(c, "%d", count).FontSize(9.5).TextColor(p.TextMuted).SingleLine()
		})
	})
	if head.Clicked() && !actionClicked {
		a.btCollapsed[key] = open
	}
	if open {
		ui.Column(c.Key("btgb:" + key)).FillWidth().Gap(1).Transition(theme.TreeRevealTransition()).Children(body)
	}
}

func (a *App) renderPrefixTree(c *ui.Context, p theme.Palette, uiSt *gitLogUIState, node *git.PrefixNode, infoByName map[string]git.BranchInfo, sortMode git.BranchSortMode, scope string, depth int, allowCheckout bool) {
	if node == nil {
		return
	}
	renderDir := func(d *git.PrefixNode) {
		key := scope + "/" + d.FullPath
		open := !a.btCollapsed[key]
		pad := float32(6 + depth*12)
		row := ui.Row(c.Key("btd:"+key)).Height(23).Padding(0, 6, 0, pad).Gap(5).
			AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
			Transition(theme.HoverTransition())
		if row.Hovered() {
			row.Background(p.Hover)
		}
		row.Children(func() {
			chev := theme.IconChevR
			if open {
				chev = theme.IconChevD
			}
			theme.DrawIcon(c, chev, 8.5, p.TextDim)
			icCol := p.TextDim
			if d.HasCurrent {
				icCol = p.Accent
			}
			theme.DrawIcon(c, theme.IconFolder, 11, icCol)
			dirTxt := ui.Text(c, d.Name).FontSize(11.5).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			if d.HasCurrent {
				dirTxt.Bold().TextColor(p.Text)
			} else {
				dirTxt.TextColor(p.TextMuted)
			}
		})
		if row.Clicked() {
			a.btCollapsed[key] = open
		}
		if open {
			ui.Column(c.Key("btdb:" + key)).FillWidth().Gap(1).Transition(theme.TreeRevealTransition()).Children(func() {
				a.renderPrefixTree(c, p, uiSt, d, infoByName, sortMode, scope, depth+1, allowCheckout)
			})
		}
	}
	renderLeaf := func(lf git.PrefixLeaf) {
		pad := float32(10 + depth*12)
		isCur := allowCheckout && lf.Full == a.gitStatus.Branch
		isSel := a.gitBranchFilter == lf.Full
		info, hasInfo := infoByName[lf.Full]
		if !hasInfo {
			info = git.BranchInfo{
				Name:    lf.Full,
				Current: isCur,
				Remote:  !allowCheckout,
			}
		}
		row := ui.Row(c.Key("btl:"+scope+":"+lf.Full)).Height(23).Padding(0, 6, 0, pad).Gap(5).
			AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
			Tooltip(lf.Full).Transition(theme.HoverTransition())
		hovered := row.Hovered()
		if isSel {
			row.Background(p.CurrentFile)
		} else if hovered {
			row.Background(p.Hover)
		}
		var coClicked bool
		row.Children(func() {
			if isCur {
				theme.DrawIcon(c, theme.IconCheck, 10, p.Accent)
			} else if !allowCheckout {
				theme.DrawIcon(c, theme.IconGlobe, 10, p.TextDim)
			} else {
				theme.DrawIcon(c, theme.IconGit, 10, p.TextDim)
			}
			txt := ui.Text(c, lf.Leaf).FontSize(11.5).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			if isCur {
				txt.Bold().TextColor(p.Text)
			} else if isSel {
				txt.TextColor(p.Text)
			} else {
				txt.TextColor(p.TextMuted)
			}
			if allowCheckout && !isCur && hovered {
				coBtn := ui.Row(c.Key("btco:"+lf.Full)).Height(17).Padding(0, 6).Center().
					Radius(4).Background(p.Hover).Cursor(ui.CursorPointer).Transition(theme.HoverTransition())
				if coBtn.Hovered() {
					coBtn.Background(p.CurrentFile)
				}
				coBtn.Children(func() {
					ui.Text(c, a.tr("切换", "Checkout")).FontSize(10).TextColor(p.Text)
				})
				if coBtn.Clicked() {
					coClicked = true
					target := lf.Full
					a.expandBranchPrefixFolders(target)
					a.runGitOp(a.tr("切换分支 ", "Checkout ")+target, func(ctx context.Context) error {
						return a.gitRepo.Checkout(ctx, target)
					})
				}
			} else if sortMode == git.BranchSortRecent && info.TimeAgo != "" {
				ui.Text(c, info.TimeAgo).FontSize(9.5).TextColor(p.TextDim).Shrink(0).SingleLine()
			}
		})
		row.ContextMenu(func(m *ui.Menu) {
			a.branchContextMenu(c, m, info, false)
		})
		if row.Clicked() && !coClicked {
			a.gitBranchFilter = lf.Full
			a.refreshGit()
		}
	}

	if len(node.Items) > 0 {
		for _, it := range node.Items {
			if it.Leaf != nil {
				renderLeaf(*it.Leaf)
			} else if it.Dir != nil {
				renderDir(it.Dir)
			}
		}
		return
	}
	for _, lf := range node.Leaves {
		renderLeaf(lf)
	}
	for _, d := range node.Dirs {
		renderDir(d)
	}
}

func (a *App) gitLogModals(c *ui.Context, p theme.Palette, uiSt *gitLogUIState) {
	// Create Tag dialog
	if uiSt.tagOpen {
		wincFloatingCard(c, p, &uiSt.tagOpen, 380, func() {
			ui.Column(c).FillWidth().Padding(14).Gap(10).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Children(func() {
					ui.Text(c, a.tr("创建标签 (Create Tag)", "Create Tag")).FontSize(13).Bold().TextColor(p.Text).Grow(1)
					if wincIconBtn(c, p, "gl-tag-close", theme.IconClose, 20, false, false, a.tr("关闭", "Close")) {
						uiSt.tagOpen = false
					}
				})
				ui.Text(c, a.tr("目标提交 / 引用: ", "Target Ref: ")+uiSt.tagRef).FontSize(11).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
				nameInp := ui.TextInput(c.Key("gl-tag-name"), &uiSt.tagName).FillWidth().AutoFocus().
					Placeholder(a.tr("标签名称，如 v1.2.0", "Tag name, e.g. v1.2.0"))
				ui.TextInput(c.Key("gl-tag-msg"), &uiSt.tagMsg).FillWidth().
					Placeholder(a.tr("附注说明（留空则创建轻量标签）", "Annotation message (optional)"))
				submit := func() {
					name := strings.TrimSpace(uiSt.tagName)
					ref := strings.TrimSpace(uiSt.tagRef)
					msg := strings.TrimSpace(uiSt.tagMsg)
					if name == "" {
						a.notifyToast(a.tr("标签名为空", "Empty Tag Name"), a.tr("请输入标签名称", "Please enter a tag name"), "warning")
						return
					}
					uiSt.tagOpen = false
					a.runGitOp(a.tr("创建标签 ", "Create Tag ")+name, func(ctx context.Context) error {
						return a.gitRepo.CreateTag(ctx, name, ref, msg)
					})
				}
				if nameInp.Submitted() {
					submit()
				}
				ui.Row(c).FillWidth().Justify(ui.End).Gap(6).Children(func() {
					if wincPillBtn(c, p, "gl-tag-cancel", a.tr("取消", "Cancel"), false) {
						uiSt.tagOpen = false
					}
					if wincPillBtn(c, p, "gl-tag-ok", a.tr("创建", "Create"), true) {
						submit()
					}
				})
			})
		})
	}
}
