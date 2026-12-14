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
	"gode/internal/pr"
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

type gitCommitDetailCacheEntry struct {
	files    []git.CommitFile
	branches []string
	brValid  bool
}

type gitLogUIState struct {
	detailHidden       bool
	draggingDetail     bool
	draggingBranchTree bool
	listHandle         ui.Handle
	searchHandle       ui.Handle
	searchTimer        *time.Timer

	// Incremental refresh sequencing & short-lived caches for IDEA-snappy responsiveness.
	logRefreshSeq       uint64
	statusRefreshSeq    uint64
	branchesRefreshSeq  uint64
	refreshCancel       context.CancelFunc
	stage2Cancel        context.CancelFunc
	refreshRunning      bool
	refreshStage1Done   bool
	refreshPending      bool
	refreshRepo         *git.Repo
	watcherRefreshTimer *time.Timer
	lastRefreshAt       time.Time
	authorsRepo         string
	authorsAt           time.Time
	detailCacheMu       sync.Mutex
	detailCacheRepo     string
	detailCache         map[string]gitCommitDetailCacheEntry
	sidebarFilter       string

	// Cached branch prefix trees & metadata maps (avoids rebuilding/sorting 100+ branches every frame).
	branchesDataVersion uint64
	btCacheSeq          uint64
	btCacheQuery        string
	btCacheSort         git.BranchSortMode
	btCacheLocalLen     int
	btCacheRemoteLen    int
	btCacheLocalTree    *git.PrefixNode
	btCacheRemoteTree   *git.PrefixNode
	btCacheLocalInfo    map[string]git.BranchInfo
	btCacheRemoteInfo   map[string]git.BranchInfo
	btCacheFavorites    []git.BranchInfo

	tagOpen bool
	tagName string
	tagRef  string
	tagMsg  string
}

func (st *gitLogUIState) cacheCommitDetail(repoRoot, sha string, files []git.CommitFile, branches []string) {
	if st == nil || sha == "" {
		return
	}
	st.detailCacheMu.Lock()
	defer st.detailCacheMu.Unlock()
	if st.detailCache == nil || st.detailCacheRepo != repoRoot {
		st.detailCacheRepo = repoRoot
		st.detailCache = make(map[string]gitCommitDetailCacheEntry, 32)
	}
	if len(st.detailCache) >= 128 {
		clear(st.detailCache)
	}
	fCopy := append([]git.CommitFile(nil), files...)
	bCopy := append([]string(nil), branches...)
	st.detailCache[sha] = gitCommitDetailCacheEntry{
		files:    fCopy,
		branches: bCopy,
		brValid:  true,
	}
}

func (st *gitLogUIState) lookupCommitDetail(repoRoot, sha string) ([]git.CommitFile, []string, bool) {
	if st == nil || sha == "" {
		return nil, nil, false
	}
	st.detailCacheMu.Lock()
	defer st.detailCacheMu.Unlock()
	if st.detailCache == nil || st.detailCacheRepo != repoRoot {
		return nil, nil, false
	}
	ent, ok := st.detailCache[sha]
	if !ok || !ent.brValid {
		return nil, nil, false
	}
	return append([]git.CommitFile(nil), ent.files...), append([]string(nil), ent.branches...), true
}

// lookupCommitFiles returns cached changed files for sha even if branch membership was invalidated.
func (st *gitLogUIState) lookupCommitFiles(repoRoot, sha string) ([]git.CommitFile, bool) {
	if st == nil || sha == "" {
		return nil, false
	}
	st.detailCacheMu.Lock()
	defer st.detailCacheMu.Unlock()
	if st.detailCache == nil || st.detailCacheRepo != repoRoot {
		return nil, false
	}
	ent, ok := st.detailCache[sha]
	if !ok {
		return nil, false
	}
	return append([]git.CommitFile(nil), ent.files...), true
}

// resetForRepoSwitch clears all per-repository cached trees, authors, and commit details
// so switching workspaces or active Git roots never flashes stale data from the previous repo.
func (st *gitLogUIState) resetForRepoSwitch() {
	if st == nil {
		return
	}
	if st.refreshCancel != nil {
		st.refreshCancel()
		st.refreshCancel = nil
	}
	if st.stage2Cancel != nil {
		st.stage2Cancel()
		st.stage2Cancel = nil
	}
	st.refreshRunning = false
	st.refreshStage1Done = false
	st.refreshPending = false
	st.refreshRepo = nil
	if st.watcherRefreshTimer != nil {
		st.watcherRefreshTimer.Stop()
		st.watcherRefreshTimer = nil
	}
	st.lastRefreshAt = time.Time{}
	st.authorsRepo = ""
	st.authorsAt = time.Time{}
	st.sidebarFilter = ""
	st.branchesDataVersion++
	st.btCacheLocalTree = nil
	st.btCacheRemoteTree = nil
	st.btCacheLocalInfo = nil
	st.btCacheRemoteInfo = nil
	st.btCacheFavorites = nil
	st.btCacheLocalLen = -1
	st.btCacheRemoteLen = -1
	st.detailCacheMu.Lock()
	st.detailCacheRepo = ""
	st.detailCache = nil
	st.detailCacheMu.Unlock()
}

// invalidateBranchCache clears cached branch prefix trees/badges and cached containing-branch
// slices whenever fresh branch metadata is published, while keeping immutable commit file lists warm.
func (st *gitLogUIState) invalidateBranchCache() {
	if st == nil {
		return
	}
	st.branchesDataVersion++
	st.btCacheLocalTree = nil
	st.btCacheRemoteTree = nil
	st.btCacheLocalInfo = nil
	st.btCacheRemoteInfo = nil
	st.btCacheFavorites = nil
	st.btCacheLocalLen = -1
	st.btCacheRemoteLen = -1
	st.detailCacheMu.Lock()
	defer st.detailCacheMu.Unlock()
	for k, ent := range st.detailCache {
		ent.brValid = false
		st.detailCache[k] = ent
	}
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
	if strings.TrimSpace(a.gitLogHighlight) != "" {
		return true
	}
	if strings.TrimSpace(a.gitCompareTarget) != "" {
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
	a.gitLogHighlight = ""
	a.gitLogIncludeUpstream = false
	a.gitCompareTarget = ""
	a.gitCompareSide = ""
	a.gitCompareResult = nil
	a.refreshGitLogOnly()
}

func (a *App) openGitBranchCompare(targetRef, side string) {
	targetRef = strings.TrimSpace(targetRef)
	if targetRef == "" {
		return
	}
	switch strings.ToLower(strings.TrimSpace(side)) {
	case "incoming", "outgoing", "both":
		side = strings.ToLower(strings.TrimSpace(side))
	default:
		side = "incoming"
	}
	if a.gitCompareTarget != targetRef {
		a.gitCompareResult = nil
	}
	a.gitCompareTarget = targetRef
	a.gitCompareSide = side
	a.openGitLogDock()
	a.branchPickerOpen = false
	a.refreshGitLogOnly()
}

func (a *App) clearGitBranchCompare() {
	a.gitCompareTarget = ""
	a.gitCompareSide = ""
	a.gitCompareResult = nil
	a.refreshGitLogOnly()
}

func (a *App) selectGitCommit(sha string) {
	a.gitSelectedSHA = sha
	if a.gitRepo == nil || sha == "" {
		a.gitSelectedFiles = nil
		a.gitSelectedBranches = nil
		return
	}
	repo := a.gitRepo
	repoRoot := filepath.Clean(a.activeGitRootDir())
	uiSt := a.gitLogState()
	if files, branches, ok := uiSt.lookupCommitDetail(repoRoot, sha); ok {
		a.gitSelectedFiles = files
		a.gitSelectedBranches = branches
		return
	}
	if a.win == nil {
		files := repo.CommitFiles(context.Background(), sha)
		branches, _ := repo.CommitContainingBranches(context.Background(), sha)
		a.gitSelectedFiles = files
		a.gitSelectedBranches = branches
		uiSt.cacheCommitDetail(repoRoot, sha, files, branches)
		return
	}
	// If immutable files are cached from before a branch refresh, show them immediately while
	// refreshing containing branches in the background (zero empty flash).
	uiSt.detailCacheMu.Lock()
	var cachedFiles []git.CommitFile
	hasCachedFiles := false
	if uiSt.detailCache != nil && uiSt.detailCacheRepo == repoRoot {
		if ent, ok := uiSt.detailCache[sha]; ok {
			cachedFiles = append([]git.CommitFile(nil), ent.files...)
			hasCachedFiles = true
		}
	}
	uiSt.detailCacheMu.Unlock()
	if hasCachedFiles {
		a.gitSelectedFiles = cachedFiles
	}
	win := a.win
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		var files []git.CommitFile
		var branches []string
		if hasCachedFiles {
			files = cachedFiles
			branches, _ = repo.CommitContainingBranches(ctx, sha)
		} else {
			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				files = repo.CommitFiles(ctx, sha)
			}()
			go func() {
				defer wg.Done()
				branches, _ = repo.CommitContainingBranches(ctx, sha)
			}()
			wg.Wait()
		}
		uiSt.cacheCommitDetail(repoRoot, sha, files, branches)
		win.Update(func() {
			if a.gitSelectedSHA == sha && a.gitRepo == repo {
				a.gitSelectedFiles = files
				a.gitSelectedBranches = branches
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

// gitLogSyncButtons renders IDEA-style compact Fetch / Pull / Push / Reflog
// sync pills shared by the Git Log island header, standalone toolbar, and bottom drawer header.
func (a *App) gitLogSyncButtons(c *ui.Context, p theme.Palette, keyPrefix string) {
	ui.Row(c.Key(keyPrefix + "-sync")).Gap(3).AlignItems(ui.Center).Shrink(0).Children(func() {
		// 1. Fetch
		if wincIconBtn(c, p, keyPrefix+"-fetch", theme.IconDownload, 22, false, false,
			a.tr("获取全部远程更新 (Fetch · f)", "Fetch All Remotes (Fetch · f)")) {
			if a.gitRepo != nil {
				a.runGitOp("Git Fetch", func(ctx context.Context) error { return a.gitRepo.Fetch(ctx) })
			}
		}

		// 2. Pull (highlighted pill with ↓N badge when Behind > 0; right-click for Pull Strategy menu)
		pullTip := a.tr("拉取远程更新 (左键拉取 · 右键选择策略 · p)", "Pull from Remote (Left-click Pull · Right-click Strategy · p)")
		if a.gitStatus.Behind > 0 {
			pullTip = fmt.Sprintf(a.tr("拉取 %d 条远程更新 (左键拉取 · 右键选择策略 · p)", "Pull %d incoming commit(s) (Left-click Pull · Right-click Strategy · p)"), a.gitStatus.Behind)
		}
		pullBtn := ui.Row(c.Key(keyPrefix + "-pull")).Height(22).Shrink(0).Center().Radius(theme.RadiusRow).
			Cursor(ui.CursorPointer).Label(pullTip).Tooltip(pullTip).Transition(theme.HoverTransition())
		pullHovered := pullBtn.Hovered()
		if a.gitStatus.Behind > 0 {
			pullBtn.Padding(0, 6).Gap(3).
				Background(p.Accent.Alpha(0.14)).BorderWidth(1).BorderColor(p.Accent.Alpha(0.38))
			if pullHovered {
				pullBtn.Background(p.Accent.Alpha(0.22)).BorderColor(p.Accent.Alpha(0.55))
			}
		} else {
			pullBtn.Width(22)
			if pullHovered {
				pullBtn.Background(p.Hover)
			}
		}
		pullBtn.Children(func() {
			if a.gitStatus.Behind > 0 {
				theme.DrawIcon(c, theme.IconPull, 12, p.Accent)
				ui.Textf(c, "↓%d", a.gitStatus.Behind).FontSize(10).Bold().TextColor(p.Accent).FontFeatures("tnum").SingleLine()
			} else {
				fg := p.TextMuted
				if pullHovered {
					fg = p.Text
				}
				theme.DrawIcon(c, theme.IconPull, 13.5, fg)
			}
		})
		pullBtn.ContextMenu(func(m *ui.Menu) {
			a.pullStrategyMenu(m, "")
		})
		if pullBtn.Clicked() {
			a.triggerGitPull("", git.PullStrategyAuto)
		}

		// 3. Push (highlighted pill with ↑N badge when Ahead > 0; left-click Push Dialog, right-click Quick Push)
		pushTip := a.tr("推送到远程 (左键推送预览 · 右键快速推送 · P)", "Push to Remote (Left-click Push Dialog · Right-click Quick Push · P)")
		if a.gitStatus.Ahead > 0 {
			pushTip = fmt.Sprintf(a.tr("推送 %d 条本地提交 (左键推送预览 · 右键快速推送 · P)", "Push %d outgoing commit(s) (Left-click Push Dialog · Right-click Quick Push · P)"), a.gitStatus.Ahead)
		}
		pushBtn := ui.Row(c.Key(keyPrefix + "-push")).Height(22).Shrink(0).Center().Radius(theme.RadiusRow).
			Cursor(ui.CursorPointer).Label(pushTip).Tooltip(pushTip).Transition(theme.HoverTransition())
		pushHovered := pushBtn.Hovered()
		if a.gitStatus.Ahead > 0 {
			pushBtn.Padding(0, 6).Gap(3).
				Background(p.GitAdd.Alpha(0.14)).BorderWidth(1).BorderColor(p.GitAdd.Alpha(0.38))
			if pushHovered {
				pushBtn.Background(p.GitAdd.Alpha(0.22)).BorderColor(p.GitAdd.Alpha(0.55))
			}
		} else {
			pushBtn.Width(22)
			if pushHovered {
				pushBtn.Background(p.Hover)
			}
		}
		pushBtn.Children(func() {
			if a.gitStatus.Ahead > 0 {
				theme.DrawIcon(c, theme.IconPush, 12, p.GitAdd)
				ui.Textf(c, "↑%d", a.gitStatus.Ahead).FontSize(10).Bold().TextColor(p.GitAdd).FontFeatures("tnum").SingleLine()
			} else {
				fg := p.TextMuted
				if pushHovered {
					fg = p.Text
				}
				theme.DrawIcon(c, theme.IconPush, 13.5, fg)
			}
		})
		pushBtn.ContextMenu(func(m *ui.Menu) {
			if m.Item(a.tr("推送预览 (Push Dialog...)", "Push Dialog...")).Chosen() {
				a.openGitPushDialog("")
			}
			if m.Item(a.tr("快速推送 (Quick Push)", "Quick Push")).Chosen() {
				a.pushCurrentBranchQuick()
			}
		})
		if pushBtn.Clicked() {
			a.openGitPushDialog("")
		}

		// 4. Reflog / Undo History
		if wincIconBtn(c, p, keyPrefix+"-reflog", theme.IconHistory, 22, false, false,
			a.tr("操作历史 / 后悔药 (Reflog · r)", "Operation History / Undo (Reflog · r)")) {
			a.openGitReflogModal()
		}
	})
}

// gitLogIslandView renders Winc's complete Full-Width Bottom Git Log Island Card:
// single-row unified 34px header with search + interactive filter/highlight/compare dropdowns,
// IDEA sync cluster, collapsible branch tree, true multi-lane parallel commit graph, and detail card.
func (a *App) gitLogIslandView(c *ui.Context, p theme.Palette) {
	uiSt := a.gitLogState()

	ui.Column(c.Key("gitlog-island")).Fill().Radius(theme.RadiusIsland).
		Background(p.CardBg).BorderWidth(1).BorderColor(p.Border).Clip().Children(func() {
		// Single-Row Unified Top Header (34px)
		ui.Row(c.Key("gitlog-island-hdr")).Height(34).Padding(0, 8).Gap(5).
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

				// Compact Search Input + Filter / Highlight / Compare Chips (clipped so right sync & window buttons never clip)
				ui.Row(c.Key("gl-hdr-filters")).Grow(1).MinWidth(0).Gap(4).AlignItems(ui.Center).Clip().Children(func() {
					a.gitLogFilterControls(c, p, uiSt, 184)
				})
			} else {
				ui.Box(c).Grow(1)
			}

			// Right side: commit count + sync cluster + refresh + detail toggle + maximize + collapse
			ui.Row(c).Gap(3).AlignItems(ui.Center).Shrink(0).Children(func() {
				if a.gitStatus.IsRepo {
					cntText := fmt.Sprintf(a.tr("%d 条提交", "%d commits"), len(a.gitCommits))
					if len(a.gitCommits) >= 120 {
						cntText = a.tr("120+ 条提交", "120+ commits")
					}
					ui.Text(c, cntText).FontSize(10.5).TextColor(p.TextDim).Padding(0, 4, 0, 0).SingleLine()

					a.gitLogSyncButtons(c, p, "gl-hdr")
					wincSep(c, p)

					if wincIconBtn(c, p, "gl-refresh", theme.IconRefresh, 22, false, false, a.tr("刷新提交历史", "Refresh Git Log")) {
						a.refreshGit()
					}
					if wincIconBtn(c, p, "gl-detail-toggle", theme.IconDockR, 22, !uiSt.detailHidden, false, a.tr("显示/隐藏提交详情", "Toggle Commit Details")) {
						uiSt.detailHidden = !uiSt.detailHidden
					}
					if a.cfg.ModuleEnabled("terminal") && !a.cfg.PanelDockRight {
						if wincIconBtn(c, p, "gl-to-term", theme.IconTerm, 22, false, false, a.tr("切换到终端面板", "Switch to Terminal Panel")) {
							a.openTerminalPanel()
						}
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
		Placeholder(fmt.Sprintf(a.tr("筛选提交 (%s)", "Filter (%s)"), keymap.DisplayStroke("⌘F")))
	if sf.Submitted() {
		if uiSt.searchTimer != nil {
			uiSt.searchTimer.Stop()
			uiSt.searchTimer = nil
		}
		a.refreshGitLogOnly()
	} else if sf.Changed() {
		if a.win == nil {
			a.refreshGitLogOnly()
		} else {
			if uiSt.searchTimer != nil {
				uiSt.searchTimer.Stop()
			}
			uiSt.searchTimer = time.AfterFunc(160*time.Millisecond, func() {
				a.postUI(func() {
					a.refreshGitLogOnly()
				})
			})
		}
	}

	filterChip := func(key, label, val string, active bool, menuFn func(m *ui.Menu)) {
		chip := ui.Row(c.Key(key)).Height(23).Padding(0, 5).Gap(3).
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
			ui.Text(c, label).FontSize(10.5).TextColor(p.TextDim).SingleLine()
			valTxt := ui.Text(c, val).FontSize(10.5).MaxWidth(76).SingleLine().Ellipsis("…")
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
	case "HEAD":
		brVal = a.tr("HEAD(当前)", "HEAD")
		brActive = true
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
		selectBranchFilter := func(val string) {
			a.gitCompareTarget = ""
			a.gitCompareSide = ""
			a.gitCompareResult = nil
			a.gitLogIncludeUpstream = false
			a.gitBranchFilter = val
			a.refreshGitLogOnly()
		}
		if m.Item(a.tr("HEAD (当前分支)", "HEAD (Current Branch)")).Checked(a.gitBranchFilter == "HEAD").Chosen() {
			selectBranchFilter("HEAD")
		}
		if m.Item(a.tr("全部分支", "All Branches")).Checked(a.gitBranchFilter == "" || a.gitBranchFilter == "ALL").Chosen() {
			selectBranchFilter("ALL")
		}
		if m.Item(a.tr("仅本地分支", "Local Branches")).Checked(a.gitBranchFilter == "--branches").Chosen() {
			selectBranchFilter("--branches")
		}
		if m.Item(a.tr("仅远程分支", "Remote Branches")).Checked(a.gitBranchFilter == "--remotes").Chosen() {
			selectBranchFilter("--remotes")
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
					selectBranchFilter(name)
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
					selectBranchFilter(name)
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
					selectBranchFilter(tag)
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
			a.refreshGitLogOnly()
		}
		if len(a.gitLogAuthors) > 0 {
			m.Separator()
			for _, au := range a.gitLogAuthors {
				author := au
				if m.Item(author).Checked(a.gitLogAuthorFilter == author).Chosen() {
					a.gitLogAuthorFilter = author
					a.refreshGitLogOnly()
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
				a.refreshGitLogOnly()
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
			a.refreshGitLogOnly()
		}
		if rel := filepath.ToSlash(a.activeRelPath()); rel != "" {
			m.Separator()
			if m.Item(a.tr("当前文件: ", "Current File: ") + filepath.Base(rel)).Checked(a.gitLogPathFilter == rel).Chosen() {
				a.gitLogPathFilter = rel
				a.refreshGitLogOnly()
			}
			if dir := filepath.ToSlash(filepath.Dir(rel)); dir != "" && dir != "." {
				if m.Item(a.tr("当前目录: ", "Current Dir: ") + dir).Checked(a.gitLogPathFilter == dir).Chosen() {
					a.gitLogPathFilter = dir
					a.refreshGitLogOnly()
				}
			}
		}
		if pathActive {
			m.Separator()
			if m.Item(a.tr("清除路径筛选 (", "Clear Path (") + a.gitLogPathFilter + ")").Chosen() {
				a.gitLogPathFilter = ""
				a.refreshGitLogOnly()
			}
		}
	})

	// 5. IDEA Highlight Chip (Auto dims merged commits when viewing other branches, just like IDEA!)
	hlVal := a.tr("自动", "Auto")
	hlActive := false
	switch a.gitLogHighlight {
	case "not-in-head":
		hlVal = a.tr("未合入", "Unmerged")
		hlActive = true
	case "in-head":
		hlVal = a.tr("已合入", "Merged")
		hlActive = true
	case "off":
		hlVal = a.tr("关闭变暗", "Off")
		hlActive = true
	}
	filterChip("gl-flt-highlight", a.tr("高亮", "Highlight"), hlVal, hlActive, func(m *ui.Menu) {
		m.MaxWidth(280)
		if m.Item(a.tr("自动（查看其他分支时高亮未合入）", "Auto (Highlight Unmerged on Other Branches)")).Checked(a.gitLogHighlight == "").Chosen() {
			a.gitLogHighlight = ""
		}
		if m.Item(a.tr("始终高亮未合入当前分支 (Not Merged)", "Highlight Not Merged into Current")).Checked(a.gitLogHighlight == "not-in-head").Chosen() {
			a.gitLogHighlight = "not-in-head"
		}
		if m.Item(a.tr("始终高亮当前分支已含 (Merged)", "Highlight Merged in Current")).Checked(a.gitLogHighlight == "in-head").Chosen() {
			a.gitLogHighlight = "in-head"
		}
		m.Separator()
		if m.Item(a.tr("关闭变暗（保留右侧 ✓/! 状态列）", "No Dimming (Keep ✓/! Status Column)")).Checked(a.gitLogHighlight == "off").Chosen() {
			a.gitLogHighlight = "off"
		}
	})

	// 6. IDEA Branch Compare Chip
	cmpTarget := strings.TrimSpace(a.gitCompareTarget)
	cmpActive := cmpTarget != ""
	cmpVal := a.tr("无", "Off")
	if cmpActive {
		cmpVal = cmpTarget
	}
	filterChip("gl-flt-compare", a.tr("对比", "Compare"), cmpVal, cmpActive, func(m *ui.Menu) {
		m.MaxWidth(260)
		if cmpActive {
			if m.Item(a.tr("退出分支对比", "Exit Branch Compare")).Chosen() {
				a.clearGitBranchCompare()
			}
			m.Separator()
		}
		sortMode := a.branchSortMode()
		addedLocal := false
		if len(a.gitLocalBranches) > 0 {
			sortedLocal := git.SortBranches(a.gitLocalBranches, sortMode)
			count := 0
			for _, b := range sortedLocal {
				if b.Current || (a.gitStatus.Branch != "" && b.Name == a.gitStatus.Branch) {
					continue
				}
				name := b.Name
				if m.Item(name).Checked(cmpTarget == name).Chosen() {
					a.openGitBranchCompare(name, "incoming")
				}
				addedLocal = true
				count++
				if count >= 25 {
					break
				}
			}
		}
		if len(a.gitRemoteBranches) > 0 {
			if addedLocal {
				m.Separator()
			}
			sortedRemote := git.SortBranches(a.gitRemoteBranches, sortMode)
			limit := len(sortedRemote)
			if limit > 15 {
				limit = 15
			}
			for _, b := range sortedRemote[:limit] {
				name := b.Name
				if m.Item(name).Checked(cmpTarget == name).Chosen() {
					a.openGitBranchCompare(name, "incoming")
				}
			}
		}
	})

	// 7. Clear Filters Chip (only when any filter is active)
	if a.hasActiveGitLogFilters() {
		clr := ui.Row(c.Key("gl-flt-clear")).Height(22).Padding(0, 6).Gap(3).
			AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).Shrink(0).
			Background(p.Error.Alpha(0.12)).Transition(theme.HoverTransition())
		if clr.Hovered() {
			clr.Background(p.Error.Alpha(0.22))
		}
		clr.Children(func() {
			theme.DrawIcon(c, theme.IconClose, 8.5, p.Error)
			ui.Text(c, a.tr("清除", "Clear")).FontSize(10.5).Bold().TextColor(p.Error).SingleLine()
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

	// Scoped keyboard navigation & Lazygit shortcuts inside Git Log list
	canRunLogKeys := func() bool {
		return !a.hasBlockingModal() && !uiSt.tagOpen
	}
	uiSt.listHandle.OnShortcut(c, 0, ui.KeyUp, func() {
		if !canRunLogKeys() {
			return
		}
		a.stepGitCommitSelection(-1)
	})
	uiSt.listHandle.OnShortcut(c, 0, ui.KeyDown, func() {
		if !canRunLogKeys() {
			return
		}
		a.stepGitCommitSelection(+1)
	})
	uiSt.listHandle.OnShortcut(c, 0, ui.KeyEnter, func() {
		if !canRunLogKeys() {
			return
		}
		for _, cm := range a.gitCommits {
			if cm.SHA == a.gitSelectedSHA {
				firstParent := ""
				if len(cm.Parents) > 0 {
					firstParent = cm.Parents[0]
				}
				a.openCommitDiffTab(cm.FullSHA, cm.SHA, firstParent, cm.Subject)
				break
			}
		}
	})
	uiSt.listHandle.OnShortcut(c, 0, ui.KeySlash, func() {
		if !canRunLogKeys() {
			return
		}
		uiSt.searchHandle.Focus(c)
	})
	uiSt.listHandle.OnShortcut(c, 0, ui.KeyF, func() {
		if !canRunLogKeys() || a.gitRepo == nil {
			return
		}
		a.runGitOp("Git Fetch", func(ctx context.Context) error { return a.gitRepo.Fetch(ctx) })
	})
	uiSt.listHandle.OnShortcut(c, 0, ui.KeyP, func() {
		if !canRunLogKeys() {
			return
		}
		a.triggerGitPull("", git.PullStrategyAuto)
	})
	uiSt.listHandle.OnShortcut(c, ui.Shift, ui.KeyP, func() {
		if !canRunLogKeys() {
			return
		}
		a.openGitPushDialog("")
	})
	uiSt.listHandle.OnShortcut(c, 0, ui.KeyR, func() {
		if !canRunLogKeys() {
			return
		}
		a.openGitReflogModal()
	})
	uiSt.listHandle.OnShortcut(c, ui.Cmd, ui.KeyC, func() {
		if !canRunLogKeys() {
			return
		}
		for _, cm := range a.gitCommits {
			if cm.SHA == a.gitSelectedSHA {
				a.copyTextFallback(cm.FullSHA)
				a.notifyToast(a.tr("已复制提交号", "SHA Copied"), cm.FullSHA, "info")
				break
			}
		}
	})
	uiSt.listHandle.OnShortcut(c, ui.Cmd, ui.KeyF, func() {
		if !canRunLogKeys() {
			return
		}
		uiSt.searchHandle.Focus(c)
	})

	ui.Column(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
		if standaloneToolbar {
			ui.Row(c.Key("gitlog-standalone-flt")).Height(32).Padding(0, 8).Gap(5).
				AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Row(c.Key("gl-std-filters")).Grow(1).MinWidth(0).Gap(4).AlignItems(ui.Center).Clip().Children(func() {
					a.gitLogFilterControls(c, p, uiSt, 168)
				})
				ui.Textf(c, a.tr("%d 条提交", "%d commits"), len(a.gitCommits)).FontSize(10.5).TextColor(p.TextDim).Shrink(0).SingleLine()
			})
		}

		ui.Row(c).Grow(1).FillWidth().MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			// Column 1: Collapsible Branch Tree (200px)
			if a.branchTreeOpen {
				if a.gitLogBranchW < 150 {
					a.gitLogBranchW = 212
				}
				a.gitLogBranchTreeCol(c, p, uiSt)
				uiSt.draggingBranchTree = wincVerticalSash(c, p, "gitlog-bt-sash", &a.gitLogBranchW, 150, 420, 212, false)
			} else {
				uiSt.draggingBranchTree = false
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
	btW := a.gitLogBranchW
	if btW < 150 {
		btW = 212
	}
	btTrans := theme.SidebarTransition()
	if uiSt.draggingBranchTree || c.WindowHidden() {
		btTrans = theme.NoTransition()
	}
	ui.Column(c.Key("gitlog-bt-col")).Width(btW).Shrink(0).FillHeight().
		Background(p.GroupBg).BorderWidth(0, 1, 0, 0).BorderColor(p.Border).
		Transition(btTrans).Children(func() {
		// IDEA-style Branch / Tag Search Input pinned at top of Branch Tree
		ui.Box(c.Key("bt-search-wrap")).Padding(6, 6, 4, 6).FillWidth().Shrink(0).
			BorderWidth(0, 0, 1, 0).BorderColor(p.Border.Alpha(0.6)).Children(func() {
			ui.SearchField(c.Key("bt-search"), &a.gitBranchTreeQuery).FillWidth().Height(23).
				Placeholder(a.tr("分支或标签...", "Branch or tag..."))
		})

		btQ := strings.ToLower(strings.TrimSpace(a.gitBranchTreeQuery))

		ui.Scroll(c).Grow(1).FillWidth().Children(func() {
			ui.Column(c).Padding(5, 5).Gap(1).FillWidth().Children(func() {
				// Top quick filter shortcuts: HEAD (当前分支) / 全部分支 / 本地分支 / 远程分支
				quickRow := func(key, label, filterVal, tip string, sel, isHeadShortcut bool) {
					r := ui.Row(c.Key(key)).Height(24).Padding(0, 8, 0, 8).Gap(5).
						AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
						Transition(theme.HoverTransition())
					if tip != "" {
						r.Tooltip(tip)
					}
					if sel {
						r.Background(p.Accent.Alpha(0.16))
					} else if r.Hovered() {
						r.Background(p.Hover)
					}
					r.Children(func() {
						if isHeadShortcut {
							icCol := p.TextDim
							if sel {
								icCol = p.Accent
							}
							theme.DrawIcon(c, theme.IconCheck, 10, icCol)
						}
						txt := ui.Text(c, label).FontSize(11.5).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						if sel {
							txt.Bold().TextColor(p.Text)
						} else {
							txt.TextColor(p.TextMuted)
						}
					})
					if r.Clicked() {
						a.gitCompareTarget = ""
						a.gitCompareSide = ""
						a.gitCompareResult = nil
						a.gitLogIncludeUpstream = false
						a.gitBranchFilter = filterVal
						a.refreshGitLogOnly()
					}
				}
				inCompare := strings.TrimSpace(a.gitCompareTarget) != ""
				if btQ == "" {
					headTip := a.tr("仅查看当前检出分支的提交历史", "Show commits of current checked-out branch only")
					if a.gitStatus.Branch != "" {
						headTip = a.tr("当前分支: ", "Current Branch: ") + a.gitStatus.Branch
					}
					quickRow("bt-head", a.tr("HEAD (当前分支)", "HEAD (Current)"), "HEAD", headTip, !inCompare && a.gitBranchFilter == "HEAD", true)
					quickRow("bt-all", a.tr("全部分支", "All Branches"), "ALL", "", !inCompare && (a.gitBranchFilter == "" || a.gitBranchFilter == "ALL"), false)
					quickRow("bt-local-only", a.tr("本地分支", "Local Branches"), "--branches", "", !inCompare && a.gitBranchFilter == "--branches", false)
					quickRow("bt-remote-only", a.tr("远程分支", "Remote Branches"), "--remotes", "", !inCompare && a.gitBranchFilter == "--remotes", false)

					ui.Box(c).Height(1).FillWidth().Background(p.Border).Margin(5, 4)
				}

				sortMode := a.branchSortMode()
				localFiltered := a.gitLocalBranches
				remoteFiltered := a.gitRemoteBranches
				tagsFiltered := a.gitTags
				if btQ != "" {
					localFiltered = make([]git.BranchInfo, 0, len(a.gitLocalBranches))
					for _, b := range a.gitLocalBranches {
						if strings.Contains(strings.ToLower(b.Name), btQ) {
							localFiltered = append(localFiltered, b)
						}
					}
					remoteFiltered = make([]git.BranchInfo, 0, len(a.gitRemoteBranches))
					for _, b := range a.gitRemoteBranches {
						if strings.Contains(strings.ToLower(b.Name), btQ) {
							remoteFiltered = append(remoteFiltered, b)
						}
					}
					tagsFiltered = make([]string, 0, len(a.gitTags))
					for _, tg := range a.gitTags {
						if strings.Contains(strings.ToLower(tg), btQ) {
							tagsFiltered = append(tagsFiltered, tg)
						}
					}
				}
				if uiSt.btCacheLocalTree == nil ||
					uiSt.btCacheSeq != uiSt.branchesDataVersion ||
					uiSt.btCacheQuery != btQ ||
					uiSt.btCacheSort != sortMode ||
					uiSt.btCacheLocalLen != len(localFiltered) ||
					uiSt.btCacheRemoteLen != len(remoteFiltered) {
					localAnn := a.annotateBranchFavorites(localFiltered)
					remoteAnn := a.annotateBranchFavorites(remoteFiltered)
					li := make(map[string]git.BranchInfo, len(localAnn))
					for _, b := range localAnn {
						li[b.Name] = b
					}
					ri := make(map[string]git.BranchInfo, len(remoteAnn))
					for _, b := range remoteAnn {
						ri[b.Name] = b
					}
					uiSt.btCacheSeq = uiSt.branchesDataVersion
					uiSt.btCacheQuery = btQ
					uiSt.btCacheSort = sortMode
					uiSt.btCacheLocalLen = len(localFiltered)
					uiSt.btCacheRemoteLen = len(remoteFiltered)
					uiSt.btCacheLocalInfo = li
					uiSt.btCacheRemoteInfo = ri
					uiSt.btCacheLocalTree = git.BuildSortedPrefixTree(localAnn, sortMode)
					uiSt.btCacheRemoteTree = git.BuildSortedPrefixTree(remoteAnn, sortMode)
					uiSt.btCacheFavorites = a.collectFavoriteBranches(localAnn, remoteAnn, sortMode)
				}
				localInfo := uiSt.btCacheLocalInfo
				remoteInfo := uiSt.btCacheRemoteInfo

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

				// IDEA-style Favorite branches quick-access group
				if len(uiSt.btCacheFavorites) > 0 {
					a.branchTreeGroup(c, p, "_fav", a.tr("收藏", "Favorites"), len(uiSt.btCacheFavorites), nil, func() {
						for _, fb := range uiSt.btCacheFavorites {
							a.renderBranchTreeLeafRow(c, p, fb, fb.Name, "fav", 1, sortMode, !fb.Remote)
						}
					})
				}

				// Local branches ('/' prefix tree, consistently sorted & cached)
				a.branchTreeGroup(c, p, "_local", a.tr("本地", "Local"), len(localFiltered), nil, func() {
					a.renderPrefixTree(c, p, uiSt, uiSt.btCacheLocalTree, localInfo, sortMode, "local", 1, true)
				})

				// Remote branches ('/' prefix tree, consistently sorted & cached)
				if len(remoteFiltered) > 0 {
					a.branchTreeGroup(c, p, "_remote", a.tr("远程", "Remote"), len(remoteFiltered), nil, func() {
						a.renderPrefixTree(c, p, uiSt, uiSt.btCacheRemoteTree, remoteInfo, sortMode, "remote", 1, false)
					})
				}

				// Tags (with quick + Create Tag action)
				if btQ == "" || len(tagsFiltered) > 0 {
					a.branchTreeGroup(c, p, "_tags", a.tr("标签", "Tags"), len(tagsFiltered), func() bool {
						if wincIconBtn(c, p, "btag-add", theme.IconPlus, 17, false, false, a.tr("新建标签", "Create Tag")) {
							uiSt.tagOpen = true
							uiSt.tagName = ""
							uiSt.tagRef = "HEAD"
							uiSt.tagMsg = ""
							return true
						}
						return false
					}, func() {
						if len(tagsFiltered) == 0 {
							ui.Text(c, a.tr("暂无标签", "No tags")).FontSize(11).TextColor(p.TextDim).Padding(2, 8, 2, 22)
							return
						}
						for _, tg := range tagsFiltered {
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
									a.gitCompareTarget = ""
									a.gitCompareSide = ""
									a.gitCompareResult = nil
									a.gitLogIncludeUpstream = false
									a.gitBranchFilter = t
									a.refreshGitLogOnly()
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
								if m.Item(a.tr("推送此标签到远程 (Push Tag)", "Push Tag to Remote")).Chosen() {
									a.runGitOp("Push Tag "+t, func(ctx context.Context) error {
										return a.gitRepo.PushTag(ctx, "", t)
									})
								}
								if m.Item(a.tr("复制标签名", "Copy Tag Name")).Chosen() {
									c.WriteClipboard(t)
									a.notifyToast(a.tr("已复制标签名", "Tag Copied"), t, "info")
								}
								m.Separator()
								if m.Item(a.tr("删除标签 (Delete Tag)", "Delete Tag")).Danger().Chosen() {
									a.runGitOp(a.tr("删除标签 ", "Delete Tag ")+t, func(ctx context.Context) error {
										return a.gitRepo.DeleteTag(ctx, t)
									})
								}
								if m.Item(a.tr("删除远程标签 (Delete Remote Tag)", "Delete Remote Tag")).Danger().Chosen() {
									a.openGitConfirmModal(
										a.tr("删除远程标签", "Delete Remote Tag"),
										fmt.Sprintf(a.tr("确定要从远程仓库删除标签 '%s' 吗？此操作将影响所有协作者。", "Delete tag '%s' from the remote repository? This affects all collaborators."), t),
										a.tr("删除远程标签", "Delete Remote Tag"),
										true,
										func() {
											a.runGitOp("Delete Remote Tag "+t, func(ctx context.Context) error {
												return a.gitRepo.DeleteRemoteTag(ctx, "", t)
											})
										},
									)
								}
							})
							if r.Clicked() {
								a.gitCompareTarget = ""
								a.gitCompareSide = ""
								a.gitCompareResult = nil
								a.gitLogIncludeUpstream = false
								a.gitBranchFilter = tag
								a.refreshGitLogOnly()
							}
						}
					})
				}

				// Worktrees (respecting branch tree search filter)
				filteredWTs := a.gitWorktrees
				if btQ != "" {
					filteredWTs = make([]git.WorktreeInfo, 0, len(a.gitWorktrees))
					for _, wt := range a.gitWorktrees {
						if strings.Contains(strings.ToLower(wt.Name), btQ) ||
							strings.Contains(strings.ToLower(wt.Branch), btQ) ||
							strings.Contains(strings.ToLower(wt.Path), btQ) {
							filteredWTs = append(filteredWTs, wt)
						}
					}
				}
				if len(filteredWTs) > 0 {
					a.branchTreeGroup(c, p, "_wt", a.tr("工作树", "Worktrees"), len(filteredWTs), func() bool {
						if wincIconBtn(c, p, "bwt-add", theme.IconPlus, 17, false, false, a.tr("新建工作树", "New Worktree")) {
							a.openNewBranchForm(true)
							return true
						}
						return false
					}, func() {
						curRoot := ""
						if a.gitRepo != nil {
							curRoot = a.gitRepo.Root()
						}
						for _, wt := range filteredWTs {
							w := wt
							isCur := curRoot != "" && git.SamePath(w.Path, curRoot)
							var tipLines []string
							tipLines = append(tipLines, w.Path)
							if w.Branch != "" {
								tipLines = append(tipLines, a.tr("分支: ", "Branch: ")+w.Branch)
							} else if w.Detached && w.HeadSHA != "" {
								tipLines = append(tipLines, a.tr("分离 HEAD: ", "Detached HEAD: ")+w.HeadSHA)
							}
							if w.Locked {
								lockLine := a.tr("状态: 已锁定", "Status: Locked")
								if strings.TrimSpace(w.LockReason) != "" {
									lockLine += " (" + strings.TrimSpace(w.LockReason) + ")"
								}
								tipLines = append(tipLines, lockLine)
							}
							if w.Prunable {
								pruneLine := a.tr("状态: 目录已失效（点击清理）", "Status: Stale / Prunable (click to prune)")
								if strings.TrimSpace(w.PruneReason) != "" {
									pruneLine += " (" + strings.TrimSpace(w.PruneReason) + ")"
								}
								tipLines = append(tipLines, pruneLine)
							}
							if w.DirtyCount > 0 || w.Ahead > 0 || w.Behind > 0 {
								var statParts []string
								if w.DirtyCount > 0 {
									statParts = append(statParts, fmt.Sprintf(a.tr("%d 个未提交变更", "%d uncommitted"), w.DirtyCount))
								}
								if w.Behind > 0 {
									statParts = append(statParts, fmt.Sprintf("↓%d", w.Behind))
								}
								if w.Ahead > 0 {
									statParts = append(statParts, fmt.Sprintf("↑%d", w.Ahead))
								}
								tipLines = append(tipLines, strings.Join(statParts, " · "))
							}

							r := ui.Row(c.Key("bwt:"+w.Path)).Height(23).Padding(0, 8, 0, 18).Gap(4).
								AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
								Tooltip(strings.Join(tipLines, "\n")).Transition(theme.HoverTransition())
							if isCur {
								r.Background(p.CurrentFile)
							} else if r.Hovered() {
								r.Background(p.Hover)
							}
							r.Children(func() {
								if w.Prunable {
									theme.DrawIcon(c, theme.IconAlert, 10.5, p.Warning)
								} else {
									icCol := p.AIViolet
									if isCur {
										icCol = p.Accent
									}
									theme.DrawIcon(c, theme.IconFolder, 10.5, icCol)
								}
								lbl := w.Name
								if w.Main {
									lbl = a.tr("主工作树", "Main")
								}
								t := ui.Text(c, lbl).FontSize(11.5).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
								if w.Prunable {
									t.TextColor(p.TextDim)
								} else if isCur {
									t.Bold().TextColor(p.Text)
								} else {
									t.TextColor(p.TextMuted)
								}
								if w.Branch == "" && w.Detached && w.HeadSHA != "" {
									ui.Text(c, w.HeadSHA).FontSize(9.5).TextColor(p.TextDim).Shrink(0).SingleLine()
								}
								if w.Prunable {
									ui.Row(c).Height(15).Padding(0, 4).Center().Radius(3.5).
										Background(p.Warning.Alpha(0.16)).Shrink(0).Children(func() {
										ui.Text(c, a.tr("已失效", "Stale")).FontSize(8.5).Bold().TextColor(p.Warning).SingleLine()
									})
								}
								if w.Locked {
									ui.Row(c).Height(15).Padding(0, 4).Center().Radius(3.5).
										Background(p.Warning.Alpha(0.14)).BorderWidth(1).BorderColor(p.Warning.Alpha(0.32)).Shrink(0).Children(func() {
										ui.Text(c, a.tr("锁定", "Lock")).FontSize(8.5).Bold().TextColor(p.Warning).SingleLine()
									})
								}
								if w.DirtyCount > 0 {
									ui.Textf(c, "•%d", w.DirtyCount).FontSize(9.5).TextColor(p.Warning).FontFeatures("tnum").Shrink(0).SingleLine()
								}
								if w.Behind > 0 {
									ui.Textf(c, "↓%d", w.Behind).FontSize(9.5).Bold().TextColor(p.Accent).FontFeatures("tnum").Shrink(0).SingleLine()
								}
								if w.Ahead > 0 {
									ui.Textf(c, "↑%d", w.Ahead).FontSize(9.5).Bold().TextColor(p.GitAdd).FontFeatures("tnum").Shrink(0).SingleLine()
								}
							})
							r.ContextMenu(func(m *ui.Menu) {
								a.worktreeContextMenu(c, m, w, isCur, false)
							})
							if r.Clicked() {
								if w.Prunable {
									a.openGitConfirmModal(
										a.tr("清理无效工作树", "Prune Stale Worktree"),
										fmt.Sprintf(a.tr("工作树 '%s' 对应目录已不存在，是否运行 git worktree prune 清理无效记录？", "Directory for worktree '%s' no longer exists. Run git worktree prune to clean up stale metadata?"), w.Name),
										a.tr("立即清理", "Prune"),
										false,
										func() {
											a.runGitOp(a.tr("清理无效工作树", "Prune Worktrees"), func(ctx context.Context) error {
												return a.gitRepo.PruneWorktrees(ctx)
											})
										},
									)
								} else if !isCur {
									a.openWorkspaceInNewWindow(w.Path)
								}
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

// combineRefDecorations merges matching local/HEAD + remote ref pairs (e.g.
// "develop" + "origin/develop") into a single IDEA-style "origin & develop" pill.
func combineRefDecorations(decs []git.RefDecoration) []git.RefDecoration {
	if len(decs) <= 1 {
		return decs
	}
	remoteByShort := make(map[string]int)
	remotePrefix := make(map[string]string)
	for i, d := range decs {
		if d.Kind == "remote" {
			if rem, short, ok := git.SplitRemoteBranch(d.Name); ok {
				if _, exists := remoteByShort[short]; !exists {
					remoteByShort[short] = i
					remotePrefix[short] = rem
				}
			}
		}
	}
	consumed := make(map[int]bool)
	out := make([]git.RefDecoration, 0, len(decs))
	for i, d := range decs {
		if consumed[i] {
			continue
		}
		if d.Kind == "head" || d.Kind == "local" {
			if rIdx, ok := remoteByShort[d.Name]; ok && !consumed[rIdx] {
				consumed[rIdx] = true
				merged := d
				merged.Name = remotePrefix[d.Name] + " & " + d.Name
				out = append(out, merged)
				continue
			}
		}
		out = append(out, d)
	}
	return out
}

func drawCommitStatusCirclePainter(pt *ui.Painter, r ui.Rect, kind string, bg ui.Color) {
	cx := r.X + r.W*0.5
	cy := r.Y + r.H*0.5
	rad := float32(5.2)
	if maxR := min(r.W, r.H)*0.5 - 0.6; maxR < rad {
		rad = maxR
	}
	if rad < 3.0 {
		rad = 3.0
	}
	circle := &ui.Path{}
	circle.Circle(cx, cy, rad)
	pt.FillPath(circle, bg)

	fg := ui.Hex("#FFFFFF")
	stroke := rad * 0.255
	if stroke < 1.15 {
		stroke = 1.15
	}
	switch kind {
	case "merged", "cherry":
		chk := &ui.Path{}
		chk.Cap(ui.RoundCap)
		chk.MoveTo(cx-rad*0.44, cy+rad*0.04)
		chk.LineTo(cx-rad*0.10, cy+rad*0.38)
		chk.LineTo(cx+rad*0.46, cy-rad*0.32)
		pt.StrokePath(chk, stroke, fg)
	case "unmerged":
		stem := &ui.Path{}
		stem.Cap(ui.RoundCap)
		stem.MoveTo(cx, cy-rad*0.50)
		stem.LineTo(cx, cy+rad*0.08)
		pt.StrokePath(stem, stroke*1.06, fg)
		dot := &ui.Path{}
		dot.Circle(cx, cy+rad*0.46, rad*0.165)
		pt.FillPath(dot, fg)
	case "incoming":
		shaft := &ui.Path{}
		shaft.Cap(ui.RoundCap)
		shaft.MoveTo(cx, cy-rad*0.46)
		shaft.LineTo(cx, cy+rad*0.38)
		pt.StrokePath(shaft, stroke*0.96, fg)
		head := &ui.Path{}
		head.Cap(ui.RoundCap)
		head.MoveTo(cx-rad*0.36, cy+rad*0.05)
		head.LineTo(cx, cy+rad*0.42)
		head.LineTo(cx+rad*0.36, cy+rad*0.05)
		pt.StrokePath(head, stroke*0.96, fg)
	case "outgoing":
		shaft := &ui.Path{}
		shaft.Cap(ui.RoundCap)
		shaft.MoveTo(cx, cy+rad*0.46)
		shaft.LineTo(cx, cy-rad*0.38)
		pt.StrokePath(shaft, stroke*0.96, fg)
		head := &ui.Path{}
		head.Cap(ui.RoundCap)
		head.MoveTo(cx-rad*0.36, cy-rad*0.05)
		head.LineTo(cx, cy-rad*0.42)
		head.LineTo(cx+rad*0.36, cy-rad*0.05)
		pt.StrokePath(head, stroke*0.96, fg)
	}
}

func (a *App) drawCommitStatusCircle(c *ui.Context, p theme.Palette, key string, cm git.Commit, curLabel string, dimRow bool) {
	var kind, label, tip string
	var bg ui.Color
	switch {
	case cm.CherryState == ">":
		kind = "unmerged"
		bg = ui.Hex("#DC5555")
		if !p.Dark {
			bg = p.Error
		}
		label = a.tr("未合入", "Unmerged")
		tip = fmt.Sprintf(a.tr("! 尚未合入当前分支 '%s'", "! Not merged into current branch '%s'"), curLabel)
	case cm.CherryState == "<":
		kind = "merged"
		bg = ui.Hex("#3FA05C")
		if !p.Dark {
			bg = p.GitAdd
		}
		label = a.tr("仅当前", "Current")
		tip = fmt.Sprintf(a.tr("✓ 当前分支 '%s' 独有提交", "✓ Only in current branch '%s'"), curLabel)
	case cm.CherryState == "=" || cm.CherryPicked:
		kind = "cherry"
		bg = ui.Hex("#14A89A")
		label = a.tr("已拣选", "Cherry-Picked")
		tip = fmt.Sprintf(a.tr("✓ 已合入当前分支 '%s'（Cherry-Pick 补丁等价）", "✓ Merged into '%s' (patch-equivalent cherry-pick)"), curLabel)
	case cm.Incoming:
		kind = "incoming"
		bg = p.Accent
		label = a.tr("远程更新", "Incoming")
		tip = a.tr("↓ 远程分支新提交，尚未拉取到当前分支", "↓ Incoming remote commit not yet pulled into current branch")
	case cm.Outgoing:
		kind = "outgoing"
		bg = ui.Hex("#3FA05C")
		if !p.Dark {
			bg = p.GitAdd
		}
		label = a.tr("待推送", "Outgoing")
		tip = fmt.Sprintf(a.tr("↑ 已在当前分支 '%s'，尚未推送到远端", "↑ Local commit on '%s', not yet pushed"), curLabel)
	case cm.InHead:
		kind = "merged"
		bg = ui.Hex("#3FA05C")
		if !p.Dark {
			bg = p.GitAdd
		}
		if dimRow {
			bg = bg.Alpha(0.82)
		}
		label = a.tr("已合入", "Merged")
		tip = fmt.Sprintf(a.tr("✓ 已合入当前分支 '%s'", "✓ Merged into current branch '%s'"), curLabel)
	default:
		kind = "unmerged"
		bg = ui.Hex("#DC5555")
		if !p.Dark {
			bg = p.Error
		}
		label = a.tr("未合入", "Unmerged")
		tip = fmt.Sprintf(a.tr("! 尚未合入当前分支 '%s'", "! Not merged into current branch '%s'"), curLabel)
	}

	box := ui.Box(c.Key(key)).Width(16).Height(16).Shrink(0).Label(label).Tooltip(tip)
	k, col := kind, bg
	box.Draw(func(pt *ui.Painter, r ui.Rect) {
		drawCommitStatusCirclePainter(pt, r, k, col)
	})
}

func drawCommitStatusPill(c *ui.Context, key, label, tip string, fg, bg, border ui.Color) {
	pill := ui.Row(c.Key(key)).Height(17).Padding(0, 5).Center().Radius(3.5).
		Background(bg).BorderWidth(1).BorderColor(border).Shrink(0)
	if tip != "" {
		pill.Tooltip(tip)
	}
	pill.Children(func() {
		ui.Text(c, label).FontSize(9.5).Bold().TextColor(fg).SingleLine()
	})
}

func (a *App) gitLogTopBanner(c *ui.Context, p theme.Palette) {
	cmpTarget := strings.TrimSpace(a.gitCompareTarget)
	if cmpTarget != "" {
		curLabel := strings.TrimSpace(a.gitStatus.Branch)
		if curLabel == "" {
			curLabel = "HEAD"
		}
		var inCount, outCount, cherryCount int
		if a.gitCompareResult != nil {
			inCount = a.gitCompareResult.IncomingCount
			outCount = a.gitCompareResult.OutgoingCount
			cherryCount = a.gitCompareResult.CherryPickedCount
		}
		side := strings.ToLower(strings.TrimSpace(a.gitCompareSide))
		if side == "" {
			side = "incoming"
		}

		ui.Row(c.Key("gl-cmp-banner")).MinHeight(30).Padding(4, 10).Gap(6).FillWidth().Wrap().
			AlignItems(ui.Center).Background(p.Accent.Alpha(0.08)).
			BorderWidth(0, 0, 1, 0).BorderColor(p.Accent.Alpha(0.28)).Children(func() {
			theme.DrawIcon(c, theme.IconGit, 11, p.Accent)
			ui.Text(c, fmt.Sprintf(a.tr("对比 '%s' ⇄ '%s'", "Compare '%s' ⇄ '%s'"), curLabel, cmpTarget)).
				FontSize(11).Bold().TextColor(p.Text).Shrink(1).MinWidth(80).SingleLine().Ellipsis("…")

			sidePill := func(key, label string, active bool, accent ui.Color, targetSide string) {
				btn := ui.Row(c.Key(key)).Height(20).Padding(0, 6).Center().Radius(4).
					Cursor(ui.CursorPointer).Shrink(0).Transition(theme.HoverTransition())
				if active {
					btn.Background(accent.Alpha(0.18)).BorderWidth(1).BorderColor(accent.Alpha(0.45))
				} else {
					btn.Background(p.CardBg).BorderWidth(1).BorderColor(p.Border)
					if btn.Hovered() {
						btn.Background(p.Hover)
					}
				}
				btn.Children(func() {
					txt := ui.Text(c, label).FontSize(10).FontFeatures("tnum").SingleLine()
					if active {
						txt.Bold().TextColor(accent)
					} else {
						txt.TextColor(p.TextMuted)
					}
				})
				if btn.Clicked() {
					a.openGitBranchCompare(cmpTarget, targetSide)
				}
			}

			sidePill("gl-cmp-in", fmt.Sprintf(a.tr("未合入当前 ↓%d", "Incoming ↓%d"), inCount), side == "incoming", p.Accent, "incoming")
			sidePill("gl-cmp-out", fmt.Sprintf(a.tr("仅在当前 ↑%d", "Outgoing ↑%d"), outCount), side == "outgoing", p.GitAdd, "outgoing")
			sidePill("gl-cmp-both", a.tr("双向全部", "Both"), side == "both", p.Accent, "both")

			if cherryCount > 0 {
				ui.Row(c.Key("gl-cmp-cherry")).Height(20).Padding(0, 6).Center().Radius(4).
					Background(p.GitAdd.Alpha(0.09)).BorderWidth(1).BorderColor(p.GitAdd.Alpha(0.24)).Shrink(0).
					Tooltip(a.tr("两侧分支存在补丁等价的提交（Cherry-Pick）", "Patch-equivalent commits present on both branches")).Children(func() {
					ui.Textf(c, a.tr("= %d 已拣选", "= %d Picked"), cherryCount).FontSize(10).TextColor(p.GitAdd).FontFeatures("tnum").SingleLine()
				})
			}

			ui.Box(c).Grow(1)

			if diffMicroTextBtn(c, p, "gl-cmp-files", a.tr("查看文件差异", "File Diff"), false,
				a.tr("对比两个分支的全部变更文件", "Compare changed files between both branches")) {
				a.compareBranchWithCurrent(cmpTarget)
			}
			if diffMicroTextBtn(c, p, "gl-cmp-merge", a.tr("合并到当前", "Merge"), true,
				fmt.Sprintf(a.tr("将 '%s' 合并到 '%s'", "Merge '%s' into '%s'"), cmpTarget, curLabel)) {
				a.mergeBranchIntoCurrent(cmpTarget)
			}
			if wincIconBtn(c, p, "gl-cmp-close", theme.IconClose, 20, false, false, a.tr("退出分支对比", "Exit Branch Compare")) {
				a.clearGitBranchCompare()
			}
		})
		return
	}

	// 2. Other-Branch Merge-Status Summary Banner (when viewing another branch like develop/main)
	bf := strings.TrimSpace(a.gitBranchFilter)
	curLabel := strings.TrimSpace(a.gitStatus.Branch)
	if curLabel == "" {
		curLabel = "HEAD"
	}
	if a.gitFilterRelValid && a.gitFilterRelTarget == bf && bf != "" && bf != "HEAD" && bf != curLabel {
		cherryCnt := 0
		for _, cm := range a.gitCommits {
			if cm.CherryPicked {
				cherryCnt++
			}
		}
		unmergedCnt := a.gitFilterRelBehind
		if cherryCnt > 0 && unmergedCnt >= cherryCnt {
			unmergedCnt -= cherryCnt
		}
		aheadCnt := a.gitFilterRelAhead
		bannerBg := p.GitAdd.Alpha(0.08)
		bannerBorder := p.GitAdd.Alpha(0.26)
		if unmergedCnt > 0 {
			bannerBg = p.Error.Alpha(0.07)
			bannerBorder = p.Error.Alpha(0.24)
		}
		ui.Row(c.Key("gl-rel-banner")).MinHeight(30).Padding(4, 10).Gap(7).FillWidth().Wrap().
			AlignItems(ui.Center).Background(bannerBg).
			BorderWidth(0, 0, 1, 0).BorderColor(bannerBorder).Children(func() {
			dotBox := ui.Box(c.Key("gl-rel-dot")).Width(13).Height(13).Shrink(0)
			if unmergedCnt > 0 {
				errCol := ui.Hex("#DC5555")
				if !p.Dark {
					errCol = p.Error
				}
				dotBox.Draw(func(pt *ui.Painter, r ui.Rect) {
					drawCommitStatusCirclePainter(pt, r, "unmerged", errCol)
				})
				ui.Textf(c, a.tr("'%s' 有 %d 条提交尚未合入当前分支 '%s'", "'%s' has %d commit(s) not merged into '%s'"), bf, unmergedCnt, curLabel).
					FontSize(11).Bold().TextColor(p.Text).Shrink(1).MinWidth(80).SingleLine().Ellipsis("…")
				if cherryCnt > 0 {
					ui.Textf(c, a.tr("· %d 条已拣选", "· %d cherry-picked"), cherryCnt).
						FontSize(10.5).TextColor(ui.Hex("#14B8A6")).Shrink(0).SingleLine()
				}
				if aheadCnt > 0 {
					ui.Textf(c, a.tr("· 当前独有 %d 条", "· %d only in current"), aheadCnt).
						FontSize(10.5).TextColor(p.TextMuted).Shrink(0).SingleLine()
				}
			} else {
				okCol := ui.Hex("#3FA65C")
				dotBox.Draw(func(pt *ui.Painter, r ui.Rect) {
					drawCommitStatusCirclePainter(pt, r, "merged", okCol)
				})
				msg := fmt.Sprintf(a.tr("'%s' 的提交已全部合入当前分支 '%s'", "All commits from '%s' are merged into '%s'"), bf, curLabel)
				if cherryCnt > 0 {
					msg += fmt.Sprintf(a.tr("（含 %d 条已拣选）", " (incl. %d cherry-picked)"), cherryCnt)
				}
				ui.Text(c, msg).
					FontSize(11).Bold().TextColor(p.GitAdd).Shrink(1).MinWidth(80).SingleLine().Ellipsis("…")
			}

			ui.Box(c).Grow(1)

			// Right-side micro legend + 1-click actions
			ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
				legendItem := func(k, kind, text string, col ui.Color) {
					ui.Row(c.Key(k)).Gap(3).AlignItems(ui.Center).Shrink(0).Children(func() {
						b := ui.Box(c).Width(11).Height(11).Shrink(0)
						kk, cc := kind, col
						b.Draw(func(pt *ui.Painter, r ui.Rect) {
							drawCommitStatusCirclePainter(pt, r, kk, cc)
						})
						ui.Text(c, text).FontSize(10).TextColor(p.TextDim).SingleLine()
					})
				}
				legendItem("gl-leg-ok", "merged", a.tr("已合入", "Merged"), ui.Hex("#3FA05C"))
				legendItem("gl-leg-unm", "unmerged", a.tr("未合入", "Unmerged"), ui.Hex("#DC5555"))
			})

			if unmergedCnt > 0 {
				if diffMicroTextBtn(c, p, "gl-rel-only-unm", fmt.Sprintf(a.tr("只看未合入 (%d)", "Unmerged Only (%d)"), unmergedCnt), true,
					a.tr("仅筛选尚未合入当前分支的提交（含 Cherry-Pick 等价检测）", "Filter only commits not merged into current branch")) {
					a.openGitBranchCompare(bf, "incoming")
				}
			}
			if diffMicroTextBtn(c, p, "gl-rel-files", a.tr("文件差异", "File Diff"), false,
				a.tr("对比两个分支的全部变更文件", "Compare changed files between both branches")) {
				a.compareBranchWithCurrent(bf)
			}
			if unmergedCnt > 0 {
				if diffMicroTextBtn(c, p, "gl-rel-merge", a.tr("合并到当前", "Merge"), false,
					fmt.Sprintf(a.tr("将 '%s' 合并到 '%s'", "Merge '%s' into '%s'"), bf, curLabel)) {
					a.mergeBranchIntoCurrent(bf)
				}
			}
		})
		return
	}

	// 3. Upstream Sync Banner when filtering a single local branch (or HEAD) with upstream ahead/behind delta
	if bf == "" || bf == "ALL" || bf == "--branches" || bf == "--remotes" {
		return
	}
	targetBranchName := bf
	if targetBranchName == "HEAD" {
		targetBranchName = strings.TrimSpace(a.gitStatus.Branch)
	}
	if targetBranchName == "" {
		return
	}
	var targetLocal *git.BranchInfo
	for i := range a.gitLocalBranches {
		if a.gitLocalBranches[i].Name == targetBranchName {
			targetLocal = &a.gitLocalBranches[i]
			break
		}
	}
	if targetLocal == nil || strings.TrimSpace(targetLocal.Upstream) == "" || (targetLocal.Behind == 0 && targetLocal.Ahead == 0) {
		return
	}
	b := *targetLocal
	ui.Row(c.Key("gl-up-banner")).MinHeight(29).Padding(4, 10).Gap(6).FillWidth().Wrap().
		AlignItems(ui.Center).Background(p.GroupBg).
		BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		theme.DrawIcon(c, theme.IconGlobe, 10.5, p.Accent)
		ui.Text(c, fmt.Sprintf(a.tr("跟踪 %s：", "Tracking %s:"), b.Upstream)).
			FontSize(11).TextColor(p.TextMuted).Shrink(1).MinWidth(60).SingleLine().Ellipsis("…")
		if b.Behind > 0 {
			ui.Textf(c, a.tr("远程领先 ↓%d", "Remote ↓%d"), b.Behind).
				FontSize(10.5).Bold().TextColor(p.Accent).FontFeatures("tnum").Shrink(0).SingleLine()
		}
		if b.Behind > 0 && b.Ahead > 0 {
			ui.Text(c, "·").FontSize(10.5).TextColor(p.TextDim).Shrink(0).SingleLine()
		}
		if b.Ahead > 0 {
			ui.Textf(c, a.tr("本地领先 ↑%d", "Local ↑%d"), b.Ahead).
				FontSize(10.5).Bold().TextColor(p.GitAdd).FontFeatures("tnum").Shrink(0).SingleLine()
		}

		ui.Box(c).Grow(1)

		if b.Behind > 0 {
			toggleLbl := a.tr("包含远程更新", "Include Remote")
			toggleTip := a.tr("在提交图中同时显示远程分支未拉取的提交", "Include unpulled remote commits in the commit graph")
			if a.gitLogIncludeUpstream {
				toggleLbl = a.tr("仅看本地", "Local Only")
				toggleTip = a.tr("隐藏远程未拉取的提交，仅查看本地分支历史", "Show only local branch history")
			}
			if diffMicroTextBtn(c, p, "gl-up-toggle", toggleLbl, a.gitLogIncludeUpstream, toggleTip) {
				a.gitLogIncludeUpstream = !a.gitLogIncludeUpstream
				a.refreshGitLogOnly()
			}

			pullAction := ui.Row(c.Key("gl-up-pull")).Height(20).Padding(0, 7).Gap(4).Center().
				Radius(4).Background(p.Accent.Alpha(0.14)).BorderWidth(1).BorderColor(p.Accent.Alpha(0.38)).
				Cursor(ui.CursorPointer).Shrink(0).Transition(theme.HoverTransition()).
				Tooltip(a.tr("拉取远程更新（右键选择策略）", "Pull upstream updates (right-click for strategy)"))
			if pullAction.Hovered() {
				pullAction.Background(p.Accent.Alpha(0.24))
			}
			pullAction.Children(func() {
				theme.DrawIcon(c, theme.IconPull, 10, p.Accent)
				ui.Text(c, a.tr("拉取更新", "Pull")).FontSize(10).Bold().TextColor(p.Accent).SingleLine()
			})
			pullAction.ContextMenu(func(m *ui.Menu) {
				a.pullStrategyMenu(m, b.Name)
			})
			if pullAction.Clicked() {
				a.triggerGitPull(b.Name, git.PullStrategyAuto)
			}
		}

		if b.Ahead > 0 {
			pushAction := ui.Row(c.Key("gl-up-push")).Height(20).Padding(0, 7).Gap(4).Center().
				Radius(4).Background(p.GitAdd.Alpha(0.14)).BorderWidth(1).BorderColor(p.GitAdd.Alpha(0.38)).
				Cursor(ui.CursorPointer).Shrink(0).Transition(theme.HoverTransition()).
				Tooltip(a.tr("打开推送预览对话框", "Open Push Dialog"))
			if pushAction.Hovered() {
				pushAction.Background(p.GitAdd.Alpha(0.24))
			}
			pushAction.Children(func() {
				theme.DrawIcon(c, theme.IconPush, 10, p.GitAdd)
				ui.Text(c, a.tr("推送", "Push")).FontSize(10).Bold().TextColor(p.GitAdd).SingleLine()
			})
			if pushAction.Clicked() {
				a.openGitPushDialog(b.Name)
			}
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

	curLabel := strings.TrimSpace(a.gitStatus.Branch)
	if curLabel == "" {
		curLabel = "HEAD"
	}
	viewingOtherBranch := strings.TrimSpace(a.gitCompareTarget) == "" &&
		a.gitBranchFilter != "" &&
		a.gitBranchFilter != "ALL" &&
		a.gitBranchFilter != "--branches" &&
		a.gitBranchFilter != "--remotes" &&
		a.gitBranchFilter != a.gitStatus.Branch &&
		a.gitBranchFilter != "HEAD"
	hasAnyUnmerged := false
	for _, cm := range a.gitCommits {
		if !cm.IsMergedIntoHead() {
			hasAnyUnmerged = true
			break
		}
	}
	autoDimMerged := a.gitLogHighlight == "" && strings.TrimSpace(a.gitCompareTarget) == "" && (viewingOtherBranch || hasAnyUnmerged)

	col := ui.Column(c.Key("gitlog-graph-col")).Bind(&uiSt.listHandle).Focusable().
		Grow(1).MinWidth(260).FillHeight()
	col.Children(func() {
		a.gitLogTopBanner(c, p)

		ui.Scroll(c).Grow(1).FillWidth().Children(func() {
			// Gap(0) keeps multi-lane vertical lines 100% seamless across adjacent commit rows!
			ui.Column(c).Padding(2, 4, 4, 4).Gap(0).FillWidth().Children(func() {
				if len(a.gitCommits) == 0 {
					ui.Column(c).FillWidth().Padding(28).Center().Gap(6).Children(func() {
						theme.DrawIcon(c, theme.IconGit, 18, p.TextDim)
						emptyMsg := a.tr("无匹配提交", "No matching commits")
						if strings.TrimSpace(a.gitCompareTarget) != "" {
							emptyMsg = a.tr("当前对比方向无差异提交", "No differing commits in this compare direction")
						}
						ui.Text(c, emptyMsg).FontSize(12).TextColor(p.TextDim)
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
					merged := cmCopy.IsMergedIntoHead()
					isMerge := len(cmCopy.Parents) > 1

					// IDEA-style brightness hierarchy:
					// - Unmerged commits stay crisp bright white so they stand out immediately.
					// - Already-merged commits dim cleanly in Auto / Not-in-Head modes.
					// - Merge commits soften slightly so real feature commits stand out like IDEA.
					dimRow := false
					switch a.gitLogHighlight {
					case "not-in-head":
						dimRow = merged
					case "in-head":
						dimRow = !merged
					case "off":
						dimRow = false
					default: // "" = Auto (IDEA behavior)
						dimRow = autoDimMerged && merged
					}
					highlightUnmerged := (a.gitLogHighlight == "not-in-head" && !merged) ||
						(strings.TrimSpace(a.gitCompareTarget) != "" && cmCopy.CherryState == ">")

					row := ui.Row(c.Key("cm:"+cmCopy.FullSHA)).Height(28).Padding(0, 8, 0, 4).Gap(6).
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
					} else if highlightUnmerged {
						row.Background(p.Error.Alpha(0.06))
					}
					if highlightUnmerged {
						row.BorderWidth(0, 0, 0, 2).BorderColor(p.Error.Alpha(0.75))
					}

					isHead := false
					for _, dec := range cmCopy.Decorations {
						if dec.IsHead || dec.Kind == "head" {
							isHead = true
							break
						}
					}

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

						// 2. Commit Subject (refined IDEA bright vs dimmed contrast)
						explicitHighlight := a.gitLogHighlight == "not-in-head" || a.gitLogHighlight == "in-head"
						subjCol := p.Text
						if dimRow {
							switch {
							case isMerge && explicitHighlight:
								subjCol = p.Text.Alpha(0.44)
							case isMerge:
								subjCol = p.Text.Alpha(0.50)
							case explicitHighlight:
								subjCol = p.Text.Alpha(0.54)
							default:
								subjCol = p.Text.Alpha(0.64)
							}
						} else if isMerge {
							subjCol = p.TextMuted.Alpha(0.84)
						}
						subj := ui.Text(c, cmCopy.Subject).FontSize(12).Grow(1).MinWidth(48).SingleLine().Ellipsis("…").TextColor(subjCol)
						if sel || (!dimRow && !isMerge && a.gitLogHighlight == "not-in-head") {
							subj.Bold()
						}

						// 3. Compact Sync / Compare Pills (only for Incoming, Outgoing, or Cherry-Picked — clean & uncluttered!)
						if cmCopy.CherryState != "" {
							switch cmCopy.CherryState {
							case "=":
								drawCommitStatusPill(c, "st:"+cmCopy.SHA+":eq", a.tr("= 已拣选", "= Picked"),
									a.tr("补丁内容已在两侧分支存在（Cherry-Pick 等价）", "Patch-equivalent commit exists on both branches"),
									ui.Hex("#14B8A6"), ui.Hex("#14B8A6").Alpha(0.12), ui.Hex("#14B8A6").Alpha(0.32))
							}
						} else {
							if cmCopy.Incoming {
								drawCommitStatusPill(c, "st:"+cmCopy.SHA+":rem", a.tr("↓ 远程", "↓ Remote"),
									a.tr("远程更新提交，尚未拉取到当前分支", "Remote commit not yet pulled into current branch"),
									p.Accent, p.Accent.Alpha(0.15), p.Accent.Alpha(0.38))
							}
							if cmCopy.Outgoing {
								drawCommitStatusPill(c, "st:"+cmCopy.SHA+":loc", a.tr("↑ 待推送", "↑ Local"),
									a.tr("本地提交，尚未推送到远端", "Local commit not yet pushed to remote"),
									p.GitAdd, p.GitAdd.Alpha(0.14), p.GitAdd.Alpha(0.36))
							}
							if cmCopy.CherryPicked {
								drawCommitStatusPill(c, "st:"+cmCopy.SHA+":cp", a.tr("= 已拣选", "= Picked"),
									a.tr("补丁已通过 Cherry-Pick 合入当前分支", "Equivalent patch already cherry-picked into current branch"),
									ui.Hex("#14B8A6"), ui.Hex("#14B8A6").Alpha(0.12), ui.Hex("#14B8A6").Alpha(0.32))
							}
						}

						// 4. Combined IDEA-style Ref Decoration Pills (e.g. "origin & develop", HEAD, tags)
						decs := combineRefDecorations(cmCopy.Decorations)
						if len(decs) > 0 {
							ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
								limit := len(decs)
								if limit > 3 {
									limit = 3
								}
								for di, dec := range decs[:limit] {
									a.drawRefDecorationPill(c, p, fmt.Sprintf("dec:%s:%d", cmCopy.SHA, di), dec)
								}
								if len(decs) > limit {
									ui.Row(c).Height(18).Padding(0, 5).Center().Radius(4).Background(p.Hover).Children(func() {
										ui.Textf(c, "+%d", len(decs)-limit).FontSize(9.5).TextColor(p.TextDim)
									})
								}
							})
						}

						// 5. Right-aligned Author Initial Avatar + Author Name + Date
						authorCol := p.TextMuted
						dateCol := p.TextDim
						if dimRow {
							if explicitHighlight {
								authorCol = p.TextMuted.Alpha(0.56)
								dateCol = p.TextDim.Alpha(0.58)
							} else {
								authorCol = p.TextMuted.Alpha(0.68)
								dateCol = p.TextDim.Alpha(0.72)
							}
						}
						ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
							drawAuthorAvatar(c, p, cmCopy.Author, 16)
							ui.Text(c, cmCopy.Author).FontSize(11).TextColor(authorCol).Width(88).SingleLine().Ellipsis("…")
							ui.Row(c).Width(74).Justify(ui.End).Shrink(0).Children(func() {
								ui.Text(c, formatCommitRowDate(cmCopy.DateISO, cmCopy.TimeAgo)).
									FontSize(10.5).TextColor(dateCol).SingleLine()
							})
						})

						// 6. Fixed Rightmost Aligned Status Circle Column (✓ Merged | ! Unmerged | ↓ Remote | ↑ Outgoing)
						a.drawCommitStatusCircle(c, p, "stdot:"+cmCopy.FullSHA, cmCopy, curLabel, dimRow)
					})

					row.ContextMenu(func(m *ui.Menu) {
						sha := cmCopy.FullSHA
						short := cmCopy.SHA
						subj := cmCopy.Subject
						body := cmCopy.Body
						inHead := cmCopy.InHead
						headCommit := isHead
						firstParent := ""
						if len(cmCopy.Parents) > 0 {
							firstParent = cmCopy.Parents[0]
						}
						if m.Item(a.tr("查看此提交差异 (View Commit Diff)", "View Commit Diff")).Chosen() {
							a.openCommitDiffTab(sha, short, firstParent, subj)
						}
						if prNums := pr.ExtractPRNumbers(subj); len(prNums) > 0 {
							prNum := prNums[0]
							if m.Item(fmt.Sprintf(a.tr("打开关联 Pull Request (#%d)", "Open Pull Request (#%d)"), prNum)).Chosen() {
								a.openPRTab(prNum, nil)
							}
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
							a.runGitConflictAwareOp("Cherry-Pick "+short, func(ctx context.Context) error {
								return a.gitRepo.CherryPick(ctx, sha)
							})
						}
						if m.Item(a.tr("还原此提交 (Revert)", "Revert Commit")).Chosen() {
							a.runGitConflictAwareOp(a.tr("还原提交 ", "Revert ")+short, func(ctx context.Context) error {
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
						if headCommit {
							if m.Item(a.tr("撤销上次提交 (Undo Last Commit)", "Undo Last Commit")).Chosen() {
								a.undoLastCommitAction()
							}
						}
						isMerge := len(cm.Parents) > 1
						canReword := inHead && (headCommit || !isMerge)
						if m.Item(a.tr("修改提交说明 (Reword)...", "Reword Commit Message...")).Disabled(!canReword).Chosen() {
							a.openGitRewordModal(sha, short, subj, body)
						}
						if m.Item(a.tr("创建 Fixup 提交 (git commit --fixup)", "Create Fixup Commit (--fixup)")).Disabled(!inHead || len(a.gitStatus.Staged) == 0).Chosen() {
							repo := a.gitRepo
							a.runGitOp("Fixup "+short, func(ctx context.Context) error {
								return repo.FixupCommit(ctx, sha)
							})
						}
						autosquashBase := firstParent
						if strings.HasPrefix(subj, "fixup! ") || strings.HasPrefix(subj, "squash! ") {
							// Right-clicking a fixup!/squash! commit itself: resolve the target commit's parent
							// so the rebase range includes both the fixup commit and its target ancestor.
							wantSubj := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(subj, "fixup! "), "squash! "))
							autosquashBase = ""
							for _, cand := range a.gitCommits {
								if cand.FullSHA != sha && strings.TrimSpace(cand.Subject) == wantSubj {
									if len(cand.Parents) > 0 {
										autosquashBase = cand.Parents[0]
									} else {
										autosquashBase = "--root"
									}
									break
								}
							}
						} else if autosquashBase == "" {
							autosquashBase = "--root"
						}
						if m.Item(a.tr("自动压缩 Fixup (Autosquash Rebase)", "Autosquash Rebase")).Disabled(!inHead).Chosen() {
							repo := a.gitRepo
							baseRef := autosquashBase
							a.runGitConflictAwareOp("Autosquash", func(ctx context.Context) error {
								return repo.AutosquashRebase(ctx, baseRef)
							})
						}
						if m.Item(a.tr("丢弃此提交 (Drop Commit)...", "Drop Commit...")).Disabled(!inHead || isMerge).Danger().Chosen() {
							repo := a.gitRepo
							a.openGitConfirmModal(
								a.tr("丢弃提交", "Drop Commit"),
								fmt.Sprintf(a.tr("确定要从历史中丢弃提交 %s「%s」吗？该操作会重写此提交之后的历史（可通过 Reflog 恢复）。", "Drop commit %s \"%s\" from history? This rewrites subsequent commits (recoverable via Reflog)."), short, subj),
								a.tr("丢弃提交", "Drop Commit"),
								true,
								func() {
									a.runGitConflictAwareOp("Drop "+short, func(ctx context.Context) error {
										return repo.DropCommit(ctx, sha)
									})
								},
							)
						}
						if m.Item(a.tr("打开操作历史 (Reflog)...", "Open Reflog...")).Chosen() {
							a.openGitReflogModal()
						}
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

					if row.DoubleClicked() {
						uiSt.listHandle.Focus(c)
						a.selectGitCommit(cmCopy.SHA)
						firstParent := ""
						if len(cmCopy.Parents) > 0 {
							firstParent = cmCopy.Parents[0]
						}
						a.openCommitDiffTab(cmCopy.FullSHA, cmCopy.SHA, firstParent, cmCopy.Subject)
					} else if row.Clicked() {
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
	if uiSt.draggingDetail || c.WindowHidden() {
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

		// IntelliJ IDEA Commit Detail Layout:
		// TOP (Grow 1): Changed Files list immediately visible for 1-click Diff review.
		// BOTTOM (Compact Pinned Card): Subject, quick actions, Author/Date, Status & Containing Branches.
		firstParent := ""
		if len(selected.Parents) > 0 {
			firstParent = selected.Parents[0]
		}

		// 1. TOP: Changed Files Section (header + independently scrollable file list)
		ui.Row(c.Key("cm-files-hdr:"+selected.SHA)).Height(28).Shrink(0).FillWidth().Padding(0, 10).Gap(5).
			AlignItems(ui.Center).Background(p.GroupBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			ui.Text(c, a.tr("变更文件", "Changed Files")).FontSize(11).Bold().TextColor(p.TextMuted).SingleLine()
			ui.Row(c).Height(15).Padding(0, 5).Center().Radius(7.5).Background(p.Hover).Shrink(0).Children(func() {
				ui.Textf(c, "%d", len(a.gitSelectedFiles)).FontSize(9.5).Bold().TextColor(p.TextMuted).FontFeatures("tnum")
			})
			ui.Box(c).Grow(1)
			grpTip := a.tr("按目录分组显示变更文件（点击切换平铺列表）", "Group changed files by directory (click for flat list)")
			if !a.cfg.GitGroupByDir {
				grpTip = a.tr("按目录分组显示变更文件", "Group changed files by directory")
			}
			if wincIconBtn(c, p, "cm-group-dir", theme.IconFolder, 20, a.cfg.GitGroupByDir, false, grpTip) {
				a.cfg.GitGroupByDir = !a.cfg.GitGroupByDir
				a.persistSettings()
			}
			if len(a.gitSelectedFiles) > 0 {
				sha := selected.FullSHA
				short := selected.SHA
				subj := selected.Subject
				parent := firstParent
				if diffMicroTextBtn(c, p, "cm-all-diff:"+short, a.tr("全部差异", "All Diff"), false, a.tr("在 Diff 标签页中查看此提交的全部变更文件", "View all changed files of this commit")) {
					a.openCommitDiffTab(sha, short, parent, subj)
				}
			}
		})

		ui.Scroll(c.Key("cm-files-scroll")).Grow(1).MinHeight(0).FillWidth().Children(func() {
			ui.Column(c.Key("cm-files:"+selected.SHA)).Padding(5, 6, 6, 6).Gap(1).FillWidth().Children(func() {
				if len(a.gitSelectedFiles) == 0 {
					ui.Text(c, a.tr("此提交无文件变更", "No file changes in this commit")).
						FontSize(11).TextColor(p.TextDim).Padding(10, 6)
					return
				}
				renderCommitFileRow := func(f git.CommitFile, leftPad float32, hideDir bool) {
					base := filepath.Base(f.RelPath)
					dir := ""
					if !hideDir {
						dir = formatCompactParentDir(filepath.Dir(f.RelPath))
					}
					tip := f.RelPath
					if f.OldPath != "" && f.OldPath != f.RelPath {
						tip = f.OldPath + " → " + f.RelPath
					}
					r := ui.Row(c.Key("cfdet:"+selected.SHA+":"+f.RelPath)).Height(24).Padding(0, 6, 0, leftPad).Gap(5).
						AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
						Tooltip(tip).Transition(theme.HoverTransition())
					if a.activeDiffKey == "diff:commitfile:"+selected.FullSHA+":"+f.RelPath ||
						(a.activeDiffKey == previewDiffTabKey && a.isPreviewDiffShowing(selected.FullSHA, f.RelPath)) {
						r.Background(p.Accent.Alpha(0.16))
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
								ui.Textf(c, "+%d", f.Added).FontSize(10).Bold().TextColor(p.GitAdd).FontFeatures("tnum").SingleLine()
							}
							if f.Deleted > 0 {
								ui.Textf(c, "-%d", f.Deleted).FontSize(10).Bold().TextColor(p.GitDel).FontFeatures("tnum").SingleLine()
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
						if m.Item(a.tr("恢复此版本到工作区 (Get from Revision)", "Restore File from Revision")).Disabled(f.Status == "D").Chosen() {
							a.openGitConfirmModal(
								a.tr("恢复历史版本文件", "Restore File from Revision"),
								fmt.Sprintf(a.tr("确定要将 '%s' 恢复为提交 %s 的内容吗？工作区中该文件的未提交修改将被覆盖。", "Restore '%s' to its state at commit %s? Uncommitted changes in this file will be overwritten."), rel, short),
								a.tr("恢复文件", "Restore"),
								true,
								func() {
									if a.gitRepo == nil {
										return
									}
									a.runGitOp(a.tr("恢复文件 ", "Restore ")+filepath.Base(rel), func(ctx context.Context) error {
										return a.gitRepo.RestoreFileFromCommit(ctx, sha, rel)
									})
								},
							)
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
					if r.DoubleClicked() {
						a.openCommitFileDiffTabPinned(selected.FullSHA, selected.SHA, firstParent, selected.Subject, f.RelPath, f.OldPath)
					} else if r.Clicked() {
						a.openCommitFileDiffTab(selected.FullSHA, selected.SHA, firstParent, selected.Subject, f.RelPath, f.OldPath)
					}
				}
				if !a.cfg.GitGroupByDir {
					for _, cf := range a.gitSelectedFiles {
						renderCommitFileRow(cf, 6, false)
					}
					return
				}
				tree := buildCompactDirTree(a.gitSelectedFiles, func(f git.CommitFile) string { return f.RelPath }, false)
				var walkCommitFiles func(n *dirTreeNode[git.CommitFile], depth int)
				walkCommitFiles = func(n *dirTreeNode[git.CommitFile], depth int) {
					for _, d := range n.Dirs {
						dirNode := d
						dirKey := "_cm_files:" + selected.SHA + ":" + dirNode.FullPath
						open := !a.btCollapsed[dirKey]
						dRow := ui.Row(c.Key("cfdir:"+dirKey)).Height(23).Padding(0, 6, 0, float32(6+depth*12)).Gap(5).
							AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
							Tooltip(dirNode.FullPath).Transition(theme.HoverTransition())
						if dRow.Hovered() {
							dRow.Background(p.Hover)
						}
						dRow.Children(func() {
							chev := theme.IconChevR
							fIcon := theme.IconFolder
							if open {
								chev = theme.IconChevD
								fIcon = theme.IconFolderOpen
							}
							theme.DrawIcon(c, chev, 8.5, p.TextDim)
							theme.DrawIcon(c, fIcon, 12, p.TextMuted)
							ui.Text(c, dirNode.Name).FontSize(11).Bold().TextColor(p.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							ui.Textf(c, "%d", dirNode.Total).FontSize(9.5).TextColor(p.TextDim).FontFeatures("tnum").SingleLine()
						})
						if dRow.Clicked() {
							a.btCollapsed[dirKey] = open
						}
						if open {
							walkCommitFiles(dirNode, depth+1)
						}
					}
					for _, cf := range n.Items {
						renderCommitFileRow(cf, float32(6+depth*12), true)
					}
				}
				walkCommitFiles(tree, 0)
			})
		})

		// 2. BOTTOM: Compact IDEA-style Commit Metadata Card (scrollable if long message body)
		ui.Scroll(c.Key("cmdet-meta-scroll")).MaxHeight(158).Shrink(0).FillWidth().
			Background(p.GroupBg).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
			ui.Column(c.Key("cmdet:"+selected.SHA)).Padding(8, 10, 8, 10).Gap(5).FillWidth().Children(func() {
				// Subject + Compact Inline Action Buttons (Cherry-Pick / New Branch / More…)
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Start).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
						ui.Text(c, selected.Subject).FontSize(12).Bold().TextColor(p.Text)
						if prNums := pr.ExtractPRNumbers(selected.Subject); len(prNums) > 0 {
							ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Wrap().Children(func() {
								for _, num := range prNums {
									prNum := num
									pill := ui.Row(c.Key(fmt.Sprintf("det-pr:%s:%d", selected.SHA, prNum))).
										Height(18).Padding(0, 6).Gap(3).AlignItems(ui.Center).Radius(4).
										Background(p.Accent.Alpha(0.13)).BorderWidth(1).BorderColor(p.Accent.Alpha(0.28)).
										Cursor(ui.CursorPointer).Shrink(0).
										Tooltip(fmt.Sprintf(a.tr("打开关联 Pull Request #%d", "Open Pull Request #%d"), prNum)).
										Transition(theme.HoverTransition())
									if pill.Hovered() {
										pill.Background(p.Accent.Alpha(0.22))
									}
									pill.Children(func() {
										theme.DrawIcon(c, theme.IconPR, 10, p.Accent)
										ui.Textf(c, "#%d", prNum).FontSize(10).Bold().TextColor(p.Accent).FontFeatures("tnum").SingleLine()
									})
									if pill.Clicked() {
										a.openPRTab(prNum, nil)
									}
								}
							})
						}
						if selected.Body != "" {
							ui.Text(c, selected.Body).FontSize(11).TextColor(p.TextMuted)
						}
					})
					ui.Row(c).Gap(2).AlignItems(ui.Center).Shrink(0).Children(func() {
						sha := selected.FullSHA
						short := selected.SHA
						subj := selected.Subject
						body := selected.Body
						if wincIconBtn(c, p, "cm-cp:"+short, theme.IconGit, 20, false, false, "Cherry-Pick "+short) {
							a.runGitConflictAwareOp("Cherry-Pick "+short, func(ctx context.Context) error {
								return a.gitRepo.CherryPick(ctx, sha)
							})
						}
						if wincIconBtn(c, p, "cm-br:"+short, theme.IconPlus, 20, false, false, a.tr("在此提交新建分支", "New Branch Here")) {
							a.openNewBranchForm(false)
							a.newBranchBase = short
						}
						moreBtn := ui.Row(c.Key("cm-more:" + short)).Width(20).Height(20).Center().Radius(4).
							Cursor(ui.CursorPointer).Tooltip(a.tr("更多提交操作", "More Commit Actions")).
							Transition(theme.HoverTransition())
						if moreBtn.Hovered() {
							moreBtn.Background(p.Hover)
						}
						moreBtn.Children(func() {
							ui.Text(c, "⋯").FontSize(12).Bold().TextColor(p.TextMuted)
						})
						moreBtn.Menu(func(m *ui.Menu) {
							if m.Item("Cherry-Pick").Chosen() {
								a.runGitConflictAwareOp("Cherry-Pick "+short, func(ctx context.Context) error {
									return a.gitRepo.CherryPick(ctx, sha)
								})
							}
							if m.Item(a.tr("在此提交新建分支...", "Create Branch Here...")).Chosen() {
								a.openNewBranchForm(false)
								a.newBranchBase = short
							}
							if m.Item(a.tr("在此提交新建标签...", "Create Tag Here...")).Chosen() {
								uiSt.tagOpen = true
								uiSt.tagName = ""
								uiSt.tagRef = short
								uiSt.tagMsg = ""
							}
							if selected.InHead {
								if m.Item(a.tr("修改提交说明 (Reword)...", "Reword Commit...")).Chosen() {
									a.openGitRewordModal(sha, short, subj, body)
								}
							}
							m.Separator()
							if m.Item(a.tr("复制完整提交号", "Copy Full SHA")).Chosen() {
								c.WriteClipboard(sha)
								a.notifyToast(a.tr("已复制提交号", "SHA Copied"), sha, "info")
							}
							if m.Item(a.tr("复制提交说明", "Copy Commit Message")).Chosen() {
								c.WriteClipboard(subj)
								a.notifyToast(a.tr("已复制提交说明", "Message Copied"), subj, "info")
							}
						})
					})
				})

				// Single-line Author · Date + Compact Status Pill
				ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
					drawAuthorAvatar(c, p, selected.Author, 15)
					authorTip := selected.Author
					if selected.AuthorEmail != "" {
						authorTip += " <" + selected.AuthorEmail + ">"
					}
					ui.Text(c, selected.Author).FontSize(11).Bold().TextColor(p.TextMuted).
						Tooltip(authorTip).SingleLine().Ellipsis("…")
					ui.Text(c, "·").FontSize(10.5).TextColor(p.TextDim)
					ui.Text(c, formatCommitDetailDate(selected.DateISO, selected.TimeAgo)).
						FontSize(10.5).TextColor(p.TextDim).FontFeatures("tnum").Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					if selected.InHead {
						drawCommitStatusPill(c, "det-st-head:"+selected.SHA,
							a.tr("✓ 已合入", "✓ Merged"),
							a.tr("此提交已包含在当前 HEAD 历史中", "Commit is reachable from current HEAD"),
							p.GitAdd, p.GitAdd.Alpha(0.13), p.GitAdd.Alpha(0.30))
					} else if selected.CherryPicked || selected.CherryState == "=" {
						drawCommitStatusPill(c, "det-st-cp:"+selected.SHA,
							a.tr("✓ 已拣选", "✓ Picked"),
							a.tr("等价补丁已通过 Cherry-Pick 合入当前分支", "Equivalent patch is already cherry-picked into current branch"),
							ui.Hex("#14B8A6"), ui.Hex("#14B8A6").Alpha(0.14), ui.Hex("#14B8A6").Alpha(0.32))
					} else {
						drawCommitStatusPill(c, "det-st-unm:"+selected.SHA,
							a.tr("! 未合入", "! Unmerged"),
							a.tr("此提交尚未合入当前分支", "Commit is not merged into current branch"),
							p.Error, p.Error.Alpha(0.13), p.Error.Alpha(0.32))
					}
					if selected.Outgoing {
						drawCommitStatusPill(c, "det-st-out:"+selected.SHA, "↑",
							a.tr("本地提交，尚未推送到远端", "Local commit not yet pushed to remote"),
							p.GitAdd, p.GitAdd.Alpha(0.14), p.GitAdd.Alpha(0.36))
					}
					if selected.Incoming {
						drawCommitStatusPill(c, "det-st-in:"+selected.SHA, "↓",
							a.tr("远程更新提交，尚未拉取到当前分支", "Incoming remote commit not yet pulled"),
							p.Accent, p.Accent.Alpha(0.15), p.Accent.Alpha(0.38))
					}
				})

				// Compact SHA + Parents + Refs + In Branches row
				shaLinkChip := func(key, label, tip string, onClick func()) {
					chip := ui.Row(c.Key(key)).Height(17).Padding(0, 4).Center().Radius(3.5).
						Cursor(ui.CursorPointer).Label(tip).Transition(theme.HoverTransition())
					if chip.Hovered() {
						chip.Background(p.Accent.Alpha(0.14))
					}
					chip.Children(func() {
						ui.Text(c, label).FontSize(10.5).Bold().TextColor(p.Accent).FontFeatures("tnum").SingleLine()
					})
					if chip.Clicked() {
						onClick()
					}
				}
				ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Wrap().Children(func() {
					fullSHA := selected.FullSHA
					shaLinkChip("det-sha:"+selected.SHA, selected.SHA, a.tr("复制完整提交号", "Copy Full SHA"), func() {
						c.WriteClipboard(fullSHA)
						a.statusMsg = a.tr("已复制 ", "Copied ") + fullSHA
						a.notifyToast(a.tr("已复制提交号", "SHA Copied"), fullSHA, "info")
					})
					if len(selected.Parents) > 0 {
						ui.Text(c, "←").FontSize(10).TextColor(p.TextDim).SingleLine()
						for pi, pSHA := range selected.Parents {
							parent := pSHA
							shaLinkChip(fmt.Sprintf("det-par:%s:%d", selected.SHA, pi), shortCommitHash(parent),
								a.tr("跳转到父提交 ", "Jump to parent ")+shortCommitHash(parent), func() {
									a.selectGitCommitByHash(parent)
								})
						}
					}
					if len(selected.Children) > 0 {
						ui.Text(c, "→").FontSize(10).TextColor(p.TextDim).SingleLine()
						for ci, cSHA := range selected.Children {
							child := cSHA
							shaLinkChip(fmt.Sprintf("det-ch:%s:%d", selected.SHA, ci), shortCommitHash(child),
								a.tr("跳转到子提交 ", "Jump to child ")+shortCommitHash(child), func() {
									a.selectGitCommitByHash(child)
								})
						}
					}
					for di, dec := range selected.Decorations {
						a.drawRefDecorationPill(c, p, fmt.Sprintf("detdec:%s:%d", selected.SHA, di), dec)
					}
				})

				if len(a.gitSelectedBranches) > 0 {
					ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Wrap().Children(func() {
						ui.Text(c, a.tr("包含于分支", "In Branches")).FontSize(10).TextColor(p.TextDim).SingleLine()
						limit := len(a.gitSelectedBranches)
						if limit > 4 {
							limit = 4
						}
						for bi, brName := range a.gitSelectedBranches[:limit] {
							br := brName
							isCurBr := a.gitStatus.Branch != "" && br == a.gitStatus.Branch
							brPill := ui.Row(c.Key(fmt.Sprintf("det-inbr:%s:%d", selected.SHA, bi))).
								Height(17).Padding(0, 5).Center().Radius(3.5).Cursor(ui.CursorPointer).Shrink(0).
								Tooltip(fmt.Sprintf(a.tr("点击在 Git Log 中筛选分支 '%s'", "Filter Git Log by '%s'"), br)).
								Transition(theme.HoverTransition())
							if isCurBr {
								brPill.Background(p.Accent.Alpha(0.16)).BorderWidth(1).BorderColor(p.Accent.Alpha(0.40))
								if brPill.Hovered() {
									brPill.Background(p.Accent.Alpha(0.24))
								}
							} else {
								brPill.Background(p.Hover).BorderWidth(1).BorderColor(p.Border)
								if brPill.Hovered() {
									brPill.Background(p.CurrentFile)
								}
							}
							brPill.Children(func() {
								txt := ui.Text(c, br).FontSize(9.5).MaxWidth(112).SingleLine().Ellipsis("…")
								if isCurBr {
									txt.Bold().TextColor(p.Accent)
								} else {
									txt.TextColor(p.TextMuted)
								}
							})
							if brPill.Clicked() {
								a.gitCompareTarget = ""
								a.gitCompareSide = ""
								a.gitCompareResult = nil
								a.gitLogIncludeUpstream = false
								a.gitBranchFilter = br
								a.refreshGitLogOnly()
							}
						}
						if len(a.gitSelectedBranches) > limit {
							ui.Row(c.Key("det-inbr-more:"+selected.SHA)).Height(17).Padding(0, 5).Center().Radius(3.5).
								Background(p.Hover).BorderWidth(1).BorderColor(p.Border).Shrink(0).
								Tooltip(strings.Join(a.gitSelectedBranches, "\n")).Children(func() {
								ui.Textf(c, "+%d", len(a.gitSelectedBranches)-limit).FontSize(9.5).Bold().TextColor(p.TextDim).SingleLine()
							})
						}
					})
				}
			})
		})

		// Subtle bottom keyboard hint bar matching Winc's detail footer
		ui.Row(c.Key("gitlog-detail-hints")).Height(26).Padding(0, 10).Gap(6).
			AlignItems(ui.Center).Background(p.GroupBg).Clip().
			BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
			keycap := func(keys, desc string) {
				ui.Row(c).Gap(3).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Row(c).Height(16).Padding(0, 4).Center().Radius(3.5).
						Background(p.Hover).BorderWidth(1).BorderColor(p.Border).Children(func() {
						ui.Text(c, keys).FontSize(9).Bold().TextColor(p.TextMuted).SingleLine()
					})
					ui.Text(c, desc).FontSize(9.5).TextColor(p.TextDim).SingleLine()
				})
			}
			keycap("↑/↓", a.tr("导航", "Nav"))
			keycap("Enter", a.tr("差异", "Diff"))
			ui.Text(c, a.tr("f 获取 · p 拉取 · P 推送 · r 历史", "f Fetch · p Pull · P Push · r Reflog")).
				FontSize(9.5).TextColor(p.TextDim).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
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
		if key == "_fav" {
			theme.DrawIcon(c, theme.IconStarFill, 9.5, p.Warning)
		}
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
		dirTip := d.FullPath
		if d.TotalBehind > 0 || d.TotalAhead > 0 {
			var parts []string
			if !open && d.HasFavorite {
				theme.DrawIcon(c, theme.IconStarFill, 8.5, p.Warning)
			}
			if d.TotalBehind > 0 {
				parts = append(parts, fmt.Sprintf(a.tr("待拉取 ↓%d", "Behind ↓%d"), d.TotalBehind))
			}
			if d.TotalAhead > 0 {
				parts = append(parts, fmt.Sprintf(a.tr("待推送 ↑%d", "Ahead ↑%d"), d.TotalAhead))
			}
			dirTip += "\n" + strings.Join(parts, " · ")
		}
		row := ui.Row(c.Key("btd:"+key)).Height(23).Padding(0, 6, 0, pad).Gap(4).
			AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
			Tooltip(dirTip).Transition(theme.HoverTransition())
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
			if !open && d.HasFavorite {
				theme.DrawIcon(c, theme.IconStarFill, 8.5, p.Warning)
			}
			if d.TotalBehind > 0 {
				col := p.Accent
				if open {
					col = p.Accent.Alpha(0.65)
				}
				ui.Textf(c, "↓%d", d.TotalBehind).FontSize(9.5).Bold().TextColor(col).FontFeatures("tnum").Shrink(0).SingleLine()
			}
			if d.TotalAhead > 0 {
				col := p.GitAdd
				if open {
					col = p.GitAdd.Alpha(0.65)
				}
				ui.Textf(c, "↑%d", d.TotalAhead).FontSize(9.5).Bold().TextColor(col).FontFeatures("tnum").Shrink(0).SingleLine()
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
		isCur := allowCheckout && lf.Full == a.gitStatus.Branch
		info, hasInfo := infoByName[lf.Full]
		if !hasInfo {
			info = git.BranchInfo{
				Name:     lf.Full,
				Current:  isCur,
				Remote:   !allowCheckout,
				Favorite: a.isFavoriteBranch(lf.Full, !allowCheckout),
			}
		}
		a.renderBranchTreeLeafRow(c, p, info, lf.Leaf, scope, depth, sortMode, allowCheckout)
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

func (a *App) renderBranchTreeLeafRow(
	c *ui.Context,
	p theme.Palette,
	info git.BranchInfo,
	displayLabel string,
	scope string,
	depth int,
	sortMode git.BranchSortMode,
	allowCheckout bool,
) {
	pad := float32(6 + depth*12)
	isCur := allowCheckout && (info.Current || info.Name == a.gitStatus.Branch)
	isSel := strings.TrimSpace(a.gitCompareTarget) == "" && a.gitBranchFilter == info.Name
	curRoot := ""
	if a.gitRepo != nil {
		curRoot = a.gitRepo.Root()
	}
	inOtherWT := allowCheckout && info.WorktreePath != "" && curRoot != "" && !git.SamePath(info.WorktreePath, curRoot)

	var tipLines []string
	tipLines = append(tipLines, info.Name)
	if info.Favorite {
		tipLines = append(tipLines, a.tr("★ 已收藏分支", "★ Favorite branch"))
	}
	if allowCheckout && strings.TrimSpace(info.Upstream) != "" {
		if info.UpstreamGone {
			tipLines = append(tipLines, fmt.Sprintf(a.tr("上游: %s — 远程上游已删除 (gone)", "Upstream: %s — upstream gone"), info.Upstream))
		} else {
			var ab []string
			if info.Ahead > 0 {
				ab = append(ab, fmt.Sprintf("↑%d", info.Ahead))
			}
			if info.Behind > 0 {
				ab = append(ab, fmt.Sprintf("↓%d", info.Behind))
			}
			if len(ab) > 0 {
				tipLines = append(tipLines, fmt.Sprintf(a.tr("上游: %s (%s)", "Upstream: %s (%s)"), info.Upstream, strings.Join(ab, " ")))
			} else {
				tipLines = append(tipLines, fmt.Sprintf(a.tr("上游: %s (已同步)", "Upstream: %s (up to date)"), info.Upstream))
			}
		}
	}
	if !isCur {
		if info.MergedIntoHead {
			tipLines = append(tipLines, a.tr("✓ 已完全合入当前分支", "✓ Fully merged into current branch"))
		} else {
			tipLines = append(tipLines, a.tr("○ 包含未合入当前分支的提交", "○ Has commits not yet merged into current branch"))
		}
	}
	if inOtherWT {
		tipLines = append(tipLines, a.tr("已在其他工作树检出: ", "Checked out in worktree: ")+info.WorktreePath)
	}

	rowKey := "btl:" + scope + ":" + info.Name
	if scope == "fav" && info.Remote {
		rowKey = "btl:fav:r:" + info.Name
	}
	row := ui.Row(c.Key(rowKey)).Height(23).Padding(0, 6, 0, pad).Gap(4).
		AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
		Tooltip(strings.Join(tipLines, "\n")).Transition(theme.HoverTransition())
	hovered := row.Hovered()
	if isSel {
		row.Background(p.Accent.Alpha(0.16))
	} else if hovered {
		row.Background(p.Hover)
	}
	var coClicked bool
	var starClicked bool
	row.Children(func() {
		if a.renderBranchStarButton(c, p, "btstar:"+rowKey, info, hovered || isSel, 9.5) {
			starClicked = true
		}
		if isCur {
			theme.DrawIcon(c, theme.IconCheck, 10, p.Accent)
		} else if !allowCheckout {
			theme.DrawIcon(c, theme.IconGlobe, 10, p.TextDim)
		} else if inOtherWT {
			theme.DrawIcon(c, theme.IconFolder, 10, p.AIViolet)
		} else {
			theme.DrawIcon(c, theme.IconGit, 10, p.TextDim)
		}
		txt := ui.Text(c, displayLabel).FontSize(11.5).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		if isCur || isSel {
			txt.Bold().TextColor(p.Text)
		} else {
			txt.TextColor(p.TextMuted)
		}
		if allowCheckout && !isCur && hovered {
			if inOtherWT {
				swBtn := ui.Row(c.Key("btsw:"+rowKey)).Height(17).Padding(0, 6).Center().
					Radius(4).Background(p.AIViolet.Alpha(0.16)).BorderWidth(1).BorderColor(p.AIViolet.Alpha(0.38)).
					Cursor(ui.CursorPointer).Shrink(0).Transition(theme.HoverTransition()).
					Tooltip(a.tr("在新窗口打开此分支所在工作树: ", "Open worktree in new window: ") + info.WorktreePath)
				if swBtn.Hovered() {
					swBtn.Background(p.AIViolet.Alpha(0.26))
				}
				swBtn.Children(func() {
					ui.Text(c, a.tr("打开", "Open")).FontSize(10).Bold().TextColor(p.AIViolet).SingleLine()
				})
				if swBtn.Clicked() {
					coClicked = true
					a.openWorkspaceInNewWindow(info.WorktreePath)
				}
			} else {
				coBtn := ui.Row(c.Key("btco:"+rowKey)).Height(17).Padding(0, 6).Center().
					Radius(4).Background(p.Hover).Cursor(ui.CursorPointer).Shrink(0).Transition(theme.HoverTransition())
				if coBtn.Hovered() {
					coBtn.Background(p.CurrentFile)
				}
				coBtn.Children(func() {
					ui.Text(c, a.tr("切换", "Checkout")).FontSize(10).TextColor(p.Text).SingleLine()
				})
				if coBtn.Clicked() {
					coClicked = true
					target := info.Name
					a.expandBranchPrefixFolders(target)
					a.runGitOp(a.tr("切换分支 ", "Checkout ")+target, func(ctx context.Context) error {
						return a.gitRepo.Checkout(ctx, target)
					})
				}
			}
		} else {
			if allowCheckout {
				if inOtherWT {
					ui.Row(c).Height(15).Padding(0, 4).Center().Radius(3.5).
						Background(p.AIViolet.Alpha(0.16)).Shrink(0).Children(func() {
						ui.Text(c, "WT").FontSize(8.5).Bold().TextColor(p.AIViolet).SingleLine()
					})
				}
				if info.Behind > 0 {
					ui.Textf(c, "↓%d", info.Behind).FontSize(9.5).Bold().TextColor(p.Accent).FontFeatures("tnum").Shrink(0).SingleLine()
				}
				if info.Ahead > 0 {
					ui.Textf(c, "↑%d", info.Ahead).FontSize(9.5).Bold().TextColor(p.GitAdd).FontFeatures("tnum").Shrink(0).SingleLine()
				}
			}
			if info.Behind == 0 && info.Ahead == 0 && !inOtherWT && sortMode == git.BranchSortRecent && info.TimeAgo != "" {
				ui.Text(c, info.TimeAgo).FontSize(9.5).TextColor(p.TextDim).Shrink(0).SingleLine()
			}
		}
	})
	row.ContextMenu(func(m *ui.Menu) {
		a.branchContextMenu(c, m, info, false)
	})
	if row.Clicked() && !coClicked && !starClicked {
		a.gitCompareTarget = ""
		a.gitCompareSide = ""
		a.gitCompareResult = nil
		a.gitLogIncludeUpstream = false
		a.gitBranchFilter = info.Name
		a.refreshGitLogOnly()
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
