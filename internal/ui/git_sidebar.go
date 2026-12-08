package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/plugins/loading"
	"github.com/egoist/mygo/ui"

	"gode/internal/ai"
	"gode/internal/git"
	"gode/internal/keymap"
	"gode/internal/theme"
)

// refreshGit asynchronously updates Git status, branches, worktrees, numstat,
// distinct authors, and filtered commit log off the UI thread and publishes via Window.Update.
func (a *App) refreshGit() {
	if a.gitRepo == nil {
		return
	}
	repo := a.gitRepo
	activeRoot := filepath.Clean(a.activeGitRootDir())
	roots := a.eng.WorkspaceRoots()
	filter := git.LogFilter{
		Query:  a.gitLogQuery,
		Branch: a.gitBranchFilter,
		Author: a.gitLogAuthorFilter,
		Since:  a.gitLogDateFilter,
		Path:   a.gitLogPathFilter,
		Limit:  120,
	}
	curSelSHA := a.gitSelectedSHA

	type gitSnapshot struct {
		status      git.StatusSnapshot
		byRoot      map[string]git.StatusSnapshot
		local       []git.BranchInfo
		remote      []git.BranchInfo
		tags        []string
		worktrees   []git.WorktreeInfo
		commits     []git.Commit
		numStaged   map[string]git.LineStat
		numUnstaged map[string]git.LineStat
		authors     []string
	}

	run := func() gitSnapshot {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		st := repo.Status(ctx)
		byRoot := make(map[string]git.StatusSnapshot, len(roots))
		byRoot[activeRoot] = st
		if len(roots) > 1 {
			for _, r := range roots {
				cleanDir := filepath.Clean(r.Dir)
				if cleanDir == activeRoot {
					continue
				}
				byRoot[cleanDir] = git.NewRepo(cleanDir).Status(ctx)
			}
		}
		if !st.IsRepo {
			return gitSnapshot{
				status:      st,
				byRoot:      byRoot,
				numStaged:   map[string]git.LineStat{},
				numUnstaged: map[string]git.LineStat{},
			}
		}
		local, remote, tags, wts := repo.Branches(ctx)
		commits := repo.LogFiltered(ctx, filter)
		numStaged, numUnstaged, _ := repo.NumStat(ctx)
		if numStaged == nil {
			numStaged = map[string]git.LineStat{}
		}
		if numUnstaged == nil {
			numUnstaged = map[string]git.LineStat{}
		}
		authors, _ := repo.DistinctAuthors(ctx, 50)
		return gitSnapshot{
			status:      st,
			byRoot:      byRoot,
			local:       local,
			remote:      remote,
			tags:        tags,
			worktrees:   wts,
			commits:     commits,
			numStaged:   numStaged,
			numUnstaged: numUnstaged,
			authors:     authors,
		}
	}

	resolveSelected := func(commits []git.Commit, current string) string {
		if len(commits) == 0 {
			return ""
		}
		if current != "" {
			for _, cm := range commits {
				if cm.SHA == current || cm.FullSHA == current {
					return cm.SHA
				}
			}
		}
		return commits[0].SHA
	}

	if a.win == nil {
		snap := run()
		a.gitStatus = snap.status
		a.gitStatusByRoot = snap.byRoot
		a.gitLocalBranches = snap.local
		a.gitRemoteBranches = snap.remote
		a.gitTags = snap.tags
		a.gitWorktrees = snap.worktrees
		a.gitCommits = snap.commits
		a.gitNumStatStaged = snap.numStaged
		a.gitNumStatUnstaged = snap.numUnstaged
		a.gitLogAuthors = snap.authors
		selSHA := resolveSelected(snap.commits, curSelSHA)
		a.gitSelectedSHA = selSHA
		if selSHA != "" {
			a.gitSelectedFiles = repo.CommitFiles(context.Background(), selSHA)
		} else {
			a.gitSelectedFiles = nil
		}
		invalidateTreeModTimeCache()
		return
	}

	win := a.win
	go func() {
		snap := run()
		selSHA := resolveSelected(snap.commits, curSelSHA)
		var selFiles []git.CommitFile
		if selSHA != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			selFiles = repo.CommitFiles(ctx, selSHA)
		}
		win.Update(func() {
			if a.gitRepo != repo {
				return
			}
			a.gitStatus = snap.status
			a.gitStatusByRoot = snap.byRoot
			a.gitLocalBranches = snap.local
			a.gitRemoteBranches = snap.remote
			a.gitTags = snap.tags
			a.gitWorktrees = snap.worktrees
			a.gitCommits = snap.commits
			a.gitNumStatStaged = snap.numStaged
			a.gitNumStatUnstaged = snap.numUnstaged
			a.gitLogAuthors = snap.authors
			a.gitSelectedSHA = selSHA
			a.gitSelectedFiles = selFiles
			invalidateTreeModTimeCache()
		})
	}()
}

type gitOpEntry struct {
	id        uint64
	label     string
	startedAt time.Time
}

type gitOpTracker struct {
	nextID uint64
	ops    []gitOpEntry
}

var (
	gitOpMu       sync.Mutex
	gitOpTrackers = map[*App]*gitOpTracker{}
)

func (a *App) beginGitOp(label string) uint64 {
	gitOpMu.Lock()
	defer gitOpMu.Unlock()
	tr, ok := gitOpTrackers[a]
	if !ok {
		tr = &gitOpTracker{}
		gitOpTrackers[a] = tr
	}
	tr.nextID++
	tr.ops = append(tr.ops, gitOpEntry{
		id:        tr.nextID,
		label:     label,
		startedAt: time.Now(),
	})
	return tr.nextID
}

func (a *App) endGitOp(id uint64) time.Duration {
	gitOpMu.Lock()
	defer gitOpMu.Unlock()
	tr := gitOpTrackers[a]
	if tr == nil {
		return 0
	}
	for i, op := range tr.ops {
		if op.id == id {
			d := time.Since(op.startedAt)
			tr.ops = append(tr.ops[:i], tr.ops[i+1:]...)
			return d
		}
	}
	return 0
}

func (a *App) activeGitOps() []gitOpEntry {
	gitOpMu.Lock()
	defer gitOpMu.Unlock()
	tr := gitOpTrackers[a]
	if tr == nil || len(tr.ops) == 0 {
		return nil
	}
	out := make([]gitOpEntry, len(tr.ops))
	copy(out, tr.ops)
	return out
}

func (a *App) formatGitOpElapsed(d time.Duration) string {
	if d < time.Millisecond {
		return a.tr("操作已完成", "Operation completed")
	}
	if d < time.Second {
		return fmt.Sprintf(a.tr("耗时 %dms", "Completed in %dms"), d.Milliseconds())
	}
	return fmt.Sprintf(a.tr("耗时 %.1fs", "Completed in %.1fs"), d.Seconds())
}

// runGitOp executes a mutating git action off the UI thread, tracks live
// progress for the status bar & Git sidebar spinner, emits a completion/error
// toast, and refreshes Git state.
func (a *App) runGitOp(label string, fn func(ctx context.Context) error) {
	if a.gitRepo == nil {
		return
	}
	opID := a.beginGitOp(label)
	a.statusMsg = label + "..."
	execFn := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		return fn(ctx)
	}
	if a.win == nil {
		err := execFn()
		elapsed := a.endGitOp(opID)
		if err != nil {
			a.statusMsg = label + a.tr("失败: ", " failed: ") + err.Error()
			a.notifyToast(label+a.tr(" 失败", " Failed"), err.Error(), "error")
		} else {
			a.statusMsg = label + a.tr("完成", " done")
			a.notifyToast(label+a.tr(" 完成", " Complete"), a.formatGitOpElapsed(elapsed), "success")
		}
		a.refreshGit()
		return
	}
	win := a.win
	go func() {
		err := execFn()
		win.Update(func() {
			elapsed := a.endGitOp(opID)
			if err != nil {
				a.statusMsg = label + a.tr("失败: ", " failed: ") + err.Error()
				a.notifyToast(label+a.tr(" 失败", " Failed"), err.Error(), "error")
			} else {
				a.statusMsg = label + a.tr("完成", " done")
				a.notifyToast(label+a.tr(" 完成", " Complete"), a.formatGitOpElapsed(elapsed), "success")
			}
			a.refreshFiles()
			a.refreshGit()
			if dt := a.activeDiffTab(); dt != nil {
				a.loadGitDiffIntoTab(dt)
			} else if a.page == 1 && a.gitDiffRelPath != "" {
				a.loadGitDiff(a.gitDiffRelPath, a.gitDiffStaged)
			}
		})
	}()
}

// gitOpProgressBanner renders a slim live progress strip inside the Git sidebar
// whenever one or more Git operations are in flight.
func (a *App) gitOpProgressBanner(c *ui.Context, p theme.Palette) {
	ops := a.activeGitOps()
	if len(ops) == 0 {
		return
	}
	latest := ops[len(ops)-1]
	label := latest.label + "..."
	if len(ops) > 1 {
		label = fmt.Sprintf("%s... (+%d)", latest.label, len(ops)-1)
	}
	ui.Column(c.Key("git-op-banner")).FillWidth().Shrink(0).Background(p.Accent.Alpha(0.08)).
		BorderWidth(0, 0, 1, 0).BorderColor(p.Accent.Alpha(0.25)).Children(func() {
		ui.Row(c).Height(26).Padding(0, 10).Gap(6).AlignItems(ui.Center).FillWidth().Children(func() {
			wincSpinner(c, 11, p.Accent)
			ui.Text(c, label).FontSize(11).Bold().TextColor(p.Accent).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		})
		ui.Box(c).Height(2).FillWidth().Background(p.Accent.Alpha(0.55))
	})
}

type gitAutoFetchState struct {
	gen     uint64
	timer   *time.Timer
	cancel  context.CancelFunc
	running bool
	stopped bool
}

var (
	gitAutoFetchMu     sync.Mutex
	gitAutoFetchStates = map[*App]*gitAutoFetchState{}
)

// scheduleGitAutoFetch cancels any prior timer or in-flight background fetch
// (e.g. after switching project/repo or changing settings) and arms a fresh
// silent `git fetch --all --prune` cycle according to cfg.
func (a *App) scheduleGitAutoFetch() {
	enabled := a.cfg.ModuleEnabled("git") && a.cfg.GitAutoFetch
	interval := time.Duration(a.cfg.EffectiveGitAutoFetchIntervalSec()) * time.Second
	win := a.win

	var prevCancel context.CancelFunc
	gitAutoFetchMu.Lock()
	st, ok := gitAutoFetchStates[a]
	if !ok {
		if !enabled || win == nil {
			gitAutoFetchMu.Unlock()
			return
		}
		st = &gitAutoFetchState{}
		gitAutoFetchStates[a] = st
	}
	st.gen++
	myGen := st.gen
	if st.timer != nil {
		st.timer.Stop()
		st.timer = nil
	}
	if st.cancel != nil {
		prevCancel = st.cancel
		st.cancel = nil
	}
	st.running = false
	if !enabled || win == nil {
		gitAutoFetchMu.Unlock()
		if prevCancel != nil {
			prevCancel()
		}
		return
	}
	st.stopped = false
	st.timer = time.AfterFunc(interval, func() {
		a.triggerSilentAutoFetch(myGen)
	})
	gitAutoFetchMu.Unlock()
	if prevCancel != nil {
		prevCancel()
	}
}

// stopGitAutoFetch cancels any pending timer and in-flight background fetch on window close.
func (a *App) stopGitAutoFetch() {
	var prevCancel context.CancelFunc
	gitAutoFetchMu.Lock()
	if st, ok := gitAutoFetchStates[a]; ok {
		st.stopped = true
		st.gen++
		if st.timer != nil {
			st.timer.Stop()
			st.timer = nil
		}
		if st.cancel != nil {
			prevCancel = st.cancel
			st.cancel = nil
		}
		delete(gitAutoFetchStates, a)
	}
	gitAutoFetchMu.Unlock()
	if prevCancel != nil {
		prevCancel()
	}
}

func (a *App) triggerSilentAutoFetch(expectedGen uint64) {
	win := a.win
	if win == nil {
		return
	}
	win.Update(func() {
		if a.win == nil || !a.cfg.ModuleEnabled("git") || !a.cfg.GitAutoFetch {
			return
		}
		gitAutoFetchMu.Lock()
		st := gitAutoFetchStates[a]
		if st == nil || st.stopped || st.gen != expectedGen || st.running {
			gitAutoFetchMu.Unlock()
			return
		}
		repo := a.gitRepo
		if repo == nil || !a.gitStatus.IsRepo || len(a.activeGitOps()) > 0 || a.gitStatus.OpState.InProgress() {
			gitAutoFetchMu.Unlock()
			a.scheduleGitAutoFetch()
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		st.running = true
		st.cancel = cancel
		gitAutoFetchMu.Unlock()

		w := a.win
		go func() {
			// Offline errors or repos without remotes are ignored silently:
			// no Toast, no statusMsg noise, and no stderr/log output.
			fetched, err := repo.FetchNonInteractive(ctx)
			cancel()

			gitAutoFetchMu.Lock()
			stale := true
			if cur := gitAutoFetchStates[a]; cur != nil && !cur.stopped && cur.gen == expectedGen {
				cur.running = false
				cur.cancel = nil
				stale = false
			}
			gitAutoFetchMu.Unlock()

			if stale || w == nil {
				return
			}
			w.Update(func() {
				if fetched && err == nil && a.gitRepo == repo {
					a.refreshGit()
				}
				a.scheduleGitAutoFetch()
			})
		}()
	})
}

// runSilentAutoFetchOnce executes one silent background fetch synchronously
// (no Toast, no progress spinner, skips repos with no remote, silences offline errors).
func (a *App) runSilentAutoFetchOnce() (bool, error) {
	if !a.cfg.ModuleEnabled("git") || !a.cfg.GitAutoFetch || a.gitRepo == nil {
		return false, nil
	}
	if len(a.activeGitOps()) > 0 || a.gitStatus.OpState.InProgress() {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	fetched, err := a.gitRepo.FetchNonInteractive(ctx)
	if fetched && err == nil {
		a.refreshGit()
	}
	return fetched, err
}

// wincMicroCheckbox draws a crisp Winc-style 14x14 rounded checkbox without heavy OS chrome.
func wincMicroCheckbox(c *ui.Context, p theme.Palette, key string, checked bool, tip string) bool {
	box := ui.Box(c.Key(key)).Width(14).Height(14).Shrink(0).Radius(3.5).
		Cursor(ui.CursorPointer).Transition(theme.HoverTransition())
	if tip != "" {
		box.Label(tip)
	}
	hovered := box.Hovered()
	borderCol := p.TextDim.Alpha(0.75)
	if hovered {
		borderCol = p.TextMuted
	}
	fillCol := ui.Transparent
	if checked {
		fillCol = p.AccentFill
		if hovered {
			fillCol = p.Accent
		}
		borderCol = fillCol
	}
	onAccent := p.OnAccent
	box.Draw(func(pt *ui.Painter, r ui.Rect) {
		if checked {
			pt.Fill(r, fillCol, 3.5)
			chk := &ui.Path{}
			chk.Cap(ui.RoundCap)
			chk.MoveTo(r.X+3.2, r.Y+7.2)
			chk.LineTo(r.X+5.9, r.Y+10.0)
			chk.LineTo(r.X+10.9, r.Y+4.3)
			pt.StrokePath(chk, 1.65, onAccent)
		} else {
			if hovered {
				pt.Fill(r, p.Hover, 3.5)
			}
			pt.Stroke(r, borderCol, 3.5, 1.2)
		}
	})
	return box.Clicked()
}

func sumSectionNumStat(files []git.FileStatus, stats map[string]git.LineStat) (added, deleted int) {
	if len(stats) == 0 {
		return 0, 0
	}
	for _, f := range files {
		if st, ok := stats[f.RelPath]; ok && !st.Binary {
			added += st.Added
			deleted += st.Deleted
		}
	}
	return added, deleted
}

func formatCompactParentDir(dir string) string {
	dir = filepath.ToSlash(dir)
	if dir == "" || dir == "." {
		return ""
	}
	parts := strings.Split(dir, "/")
	if len(parts) <= 2 {
		return dir
	}
	return ".../" + strings.Join(parts[len(parts)-2:], "/")
}

// changesSidebarBody renders Winc's pixel-accurate Git Source Control sidebar (View 2):
// top branch/sync bar, optional operation banner, scrollable checkbox changes list with live +N/-M,
// pinned collapsible Worktrees & Stashes sections, and bottom-pinned Commit Composer.
// mergedTreeGitStatus returns a unified Git status snapshot for the file tree:
// in single-root mode it returns a.gitStatus directly; in multi-root mode it
// prefixes each root's changed/ignored paths with "<rootAlias>/" so every
// attached project renders live Git badges simultaneously.
func (a *App) mergedTreeGitStatus() git.StatusSnapshot {
	if a.eng == nil || !a.eng.IsMultiRoot() {
		return a.gitStatus
	}
	out := git.StatusSnapshot{
		Branch:  a.gitStatus.Branch,
		Ignored: make(map[string]bool),
	}
	for _, r := range a.eng.WorkspaceRoots() {
		st, ok := a.gitStatusByRoot[filepath.Clean(r.Dir)]
		if !ok || !st.IsRepo {
			continue
		}
		out.IsRepo = true
		prefix := r.Name + "/"
		for _, f := range st.Conflicts {
			fc := f
			fc.RelPath = prefix + strings.TrimPrefix(filepath.ToSlash(f.RelPath), "/")
			out.Conflicts = append(out.Conflicts, fc)
		}
		for _, f := range st.Staged {
			fc := f
			fc.RelPath = prefix + strings.TrimPrefix(filepath.ToSlash(f.RelPath), "/")
			out.Staged = append(out.Staged, fc)
		}
		for _, f := range st.Unstaged {
			fc := f
			fc.RelPath = prefix + strings.TrimPrefix(filepath.ToSlash(f.RelPath), "/")
			out.Unstaged = append(out.Unstaged, fc)
		}
		for ign := range st.Ignored {
			out.Ignored[prefix+strings.TrimPrefix(filepath.ToSlash(ign), "/")] = true
		}
	}
	return out
}

func (a *App) renderGitRepoSwitcherBar(c *ui.Context, p theme.Palette) {
	roots := a.eng.WorkspaceRoots()
	if len(roots) <= 1 {
		return
	}
	activeDir := filepath.Clean(a.activeGitRootDir())
	activeName := filepath.Base(activeDir)
	for _, r := range roots {
		if filepath.Clean(r.Dir) == activeDir {
			activeName = r.Name
			break
		}
	}
	ui.Row(c.Key("git-sb-repo-bar")).Height(28).Shrink(0).Padding(0, 8).Gap(6).AlignItems(ui.Center).
		Background(p.GroupBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		ui.Text(c, a.tr("仓库", "Repo")).FontSize(10.5).Bold().TextColor(p.TextDim)
		chip := ui.Row(c.Key("git-sb-repo-pick")).Height(20).Padding(0, 6).Gap(4).Grow(1).MinWidth(0).
			AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
			Transition(theme.HoverTransition())
		if chip.Hovered() {
			chip.Background(p.Hover)
		}
		chip.Children(func() {
			theme.DrawIcon(c, theme.IconFolder, 11.5, p.Accent)
			ui.Text(c, activeName).FontSize(11).Bold().TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			theme.DrawIcon(c, theme.IconChevD, 8.5, p.TextDim)
		})
		chip.Menu(func(m *ui.Menu) {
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
	})
}

func (a *App) changesSidebarBody(c *ui.Context, p theme.Palette) {
	if !a.gitStatus.IsRepo {
		ui.Column(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
			a.renderGitRepoSwitcherBar(c, p)
			ui.Column(c).Grow(1).FillWidth().Center().Gap(6).Padding(16).Children(func() {
				theme.DrawIcon(c, theme.IconGit, 20, p.TextDim)
				ui.Text(c, a.tr("当前目录不是 Git 仓库", "Not a Git repository")).FontSize(12).Bold().TextColor(p.TextMuted)
			})
		})
		return
	}
	if a.btCollapsed == nil {
		a.btCollapsed = make(map[string]bool)
	}
	st := a.gitStatus

	ui.Column(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
		a.renderGitRepoSwitcherBar(c, p)
		// 1. Top Header Bar (30px): Branch switcher pill + Pull/Push/Fetch/All-Diff/Refresh icons
		ui.Row(c).Height(30).Shrink(0).Padding(0, 6, 0, 8).Gap(2).AlignItems(ui.Center).
			BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			brChip := ui.Row(c.Key("git-sb-branch")).Height(22).Padding(0, 5).Gap(5).
				Grow(1).MinWidth(0).AlignItems(ui.Center).Radius(theme.RadiusRow).
				Cursor(ui.CursorPointer).Transition(theme.HoverTransition())
			if brChip.Hovered() {
				brChip.Background(p.Hover)
			}
			brChip.Children(func() {
				theme.DrawIcon(c, theme.IconGit, 11.5, p.Accent)
				brName := st.Branch
				if brName == "" {
					brName = "HEAD"
				}
				ui.Text(c, brName).FontSize(11.5).Bold().TextColor(p.Text).
					Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				theme.DrawIcon(c, theme.IconChevD, 8.5, p.TextDim)
			})
			if brChip.Clicked() {
				a.openBranchPickerModal()
			}

			ui.Row(c).Gap(1).AlignItems(ui.Center).Shrink(0).Children(func() {
				// Pull icon + optional behind count
				pullBtn := ui.Row(c.Key("git-pull")).Height(22).Padding(0, 4).Gap(2).
					Center().Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
					Label(a.tr("拉取远程 (Git Pull)", "Git Pull")).
					Transition(theme.HoverTransition())
				if pullBtn.Hovered() {
					pullBtn.Background(p.Hover)
				}
				pullBtn.Children(func() {
					icCol := p.TextMuted
					if st.Behind > 0 {
						icCol = p.Accent
					}
					theme.DrawIcon(c, theme.IconPull, 11.5, icCol)
					if st.Behind > 0 {
						ui.Textf(c, "%d", st.Behind).FontSize(9.5).Bold().TextColor(p.Accent)
					}
				})
				if pullBtn.Clicked() {
					a.runGitOp("Git Pull", func(ctx context.Context) error { return a.gitRepo.Pull(ctx) })
				}

				// Push icon + optional ahead count
				pushBtn := ui.Row(c.Key("git-push")).Height(22).Padding(0, 4).Gap(2).
					Center().Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
					Label(a.tr("推送远程 (Git Push)", "Git Push")).
					Transition(theme.HoverTransition())
				if pushBtn.Hovered() {
					pushBtn.Background(p.Hover)
				}
				pushBtn.Children(func() {
					icCol := p.TextMuted
					if st.Ahead > 0 {
						icCol = p.GitAdd
					}
					theme.DrawIcon(c, theme.IconPush, 11.5, icCol)
					if st.Ahead > 0 {
						ui.Textf(c, "%d", st.Ahead).FontSize(9.5).Bold().TextColor(p.GitAdd)
					}
				})
				if pushBtn.Clicked() {
					a.runGitOp("Git Push", func(ctx context.Context) error { return a.gitRepo.Push(ctx) })
				}

				if wincIconBtn(c, p, "git-fetch", theme.IconDownload, 21, false, false, a.tr("获取远程更新 (Fetch)", "Git Fetch")) {
					a.runGitOp("Git Fetch", func(ctx context.Context) error { return a.gitRepo.Fetch(ctx) })
				}
				if wincIconBtn(c, p, "git-all-diff", theme.IconDiff, 21, a.activeDiffKey == "diff:all", false, a.tr("查看所有未提交更改 Diff", "View All Changes Diff")) {
					a.openAllChangesDiffTab(false)
				}
				if wincIconBtn(c, p, "git-sb-refresh", theme.IconRefresh, 21, false, false, a.tr("刷新 Git 状态", "Refresh Git Status")) {
					a.refreshGit()
				}
			})
		})

		// 2. Optional In-Progress Repo Operation Banner (Rebase / Merge / Cherry-Pick / Revert)
		a.gitOpProgressBanner(c, p)

		if st.OpState.InProgress() {
			a.gitRepoOpBanner(c, p, st)
		}

		// 3. Scrollable Changes Section (AT THE TOP, matching Winc!)
		ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
			ui.Column(c).Padding(4, 6, 8, 6).Gap(2).FillWidth().Children(func() {
				// 3a. Merge Conflicts
				if len(st.Conflicts) > 0 {
					a.gitConflictsSection(c, p, st)
				}

				// Split unstaged into tracked changes ("更改") and untracked files ("未跟踪的文件")
				var trackedUnstaged, untracked []git.FileStatus
				for _, f := range st.Unstaged {
					if f.Code == "U" || f.Code == "?" {
						untracked = append(untracked, f)
					} else {
						trackedUnstaged = append(trackedUnstaged, f)
					}
				}

				if len(st.Conflicts) == 0 && len(st.Staged) == 0 && len(st.Unstaged) == 0 {
					ui.Column(c).FillWidth().Padding(22, 10, 18, 10).Center().Gap(4).Children(func() {
						theme.DrawIcon(c, theme.IconTest, 18, p.GitAdd.Alpha(0.75))
						ui.Text(c, a.tr("工作区干净", "Working tree clean")).FontSize(12).Bold().TextColor(p.TextMuted)
						ui.Text(c, a.tr("当前分支无未提交更改", "No uncommitted changes on this branch")).FontSize(11).TextColor(p.TextDim)
					})
				} else {
					// 3b. Staged Changes ("已暂存")
					if len(st.Staged) > 0 {
						add, del := sumSectionNumStat(st.Staged, a.gitNumStatStaged)
						a.gitSidebarCheckSection(c, p, "_sb_staged", a.tr("已暂存", "Staged"), true, len(st.Staged), add, del,
							func() {
								a.runGitOp(a.tr("取消全部暂存", "Unstage All"), func(ctx context.Context) error {
									return a.gitRepo.UnstageAll(ctx)
								})
							},
							func() bool {
								if wincIconBtn(c, p, "git-unstage-all", theme.IconMinus, 18, false, false, a.tr("取消全部暂存", "Unstage All")) {
									a.runGitOp(a.tr("取消全部暂存", "Unstage All"), func(ctx context.Context) error {
										return a.gitRepo.UnstageAll(ctx)
									})
									return true
								}
								return false
							},
							func() {
								for _, f := range st.Staged {
									a.gitFileRow(c, p, f, true)
								}
							},
						)
					}

					// 3c. Tracked Unstaged Changes ("更改")
					if len(trackedUnstaged) > 0 {
						add, del := sumSectionNumStat(trackedUnstaged, a.gitNumStatUnstaged)
						paths := make([]string, len(trackedUnstaged))
						for i, f := range trackedUnstaged {
							paths[i] = f.RelPath
						}
						a.gitSidebarCheckSection(c, p, "_sb_unstaged", a.tr("更改", "Changes"), false, len(trackedUnstaged), add, del,
							func() {
								ps := append([]string(nil), paths...)
								a.runGitOp(a.tr("暂存全部更改", "Stage Changes"), func(ctx context.Context) error {
									return a.gitRepo.Stage(ctx, ps...)
								})
							},
							func() bool {
								if wincIconBtn(c, p, "git-stage-tracked", theme.IconPlus, 18, false, false, a.tr("暂存全部更改", "Stage All Changes")) {
									ps := append([]string(nil), paths...)
									a.runGitOp(a.tr("暂存全部更改", "Stage Changes"), func(ctx context.Context) error {
										return a.gitRepo.Stage(ctx, ps...)
									})
									return true
								}
								return false
							},
							func() {
								for _, f := range trackedUnstaged {
									a.gitFileRow(c, p, f, false)
								}
							},
						)
					}

					// 3d. Untracked Files ("未跟踪的文件")
					if len(untracked) > 0 {
						add, del := sumSectionNumStat(untracked, a.gitNumStatUnstaged)
						paths := make([]string, len(untracked))
						for i, f := range untracked {
							paths[i] = f.RelPath
						}
						a.gitSidebarCheckSection(c, p, "_sb_untracked", a.tr("未跟踪的文件", "Untracked"), false, len(untracked), add, del,
							func() {
								ps := append([]string(nil), paths...)
								a.runGitOp(a.tr("暂存未跟踪文件", "Stage Untracked"), func(ctx context.Context) error {
									return a.gitRepo.Stage(ctx, ps...)
								})
							},
							func() bool {
								if wincIconBtn(c, p, "git-stage-untracked", theme.IconPlus, 18, false, false, a.tr("暂存全部未跟踪文件", "Stage All Untracked")) {
									ps := append([]string(nil), paths...)
									a.runGitOp(a.tr("暂存未跟踪文件", "Stage Untracked"), func(ctx context.Context) error {
										return a.gitRepo.Stage(ctx, ps...)
									})
									return true
								}
								return false
							},
							func() {
								for _, f := range untracked {
									a.gitFileRow(c, p, f, false)
								}
							},
						)
					}
				}
			})
		})

		// 4. Pinned Collapsible Worktrees ("工作树") Section
		a.gitSidebarWorktreesSection(c, p)

		// 5. Pinned Collapsible Stashes ("储藏") Section
		a.gitSidebarStashesSection(c, p, st)

		// 6. Bottom-Pinned Commit Composer (matching Winc!)
		a.gitSidebarCommitComposer(c, p, st)
	})
}

func (a *App) gitRepoOpBanner(c *ui.Context, p theme.Palette, st git.StatusSnapshot) {
	op := st.OpState
	var title string
	switch {
	case op.Rebasing:
		if op.TotalSteps > 0 {
			title = fmt.Sprintf(a.tr("正在变基 (Rebase %d/%d)", "Rebasing (%d/%d)"), op.CurrentStep, op.TotalSteps)
		} else {
			title = a.tr("正在变基 (Rebase)", "Rebasing")
		}
	case op.Merging:
		title = a.tr("正在合并 (Merge)", "Merging")
	case op.CherryPicking:
		title = a.tr("正在拣选 (Cherry-Pick)", "Cherry-Picking")
	case op.Reverting:
		title = a.tr("正在还原 (Revert)", "Reverting")
	default:
		return
	}
	if op.Onto != "" {
		title += " · " + op.Onto
	}

	ui.Column(c.Key("git-op-banner")).FillWidth().Padding(6, 8).Gap(5).
		Background(p.Warning.Alpha(0.12)).BorderWidth(0, 0, 1, 0).BorderColor(p.Warning.Alpha(0.35)).Children(func() {
		ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
			theme.DrawIcon(c, theme.IconAlert, 11.5, p.Warning)
			ui.Text(c, title).FontSize(11).Bold().TextColor(p.Warning).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		})
		ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
			pill := func(key, label string, danger bool) bool {
				btn := ui.Row(c.Key(key)).Height(20).Padding(0, 8).Center().Radius(4).
					Cursor(ui.CursorPointer).Transition(theme.HoverTransition())
				col := p.Warning
				if danger {
					col = p.Error
				}
				btn.Background(col.Alpha(0.16)).BorderWidth(1).BorderColor(col.Alpha(0.35))
				if btn.Hovered() {
					btn.Background(col.Alpha(0.28))
				}
				btn.Children(func() {
					ui.Text(c, label).FontSize(10.5).Bold().TextColor(col)
				})
				return btn.Clicked()
			}

			if op.Rebasing {
				if pill("op-rebase-cont", a.tr("继续", "Continue"), false) {
					a.runGitOp(a.tr("继续变基", "Rebase Continue"), func(ctx context.Context) error {
						return a.gitRepo.RebaseContinue(ctx)
					})
				}
				if pill("op-rebase-abort", a.tr("中止", "Abort"), true) {
					a.runGitOp(a.tr("中止变基", "Rebase Abort"), func(ctx context.Context) error {
						return a.gitRepo.RebaseAbort(ctx)
					})
				}
			} else if op.Merging {
				if len(st.Conflicts) > 0 {
					if pill("op-merge-res", a.tr("解决冲突", "Resolve"), false) {
						a.openConflictsDialog()
					}
				}
				if pill("op-merge-abort", a.tr("中止", "Abort"), true) {
					a.runGitOp(a.tr("中止合并", "Merge Abort"), func(ctx context.Context) error {
						return a.gitRepo.MergeAbort(ctx)
					})
				}
			} else if op.CherryPicking {
				if len(st.Conflicts) > 0 {
					if pill("op-cp-res", a.tr("解决冲突", "Resolve"), false) {
						a.openConflictsDialog()
					}
				}
				if pill("op-cp-abort", a.tr("中止", "Abort"), true) {
					a.runGitOp(a.tr("中止拣选", "Cherry-Pick Abort"), func(ctx context.Context) error {
						return a.gitRepo.CherryPickAbort(ctx)
					})
				}
			} else if op.Reverting && len(st.Conflicts) > 0 {
				if pill("op-rev-res", a.tr("解决冲突", "Resolve"), false) {
					a.openConflictsDialog()
				}
			}
		})
	})
}

func (a *App) gitConflictsSection(c *ui.Context, p theme.Palette, st git.StatusSnapshot) {
	ui.Row(c).Height(24).Padding(0, 6).Gap(5).AlignItems(ui.Center).
		Radius(theme.RadiusRow).Background(p.Error.Alpha(0.10)).Children(func() {
		theme.DrawIcon(c, theme.IconAlert, 11, p.Error)
		ui.Textf(c, a.tr("合并冲突 (%d)", "Conflicts (%d)"), len(st.Conflicts)).FontSize(11).Bold().TextColor(p.Error).Grow(1)
		resBtn := ui.Row(c.Key("git-resolve-all")).Height(18).Padding(0, 6).Center().
			Radius(4).Background(p.Error.Alpha(0.18)).Cursor(ui.CursorPointer).
			Transition(theme.HoverTransition())
		if resBtn.Hovered() {
			resBtn.Background(p.Error.Alpha(0.28))
		}
		resBtn.Children(func() {
			ui.Text(c, a.tr("解决冲突", "Resolve")).FontSize(10).Bold().TextColor(p.Error)
		})
		if resBtn.Clicked() {
			a.openConflictsDialog()
		}
	})
	for _, f := range st.Conflicts {
		cf := f
		row := ui.Row(c.Key("cf:"+cf.RelPath)).Height(26).Padding(0, 8).Gap(6).
			AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
			Transition(theme.HoverTransition())
		if row.Hovered() {
			row.Background(p.Hover)
		}
		row.Children(func() {
			theme.DrawFileIcon(c, filepath.Base(cf.RelPath), p)
			ui.Text(c, filepath.Base(cf.RelPath)).FontSize(11.5).Bold().TextColor(p.Error).SingleLine().Ellipsis("…")
			if dir := formatCompactParentDir(filepath.Dir(cf.RelPath)); dir != "" {
				ui.Text(c, dir).FontSize(10.5).TextColor(p.TextDim).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			} else {
				ui.Box(c).Grow(1)
			}
			ui.Text(c, "U").FontSize(10).Bold().TextColor(p.Error)
		})
		row.ContextMenu(func(m *ui.Menu) {
			if m.Item(a.tr("打开三栏合并...", "Open 3-Way Merge...")).Chosen() {
				a.openIdeaMergeModal(cf.RelPath)
			}
			m.Separator()
			if m.Item(a.tr("采用本地版本 (Accept Yours)", "Accept Yours")).Chosen() {
				rel := cf.RelPath
				a.runGitOp(a.tr("保留本地 ", "Accept Yours ")+filepath.Base(rel), func(ctx context.Context) error {
					return a.gitRepo.ResolveSideQuickly(ctx, rel, "ours")
				})
			}
			if m.Item(a.tr("采用远程版本 (Accept Theirs)", "Accept Theirs")).Chosen() {
				rel := cf.RelPath
				a.runGitOp(a.tr("保留远程 ", "Accept Theirs ")+filepath.Base(rel), func(ctx context.Context) error {
					return a.gitRepo.ResolveSideQuickly(ctx, rel, "theirs")
				})
			}
			m.Separator()
			if m.Item(a.tr("打开源文件", "Open Source File")).Chosen() {
				a.openFileTab(filepath.Join(a.gitRepo.Root(), filepath.FromSlash(cf.RelPath)))
			}
			if m.Item(a.tr("复制相对路径", "Copy Relative Path")).Chosen() {
				c.WriteClipboard(cf.RelPath)
				a.statusMsg = a.tr("已复制 ", "Copied ") + cf.RelPath
			}
		})
		if row.Clicked() {
			a.openIdeaMergeModal(cf.RelPath)
		}
	}
}

func (a *App) gitSidebarCheckSection(
	c *ui.Context, p theme.Palette,
	key, title string, checked bool, count, totalAdd, totalDel int,
	onToggleAll func(), trailing func() bool, body func(),
) {
	open := !a.btCollapsed[key]
	var actionClicked bool
	head := ui.Row(c.Key("gssec:"+key)).Height(25).Padding(0, 6, 0, 4).Gap(5).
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

		chkTip := a.tr("暂存此分组全部文件", "Stage all files in section")
		if checked {
			chkTip = a.tr("取消暂存此分组全部文件", "Unstage all files in section")
		}
		if wincMicroCheckbox(c, p, "gschk:"+key, checked, chkTip) {
			actionClicked = true
			if onToggleAll != nil {
				onToggleAll()
			}
		}

		ui.Text(c, title).FontSize(11.5).Bold().TextColor(p.TextMuted).SingleLine().Ellipsis("…")
		ui.Box(c).Grow(1)

		if hovered && trailing != nil {
			wrap := ui.Row(c.Key("gsact:" + key)).Gap(2).AlignItems(ui.Center).Shrink(0)
			wrap.Children(func() {
				if trailing() {
					actionClicked = true
				}
			})
			if wrap.Clicked() {
				actionClicked = true
			}
		} else {
			if totalAdd > 0 {
				ui.Textf(c, "+%d", totalAdd).FontSize(10.5).TextColor(p.GitAdd).SingleLine()
			}
			if totalDel > 0 {
				ui.Textf(c, "-%d", totalDel).FontSize(10.5).TextColor(p.GitDel).SingleLine()
			}
		}
		ui.Textf(c, "%d", count).FontSize(10.5).TextColor(p.TextDim).Padding(0, 0, 0, 2).SingleLine()
	})
	if head.Clicked() && !actionClicked {
		a.btCollapsed[key] = open
	}
	if open {
		ui.Column(c.Key("gsbody:" + key)).FillWidth().Gap(1).Transition(theme.TreeRevealTransition()).Children(body)
	}
}

func (a *App) gitFileRow(c *ui.Context, p theme.Palette, f git.FileStatus, staged bool) {
	prefix := "u:"
	diffKey := "diff:" + f.RelPath
	if staged {
		prefix = "s:"
		diffKey = "diff-staged:" + f.RelPath
	}
	selected := a.activeDiffKey == diffKey ||
		(a.activeDiffKey == "" && a.page == 1 && a.gitDiffRelPath == f.RelPath && a.gitDiffStaged == staged)

	row := ui.Row(c.Key(prefix+f.RelPath)).Height(25).Padding(0, 6, 0, 14).Gap(5).
		AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
		Transition(theme.HoverTransition())
	hovered := row.Hovered()
	if selected {
		row.Background(p.CurrentFile)
	} else if hovered {
		row.Background(p.Hover)
	}

	var stat git.LineStat
	var hasStat bool
	if staged {
		stat, hasStat = a.gitNumStatStaged[f.RelPath]
	} else {
		stat, hasStat = a.gitNumStatUnstaged[f.RelPath]
	}

	var acted bool
	row.Children(func() {
		base := filepath.Base(f.RelPath)
		dir := formatCompactParentDir(filepath.Dir(f.RelPath))

		// Winc Checkbox: checked when staged (click unstages), unchecked when unstaged (click stages)
		chkTip := a.tr("暂存文件", "Stage file")
		if staged {
			chkTip = a.tr("取消暂存", "Unstage file")
		}
		if wincMicroCheckbox(c, p, "chk:"+prefix+f.RelPath, staged, chkTip) {
			acted = true
			rel := f.RelPath
			if staged {
				a.runGitOp(a.tr("取消暂存 ", "Unstage ")+base, func(ctx context.Context) error {
					return a.gitRepo.Unstage(ctx, rel)
				})
			} else {
				a.runGitOp(a.tr("暂存 ", "Stage ")+base, func(ctx context.Context) error {
					return a.gitRepo.Stage(ctx, rel)
				})
			}
		}

		theme.DrawFileIcon(c, base, p)

		codeCol := p.GitMod
		switch f.Code {
		case "A", "?", "U":
			codeCol = p.GitAdd
		case "D":
			codeCol = p.GitDel
		case "R":
			codeCol = p.AIViolet
		}

		// Two-tone filename + muted relative parent directory
		ui.Row(c).Grow(1).MinWidth(0).Gap(5).AlignItems(ui.Center).Clip().Children(func() {
			nameCol := p.Text
			if f.Code == "D" {
				nameCol = p.TextMuted
			}
			ui.Text(c, base).FontSize(11.5).TextColor(nameCol).Shrink(1).MinWidth(28).SingleLine().Ellipsis("…")
			if dir != "" {
				ui.Text(c, dir).FontSize(10.5).TextColor(p.TextDim).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			}
		})

		// Right slot: hover quick actions OR live +N/-M line counts, plus crisp status badge
		ui.Row(c).Gap(3).AlignItems(ui.Center).Shrink(0).Children(func() {
			if hovered {
				if !staged {
					if wincIconBtn(c, p, "disc:"+f.RelPath, theme.IconUndo, 18, false, false, a.tr("放弃更改 (Discard)", "Discard Changes")) {
						acted = true
						rel := f.RelPath
						a.runDiffGitOp(nil, rel, a.tr("放弃更改 ", "Discard ")+base, func(ctx context.Context) error {
							return a.gitRepo.DiscardFileExact(ctx, rel)
						})
					}
					if wincIconBtn(c, p, "stg:"+f.RelPath, theme.IconPlus, 18, false, false, a.tr("暂存文件", "Stage File")) {
						acted = true
						rel := f.RelPath
						a.runGitOp(a.tr("暂存 ", "Stage ")+base, func(ctx context.Context) error {
							return a.gitRepo.Stage(ctx, rel)
						})
					}
				} else {
					if wincIconBtn(c, p, "unstg:"+f.RelPath, theme.IconMinus, 18, false, false, a.tr("取消暂存", "Unstage File")) {
						acted = true
						rel := f.RelPath
						a.runGitOp(a.tr("取消暂存 ", "Unstage ")+base, func(ctx context.Context) error {
							return a.gitRepo.Unstage(ctx, rel)
						})
					}
				}
			} else if hasStat {
				if stat.Binary {
					ui.Text(c, "Bin").FontSize(9.5).TextColor(p.TextDim).SingleLine()
				} else {
					if stat.Added > 0 {
						ui.Textf(c, "+%d", stat.Added).FontSize(10.5).TextColor(p.GitAdd).SingleLine()
					}
					if stat.Deleted > 0 {
						ui.Textf(c, "-%d", stat.Deleted).FontSize(10.5).TextColor(p.GitDel).SingleLine()
					}
				}
			}

			ui.Row(c).Width(13).Center().Children(func() {
				ui.Text(c, f.Code).FontSize(10).Bold().TextColor(codeCol)
			})
		})
	})

	row.ContextMenu(func(m *ui.Menu) {
		rel := f.RelPath
		abs := filepath.Join(a.gitRepo.Root(), filepath.FromSlash(rel))
		if m.Item(a.tr("查看差异", "View Diff")).Chosen() {
			a.openDiffTab(rel, staged)
		}
		if m.Item(a.tr("打开源文件", "Open Source File")).Chosen() {
			a.openFileTab(abs)
		}
		m.Separator()
		if staged {
			if m.Item(a.tr("取消暂存 (Unstage)", "Unstage")).Chosen() {
				a.runGitOp(a.tr("取消暂存 ", "Unstage ")+filepath.Base(rel), func(ctx context.Context) error {
					return a.gitRepo.Unstage(ctx, rel)
				})
			}
		} else {
			if m.Item(a.tr("暂存文件 (Stage)", "Stage")).Chosen() {
				a.runGitOp(a.tr("暂存 ", "Stage ")+filepath.Base(rel), func(ctx context.Context) error {
					return a.gitRepo.Stage(ctx, rel)
				})
			}
			if m.Item(a.tr("放弃更改 (Discard)", "Discard Changes")).Danger().Chosen() {
				a.runDiffGitOp(nil, rel, a.tr("放弃更改 ", "Discard ")+filepath.Base(rel), func(ctx context.Context) error {
					return a.gitRepo.DiscardFileExact(ctx, rel)
				})
			}
		}
		m.Separator()
		if m.Item(a.tr("查看文件提交历史", "View File History")).Chosen() {
			a.openFileHistory(rel)
		}
		if m.Item(a.tr("在文件树中定位", "Reveal in File Tree")).Chosen() {
			a.showSidebar = true
			a.sidebarTab = 0
			absPath := filepath.Clean(filepath.Join(a.activeGitRootDir(), filepath.FromSlash(rel)))
			a.revealFileInTree(a.eng.VirtualRelPath(absPath))
		}
		if m.Item(a.tr("复制相对路径", "Copy Relative Path")).Chosen() {
			c.WriteClipboard(rel)
			a.notifyToast(a.tr("已复制路径", "Path Copied"), rel, "info")
		}
	})

	if row.Clicked() && !acted {
		a.openDiffTab(f.RelPath, staged)
	}
}

func (a *App) gitSidebarWorktreesSection(c *ui.Context, p theme.Palette) {
	ui.Column(c.Key("git-sb-wt-sec")).FillWidth().Shrink(0).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
		var addClicked bool
		head := ui.Row(c.Key("git-sb-wt-hdr")).Height(28).Padding(0, 8, 0, 8).Gap(5).
			AlignItems(ui.Center).Cursor(ui.CursorPointer).Transition(theme.HoverTransition())
		hovered := head.Hovered()
		if hovered {
			head.Background(p.Hover)
		}
		head.Children(func() {
			chev := theme.IconChevR
			if a.gitWorktreesExpanded {
				chev = theme.IconChevD
			}
			theme.DrawIcon(c, chev, 9, p.TextDim)
			ui.Text(c, a.tr("工作树", "Worktrees")).FontSize(11.5).Bold().TextColor(p.TextMuted)
			ui.Box(c).Grow(1)
			if hovered {
				if wincIconBtn(c, p, "git-sb-wt-add", theme.IconPlus, 18, false, false, a.tr("新建工作树", "New Worktree")) {
					addClicked = true
					a.openNewBranchForm(true)
				}
			}
			ui.Textf(c, "%d", len(a.gitWorktrees)).FontSize(10.5).TextColor(p.TextDim)
		})
		if head.Clicked() && !addClicked {
			a.gitWorktreesExpanded = !a.gitWorktreesExpanded
		}

		if a.gitWorktreesExpanded {
			curRoot := filepath.Clean(a.gitRepo.Root())
			engRoot := filepath.Clean(a.activeGitRootDir())
			body := func() {
				if len(a.gitWorktrees) == 0 {
					ui.Row(c).Height(24).Padding(0, 14).AlignItems(ui.Center).Children(func() {
						ui.Text(c, a.tr("无工作树", "No worktrees")).FontSize(11).TextColor(p.TextDim)
					})
					return
				}
				for _, wt := range a.gitWorktrees {
					w := wt
					cleanWT := filepath.Clean(w.Path)
					isCurrent := cleanWT == curRoot || (engRoot != "" && cleanWT == engRoot)

					r := ui.Row(c.Key("sbwt:"+w.Path)).Height(25).Padding(0, 8, 0, 10).Gap(5).
						AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
						Transition(theme.HoverTransition())
					rHover := r.Hovered()
					if rHover {
						r.Background(p.Hover)
					}

					var acted bool
					r.Children(func() {
						if isCurrent {
							theme.DrawIcon(c, theme.IconGit, 11.5, p.Accent)
						} else {
							theme.DrawIcon(c, theme.IconFolder, 11.5, p.TextDim)
						}

						displayName := w.Name
						if w.Main {
							displayName = a.tr("主工作树", "Main Worktree")
						}
						nameTxt := ui.Text(c, displayName).FontSize(11.5).SingleLine().Ellipsis("…")
						if isCurrent {
							nameTxt.Bold().TextColor(p.Text)
						} else {
							nameTxt.TextColor(p.TextMuted)
						}

						if isCurrent {
							ui.Row(c).Height(15).Padding(0, 5).Center().Radius(3.5).
								Background(p.Accent.Alpha(0.14)).Shrink(0).Children(func() {
								ui.Text(c, a.tr("当前", "Current")).FontSize(9.5).Bold().TextColor(p.Accent)
							})
							ui.Box(c).Grow(1)
						} else {
							sub := w.Branch
							if sub == "" && w.Detached {
								sub = w.HeadSHA
							}
							if sub != "" {
								ui.Row(c).Grow(1).MinWidth(0).Gap(3).AlignItems(ui.Center).Clip().Children(func() {
									theme.DrawIcon(c, theme.IconGit, 9.5, p.TextDim)
									ui.Text(c, sub).FontSize(10.5).TextColor(p.TextDim).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
								})
							} else {
								ui.Box(c).Grow(1)
							}
						}

						ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
							if rHover {
								if wincIconBtn(c, p, "sbwt-newwin:"+w.Path, theme.IconOpenExternal, 18, false, false, a.tr("在新窗口打开", "Open in New Window")) {
									acted = true
									a.openWorkspaceInNewWindow(w.Path)
								}
							} else {
								if w.DirtyCount > 0 {
									ui.Textf(c, "•%d", w.DirtyCount).FontSize(10).TextColor(p.Warning).SingleLine()
								}
								if w.Ahead > 0 {
									ui.Textf(c, "↑%d", w.Ahead).FontSize(10).Bold().TextColor(p.Accent).SingleLine()
								}
								if w.Behind > 0 {
									ui.Textf(c, "↓%d", w.Behind).FontSize(10).TextColor(p.TextMuted).SingleLine()
								}
							}
						})
					})

					r.ContextMenu(func(m *ui.Menu) {
						wtPath := w.Path
						wtName := w.Name
						if m.Item(a.tr("在新窗口打开", "Open in New Window")).Chosen() {
							a.openWorkspaceInNewWindow(wtPath)
						}
						if m.Item(a.tr("切换到此工作树", "Switch to Worktree")).Disabled(isCurrent).Chosen() {
							a.switchWorkspace(wtPath)
						}
						m.Separator()
						if m.Item(a.tr("复制路径", "Copy Path")).Chosen() {
							c.WriteClipboard(wtPath)
							a.notifyToast(a.tr("已复制路径", "Path Copied"), wtPath, "info")
						}
						if m.Item(a.tr("清理无效工作树 (Prune)", "Prune Worktrees")).Chosen() {
							a.runGitOp(a.tr("清理工作树", "Prune Worktrees"), func(ctx context.Context) error {
								return a.gitRepo.PruneWorktrees(ctx)
							})
						}
						m.Separator()
						if m.Item(a.tr("移除工作树", "Remove Worktree")).Disabled(w.Main || isCurrent).Chosen() {
							a.runGitOp(a.tr("移除工作树 ", "Remove Worktree ")+wtName, func(ctx context.Context) error {
								return a.gitRepo.RemoveWorktree(ctx, wtPath, false)
							})
						}
						if m.Item(a.tr("强制移除工作树", "Force Remove Worktree")).Disabled(w.Main || isCurrent).Danger().Chosen() {
							a.runGitOp(a.tr("强制移除工作树 ", "Force Remove Worktree ")+wtName, func(ctx context.Context) error {
								return a.gitRepo.RemoveWorktree(ctx, wtPath, true)
							})
						}
					})

					if r.Clicked() && !acted && !isCurrent {
						a.switchWorkspace(w.Path)
					}
				}
			}

			if len(a.gitWorktrees) > 4 {
				ui.Scroll(c.Key("git-sb-wt-scroll")).MaxHeight(112).FillWidth().Children(func() {
					ui.Column(c).Padding(0, 4, 4, 4).Gap(1).FillWidth().Children(body)
				})
			} else {
				ui.Column(c.Key("git-sb-wt-body")).Padding(0, 4, 4, 4).Gap(1).FillWidth().
					Transition(theme.TreeRevealTransition()).Children(body)
			}
		}
	})
}

func (a *App) gitSidebarStashesSection(c *ui.Context, p theme.Palette, st git.StatusSnapshot) {
	ui.Column(c.Key("git-sb-stash-sec")).FillWidth().Shrink(0).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
		var addClicked bool
		head := ui.Row(c.Key("git-sb-stash-hdr")).Height(28).Padding(0, 8, 0, 8).Gap(5).
			AlignItems(ui.Center).Cursor(ui.CursorPointer).Transition(theme.HoverTransition())
		hovered := head.Hovered()
		if hovered {
			head.Background(p.Hover)
		}
		head.Children(func() {
			chev := theme.IconChevR
			if a.gitStashesExpanded {
				chev = theme.IconChevD
			}
			theme.DrawIcon(c, chev, 9, p.TextDim)
			ui.Text(c, a.tr("储藏", "Stashes")).FontSize(11.5).Bold().TextColor(p.TextMuted)
			ui.Box(c).Grow(1)
			if hovered {
				if wincIconBtn(c, p, "git-sb-stash-add", theme.IconPlus, 18, false, false, a.tr("储藏当前更改 (Stash)", "Stash Changes")) {
					addClicked = true
					a.runGitOp("Git Stash", func(ctx context.Context) error { return a.gitRepo.StashSave(ctx, "") })
				}
			}
			ui.Textf(c, "%d", len(st.Stashes)).FontSize(10.5).TextColor(p.TextDim)
		})
		if head.Clicked() && !addClicked {
			a.gitStashesExpanded = !a.gitStashesExpanded
		}

		if a.gitStashesExpanded {
			body := func() {
				if len(st.Stashes) == 0 {
					ui.Row(c).Height(24).Padding(0, 14).AlignItems(ui.Center).Children(func() {
						ui.Text(c, a.tr("暂无储藏记录", "No stashes")).FontSize(11).TextColor(p.TextDim)
					})
					return
				}
				for _, s := range st.Stashes {
					stItem := s
					sRow := ui.Row(c.Key("stash:"+stItem.ID)).Height(25).Padding(0, 8, 0, 10).Gap(5).
						AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
						Transition(theme.HoverTransition())
					rHover := sRow.Hovered()
					if a.activeDiffKey == "diff:stash:"+stItem.ID {
						sRow.Background(p.CurrentFile)
					} else if rHover {
						sRow.Background(p.Hover)
					}
					var acted bool
					sRow.Children(func() {
						theme.DrawIcon(c, theme.IconStash, 11, p.TextDim)
						ui.Text(c, stItem.Message).FontSize(11).TextColor(p.TextMuted).
							Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						if rHover {
							if wincIconBtn(c, p, "apply:"+stItem.ID, theme.IconCheck, 18, false, false, a.tr("应用并保留 (Apply)", "Apply Stash")) {
								acted = true
								id := stItem.ID
								a.runGitOp(a.tr("应用储藏 ", "Apply ")+id, func(ctx context.Context) error {
									return a.gitRepo.StashApply(ctx, id)
								})
							}
							if wincIconBtn(c, p, "pop:"+stItem.ID, theme.IconUndo, 18, false, false, a.tr("弹出并删除 (Pop)", "Pop Stash")) {
								acted = true
								id := stItem.ID
								a.runGitOp(a.tr("弹出储藏 ", "Pop ")+id, func(ctx context.Context) error {
									return a.gitRepo.StashPop(ctx, id)
								})
							}
						} else {
							ui.Text(c, stItem.ID).FontSize(10).TextColor(p.TextDim).SingleLine()
						}
					})
					sRow.ContextMenu(func(m *ui.Menu) {
						id := stItem.ID
						if m.Item(a.tr("预览储藏差异 (Diff)", "Preview Stash Diff")).Chosen() {
							a.openStashDiffTab(id)
						}
						m.Separator()
						if m.Item(a.tr("应用 (Apply)", "Apply")).Chosen() {
							a.runGitOp(a.tr("应用储藏 ", "Apply ")+id, func(ctx context.Context) error {
								return a.gitRepo.StashApply(ctx, id)
							})
						}
						if m.Item(a.tr("弹出 (Pop)", "Pop")).Chosen() {
							a.runGitOp(a.tr("弹出储藏 ", "Pop ")+id, func(ctx context.Context) error {
								return a.gitRepo.StashPop(ctx, id)
							})
						}
						m.Separator()
						if m.Item(a.tr("删除 (Drop)", "Drop")).Danger().Chosen() {
							a.runGitOp(a.tr("删除储藏 ", "Drop ")+id, func(ctx context.Context) error {
								return a.gitRepo.StashDrop(ctx, id)
							})
						}
					})
					if sRow.Clicked() && !acted {
						a.openStashDiffTab(stItem.ID)
					}
				}
			}

			if len(st.Stashes) > 4 {
				ui.Scroll(c.Key("git-sb-stash-scroll")).MaxHeight(108).FillWidth().Children(func() {
					ui.Column(c).Padding(0, 4, 4, 4).Gap(1).FillWidth().Children(body)
				})
			} else {
				ui.Column(c.Key("git-sb-stash-body")).Padding(0, 4, 4, 4).Gap(1).FillWidth().
					Transition(theme.TreeRevealTransition()).Children(body)
			}
		}
	})
}

func (a *App) gitSidebarCommitComposer(c *ui.Context, p theme.Palette, st git.StatusSnapshot) {
	doCommit := func(andPush bool, stageAllFirst bool) {
		msg := strings.TrimSpace(a.gitCommitMsg)
		if msg == "" {
			a.statusMsg = a.tr("请先输入提交信息", "Please enter a commit message")
			a.notifyToast(a.tr("提交信息为空", "Empty Commit Message"), a.statusMsg, "warning")
			return
		}
		if !stageAllFirst && len(st.Staged) == 0 && !a.gitAmend {
			a.statusMsg = a.tr("请先勾选需要提交的文件", "Please stage at least one file")
			a.notifyToast(a.tr("无已暂存文件", "No Staged Files"), a.statusMsg, "warning")
			return
		}
		amend := a.gitAmend
		a.gitCommitMsg = ""
		a.gitAmend = false
		label := "Git Commit"
		if andPush {
			label = a.tr("提交并推送", "Commit & Push")
		}
		a.runGitOp(label, func(ctx context.Context) error {
			if stageAllFirst {
				if err := a.gitRepo.StageAll(ctx); err != nil {
					return err
				}
			}
			if andPush {
				return a.gitRepo.CommitAndPush(ctx, msg, amend)
			}
			return a.gitRepo.Commit(ctx, msg, amend)
		})
	}

	ui.Box(c.Key("git-commit-composer")).FillWidth().Shrink(0).Padding(8, 8, 8, 8).
		BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
		ui.Column(c).FillWidth().Shrink(0).Radius(theme.RadiusBar).Background(p.GroupBg).
			BorderWidth(1).BorderColor(p.Border).Clip().Children(func() {
			// Top row: Amend checkbox + staged file count badge
			ui.Row(c).Height(26).Shrink(0).Padding(4, 8, 0, 8).Gap(6).AlignItems(ui.Center).Children(func() {
				amendRow := ui.Row(c.Key("git-amend-row")).Gap(6).AlignItems(ui.Center).Cursor(ui.CursorPointer)
				var chkClicked bool
				amendRow.Children(func() {
					if wincMicroCheckbox(c, p, "git-amend-chk", a.gitAmend, a.tr("修改上次提交 (Amend)", "Amend Last Commit")) {
						chkClicked = true
						a.gitAmend = !a.gitAmend
					}
					txtCol := p.TextMuted
					if a.gitAmend {
						txtCol = p.Text
					}
					ui.Text(c, a.tr("修改上次提交", "Amend")).FontSize(11).TextColor(txtCol)
				})
				if amendRow.Clicked() && !chkClicked {
					a.gitAmend = !a.gitAmend
				}

				ui.Box(c).Grow(1)

				// One-click AI Commit Message generator
				hasChanges := len(st.Staged)+len(st.Unstaged)+len(st.Conflicts) > 0
				aiBtn := ui.Row(c.Key("git-ai-commit-msg")).Height(18).Padding(0, 6).Gap(3).AlignItems(ui.Center).
					Radius(9).Cursor(ui.CursorPointer).
					Tooltip(a.tr("根据已暂存（或工作区）Diff 自动生成规范的提交说明", "Generate a Conventional Commit message from staged or working-tree diff"))
				if a.gitAIGenRunning {
					aiBtn.Background(p.AIViolet.Alpha(0.18))
				} else if hasChanges {
					aiBtn.Background(p.AIViolet.Alpha(0.12)).BorderWidth(1).BorderColor(p.AIViolet.Alpha(0.32))
					if aiBtn.Hovered() {
						aiBtn.Background(p.AIViolet.Alpha(0.22))
					}
				} else {
					aiBtn.Background(p.Hover)
				}
				aiBtn.Children(func() {
					col := p.AIViolet
					if !hasChanges && !a.gitAIGenRunning {
						col = p.TextDim
					}
					if a.gitAIGenRunning {
						loading.Arc(c, loading.Options{Size: 9.5, Color: p.AIViolet})
						ui.Text(c, a.tr("生成中…", "Generating…")).FontSize(9.5).Bold().TextColor(p.AIViolet).SingleLine()
					} else {
						theme.DrawIcon(c, theme.IconAI, 9.5, col)
						ui.Text(c, a.tr("AI 生成", "AI Msg")).FontSize(9.5).Bold().TextColor(col).SingleLine()
					}
				})
				if aiBtn.Clicked() && hasChanges && !a.gitAIGenRunning {
					a.generateGitAICommitMessage()
				}

				if len(st.Staged) > 0 {
					ui.Row(c).Height(16).Padding(0, 6).Center().Radius(8).
						Background(p.Accent.Alpha(0.14)).Children(func() {
						ui.Textf(c, a.tr("%d 已暂存", "%d staged"), len(st.Staged)).FontSize(9.5).Bold().TextColor(p.Accent)
					})
				}
			})

			// Multi-line commit message input
			ui.Box(c).FillWidth().Height(54).Shrink(0).Padding(2, 4, 2, 4).Children(func() {
				ta := ui.TextArea(c.Key("git-commit-msg"), &a.gitCommitMsg).Fill().
					Background(ui.Transparent).BorderWidth(0).
					Placeholder(fmt.Sprintf(a.tr("提交信息 (%s 提交)", "Commit message (%s to commit)"), keymap.DisplayStroke("⌘↵")))
				if ta.Focused() && c.Shortcut(ui.Cmd, ui.KeyEnter) {
					doCommit(false, false)
				}
			})

			// Action button row: [提交] [提交并推送...]  ...  [⌄]
			canCommit := strings.TrimSpace(a.gitCommitMsg) != "" && (len(st.Staged) > 0 || a.gitAmend)
			ui.Row(c).Height(32).Shrink(0).Padding(0, 6, 4, 6).Gap(5).AlignItems(ui.Center).Children(func() {
				commitBtn := ui.Row(c.Key("git-commit-go")).Height(24).Padding(0, 10).
					Center().Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
					Transition(theme.HoverTransition())
				if canCommit {
					commitBtn.Background(p.AccentFill)
					if commitBtn.Hovered() {
						commitBtn.Background(p.Accent)
					}
				} else {
					commitBtn.Background(p.Hover)
				}
				commitBtn.Children(func() {
					fg := p.TextDim
					if canCommit {
						fg = p.OnAccent
					}
					lbl := a.tr("提交", "Commit")
					txt := ui.Text(c, lbl).FontSize(11.5).TextColor(fg)
					if canCommit {
						txt.Bold()
					}
				})
				if commitBtn.Clicked() {
					doCommit(false, false)
				}

				pushCommitBtn := ui.Row(c.Key("git-commit-push")).Height(24).Padding(0, 9).
					Center().Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
					BorderWidth(1).BorderColor(p.Border).Transition(theme.HoverTransition())
				if canCommit {
					pushCommitBtn.Background(p.Hover)
					if pushCommitBtn.Hovered() {
						pushCommitBtn.Background(p.CurrentFile)
					}
				} else {
					pushCommitBtn.Background(ui.Transparent)
				}
				pushCommitBtn.Children(func() {
					fg := p.TextDim
					if canCommit {
						fg = p.Text
					}
					ui.Text(c, a.tr("提交并推送", "Commit & Push")).FontSize(11).TextColor(fg).SingleLine()
				})
				if pushCommitBtn.Clicked() {
					doCommit(true, false)
				}

				ui.Box(c).Grow(1)

				moreBtn := ui.Row(c.Key("git-commit-more")).Width(22).Height(22).
					Center().Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
					Label(a.tr("更多提交操作", "More Commit Actions")).
					Transition(theme.HoverTransition())
				if moreBtn.Hovered() {
					moreBtn.Background(p.Hover)
				}
				moreBtn.Children(func() {
					theme.DrawIcon(c, theme.IconChevD, 9.5, p.TextMuted)
				})
				moreBtn.Menu(func(m *ui.Menu) {
					hasMsg := strings.TrimSpace(a.gitCommitMsg) != ""
					if m.Item(a.tr("暂存全部并提交", "Stage All & Commit")).Disabled(!hasMsg).Chosen() {
						doCommit(false, true)
					}
					if m.Item(a.tr("暂存全部并提交推送", "Stage All, Commit & Push")).Disabled(!hasMsg).Chosen() {
						doCommit(true, true)
					}
					m.Separator()
					if m.Item(a.tr("储藏全部更改 (Stash)", "Stash All Changes")).Chosen() {
						a.runGitOp("Git Stash", func(ctx context.Context) error { return a.gitRepo.StashSave(ctx, "") })
					}
					if m.Item(a.tr("查看所有更改 Diff", "View All Changes Diff")).Chosen() {
						a.openAllChangesDiffTab(false)
					}
					if m.Item(a.tr("查看 Git 日志", "Open Git Log")).Chosen() {
						a.openGitLogPanel()
					}
				})
			})
		})
	})
}

func (a *App) generateGitAICommitMessage() {
	if a.gitAIGenRunning || a.gitRepo == nil {
		return
	}
	if a.ai.mgr == nil {
		a.initAI()
	}
	repo := a.gitRepo
	repoDir := a.activeGitRootDir()
	mgr := a.ai.mgr
	backendID := a.activeUtilityAIBackendID()
	a.gitAIGenRunning = true
	a.statusMsg = a.tr("正在使用 AI 分析 Diff 并生成提交说明…", "Generating AI commit message from diff…")

	run := func() (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		diffText, err := repo.RawDiff(ctx, true)
		if err != nil || strings.TrimSpace(diffText) == "" {
			diffText, err = repo.RawDiff(ctx, false)
		}
		if err != nil {
			return "", err
		}
		return ai.GenerateCommitMessage(ctx, mgr, backendID, repoDir, diffText)
	}

	apply := func(msg string, err error) {
		a.gitAIGenRunning = false
		if err != nil {
			a.notifyToast(a.tr("AI 生成提交说明失败", "AI Commit Message Failed"), err.Error(), "error")
			a.statusMsg = err.Error()
			return
		}
		a.gitCommitMsg = msg
		a.statusMsg = a.tr("已生成 AI 提交说明，可检查后直接提交", "Generated AI commit message")
	}

	if a.win == nil {
		msg, err := run()
		apply(msg, err)
		return
	}
	go func() {
		msg, err := run()
		a.win.Update(func() {
			apply(msg, err)
		})
	}()
}
