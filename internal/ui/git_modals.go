package ui

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"gode/internal/git"
	"gode/internal/keymap"
	"gode/internal/theme"
)

// closeAllGitAdvancedModals resets all advanced Git / Worktree modal flags and
// transient preview/reflog state (called on workspace/repo switches).
func (a *App) closeAllGitAdvancedModals() {
	a.gitPullModalOpen = false
	a.gitPushModalOpen = false
	a.gitPushModalLoading = false
	a.gitPushModalPreview = nil
	a.gitPushModalErr = ""
	a.resetGitPushState()
	a.gitStashModalOpen = false
	a.gitStashBranchOpen = false
	a.gitRewordOpen = false
	a.gitReflogOpen = false
	a.gitReflogLoading = false
	a.gitReflogErr = ""
	a.gitReflogEntries = nil
	a.gitUpstreamModalOpen = false
	a.wtLockOpen = false
	a.wtMoveOpen = false
	a.wtRemoveOpen = false
	a.gitConfirmOpen = false
	a.gitConfirmAction = nil
}

// hasGitAdvancedModalOpen reports whether any of the IDEA/Lazygit-inspired
// advanced Git or Worktree modals is currently open.
func (a *App) hasGitAdvancedModalOpen() bool {
	return a.gitPullModalOpen ||
		a.gitPushModalOpen ||
		a.gitStashModalOpen ||
		a.gitStashBranchOpen ||
		a.gitRewordOpen ||
		a.gitReflogOpen ||
		a.gitUpstreamModalOpen ||
		a.wtLockOpen ||
		a.wtMoveOpen ||
		a.wtRemoveOpen ||
		a.gitConfirmOpen
}

// renderAllGitAdvancedModals renders whichever advanced Git / Worktree modals
// are currently open. gitConfirmModal renders last so confirmations opened from
// another modal (such as Reflog hard reset) always appear on top.
func (a *App) renderAllGitAdvancedModals(c *ui.Context, p theme.Palette) {
	if a.gitPullModalOpen {
		a.gitPullStrategyModal(c, p)
	}
	if a.gitPushModalOpen {
		a.gitPushPreviewModal(c, p)
	}
	if a.gitStashModalOpen {
		a.gitStashCreateModal(c, p)
	}
	if a.gitStashBranchOpen {
		a.gitStashBranchModal(c, p)
	}
	if a.gitRewordOpen {
		a.gitRewordModal(c, p)
	}
	if a.gitReflogOpen {
		a.gitReflogModal(c, p)
	}
	if a.gitUpstreamModalOpen {
		a.gitSetUpstreamModal(c, p)
	}
	if a.wtLockOpen {
		a.worktreeLockModal(c, p)
	}
	if a.wtMoveOpen {
		a.worktreeMoveModal(c, p)
	}
	if a.wtRemoveOpen {
		a.worktreeRemoveModal(c, p)
	}
	if a.gitConfirmOpen {
		a.gitConfirmModal(c, p)
	}
}

// triggerGitPull runs a strategy-aware Git pull for targetBranch (empty means
// current HEAD branch), proactively opening the IDEA Update/Pull strategy dialog
// when local and remote branches have diverged, and intercepting both merge
// conflicts and divergent-branch pull errors cleanly.
func (a *App) triggerGitPull(targetBranch string, overrideStrategy git.PullStrategy) {
	if a.gitRepo == nil {
		return
	}
	targetBranch = strings.TrimSpace(targetBranch)
	curBranch := strings.TrimSpace(a.gitStatus.Branch)
	isCur := targetBranch == "" || (curBranch != "" && targetBranch == curBranch)

	strat := git.PullStrategy(strings.ToLower(strings.TrimSpace(string(overrideStrategy))))
	if strat == git.PullStrategyAuto {
		switch a.cfg.EffectiveGitPullStrategy() {
		case "merge":
			strat = git.PullStrategyMerge
		case "rebase":
			strat = git.PullStrategyRebase
		case "ff-only":
			strat = git.PullStrategyFFOnly
		default: // "ask"
			if isCur && a.gitStatus.Ahead > 0 && a.gitStatus.Behind > 0 {
				a.openGitPullStrategyModal(targetBranch, "")
				return
			}
			strat = git.PullStrategyAuto
		}
	}

	label := "Git Pull"
	if !isCur {
		label = a.tr("拉取更新 ", "Update ") + targetBranch
	} else {
		switch strat {
		case git.PullStrategyMerge:
			label = "Git Pull (Merge)"
		case git.PullStrategyRebase:
			label = "Git Pull (Rebase)"
		case git.PullStrategyFFOnly:
			label = "Git Pull (FF-Only)"
		}
	}

	repo := a.gitRepo
	win := a.win
	a.runGitOp(label, func(ctx context.Context) error {
		var err error
		if isCur {
			err = repo.PullWithStrategy(ctx, strat)
		} else {
			err = repo.UpdateBranchWithStrategy(ctx, targetBranch, strat)
		}
		if err != nil {
			st := repo.Status(ctx)
			if len(st.Conflicts) > 0 {
				openConflicts := func() {
					a.gitStatus = st
					a.openConflictsDialog()
				}
				if win != nil {
					win.Update(openConflicts)
				} else {
					openConflicts()
				}
				return fmt.Errorf(a.tr("发现 %d 个冲突文件，请解决冲突", "Found %d conflicted file(s); please resolve conflicts"), len(st.Conflicts))
			}
			if strat == git.PullStrategyAuto && git.IsDivergentPullError(err) {
				if !isCur {
					return fmt.Errorf(
						a.tr("分支 '%s' 与远端已分叉，无法原地快进；请先检出该分支后再合并或变基",
							"Branch '%s' has diverged from upstream and cannot fast-forward in place; checkout the branch first to merge or rebase"),
						targetBranch,
					)
				}
				reason := a.tr(
					"本地与远程分支已分叉，无法自动快进，请选择合并或变基方式。",
					"Local and remote branches have diverged and cannot fast-forward. Choose Merge or Rebase.",
				)
				openModal := func() {
					a.gitStatus = st
					a.openGitPullStrategyModal(targetBranch, reason)
				}
				if win != nil {
					win.Update(openModal)
				} else {
					openModal()
				}
				return fmt.Errorf("%s", a.tr("本地与远程分支已分叉，请在弹窗中选择合并或变基策略", "Local and remote branches diverged; choose Merge or Rebase in the dialog"))
			}
		}
		return err
	})
}

// openGitPullStrategyModal opens the IDEA-style Update / Pull strategy dialog.
func (a *App) openGitPullStrategyModal(targetBranch, reason string) {
	a.gitPullModalOpen = true
	a.gitPullModalTarget = strings.TrimSpace(targetBranch)
	a.gitPullModalReason = strings.TrimSpace(reason)
	a.gitPullModalStrategy = "merge"
	switch a.cfg.EffectiveGitPullStrategy() {
	case "rebase":
		a.gitPullModalStrategy = "rebase"
	case "ff-only":
		a.gitPullModalStrategy = "ff-only"
	}
	a.gitPullModalRemember = false
}

func (a *App) gitPullStrategyModal(c *ui.Context, p theme.Palette) {
	if !a.gitPullModalOpen {
		return
	}
	if a.gitPullModalStrategy != "merge" && a.gitPullModalStrategy != "rebase" && a.gitPullModalStrategy != "ff-only" {
		a.gitPullModalStrategy = "merge"
	}

	wincDialog(c, p, &a.gitPullModalOpen, 460, 0, true, func() {
		ui.Column(c.Key("git-pull-strat-dialog")).FillWidth().Children(func() {
			// Header
			ui.Row(c).Height(40).Padding(0, 14).Gap(8).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				theme.DrawIcon(c, theme.IconPull, 14, p.Accent)
				ui.Text(c, a.tr("拉取更新策略 (Update / Pull)", "Update / Pull Strategy")).
					FontSize(13).Bold().TextColor(p.Text).Grow(1)
				if wincIconBtn(c, p, "pull-strat-close", theme.IconClose, 22, false, false, a.tr("关闭", "Close")) {
					a.gitPullModalOpen = false
				}
			})

			ui.Column(c).Padding(16).Gap(12).FillWidth().Children(func() {
				// Context banner (branch, upstream, ahead/behind or divergent reason)
				target := a.gitPullModalTarget
				if target == "" {
					target = a.gitStatus.Branch
				}
				isCur := a.gitPullModalTarget == "" || a.gitPullModalTarget == a.gitStatus.Branch
				diverged := isCur && a.gitStatus.Ahead > 0 && a.gitStatus.Behind > 0
				bannerBg := p.Accent.Alpha(0.08)
				bannerBorder := p.Accent.Alpha(0.28)
				if diverged || a.gitPullModalReason != "" {
					bannerBg = p.Warning.Alpha(0.10)
					bannerBorder = p.Warning.Alpha(0.35)
				}
				ui.Column(c.Key("pull-strat-banner")).FillWidth().Padding(9, 11).Gap(4).Radius(6).
					Background(bannerBg).BorderWidth(1).BorderColor(bannerBorder).Children(func() {
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
						theme.DrawIcon(c, theme.IconGit, 13, p.Accent)
						if target != "" {
							ui.Text(c, target).FontSize(12).Bold().TextColor(p.Text).SingleLine()
						}
						if isCur && a.gitStatus.Upstream != "" {
							ui.Text(c, "← "+a.gitStatus.Upstream).FontSize(11.5).TextColor(p.TextMuted).SingleLine()
						}
						if isCur && (a.gitStatus.Ahead > 0 || a.gitStatus.Behind > 0) {
							ui.Text(c, fmt.Sprintf(a.tr("本地领先 ↑%d · 远程领先 ↓%d", "Local ↑%d · Remote ↓%d"), a.gitStatus.Ahead, a.gitStatus.Behind)).
								FontSize(11).Bold().TextColor(p.Warning).SingleLine()
						}
					})
					note := a.gitPullModalReason
					if note == "" && diverged {
						note = a.tr("本地提交与远程更新产生分叉，请选择合并或变基策略以完成拉取。", "Local commits and remote updates have diverged. Choose Merge or Rebase to reconcile.")
					}
					if note != "" {
						ui.Text(c, note).FontSize(11).TextColor(p.TextMuted)
					}
				})

				// 3 selectable strategy cards
				type pullCardSpec struct {
					val   string
					title string
					flag  string
					desc  string
				}
				cards := []pullCardSpec{
					{
						val:   "merge",
						title: a.tr("合并远程更改 (Merge)", "Merge Remote Changes"),
						flag:  "--no-rebase",
						desc:  a.tr("保留完整分叉提交历史，生成合并提交（推荐，不改写本地历史）", "Preserve full branch history with a merge commit (recommended, never rewrites local history)"),
					},
					{
						val:   "rebase",
						title: a.tr("变基到远程之上 (Rebase)", "Rebase onto Remote"),
						flag:  "--rebase --autostash",
						desc:  a.tr("将本地提交重放到远程最新提交之上，保持线性历史（自动暂存未提交更改）", "Replay local commits onto latest remote commits for linear history (auto-stashes local edits)"),
					},
					{
						val:   "ff-only",
						title: a.tr("仅快进 (Fast-Forward Only)", "Fast-Forward Only"),
						flag:  "--ff-only",
						desc:  a.tr("仅在无分叉时更新，已分叉时安全中止", "Update only when fast-forward is possible; abort safely if diverged"),
					},
				}

				ui.Column(c.Key("pull-strat-cards")).FillWidth().Gap(7).Children(func() {
					for _, card := range cards {
						item := card
						selected := a.gitPullModalStrategy == item.val
						row := ui.Row(c.Key("pull-card-"+item.val)).FillWidth().Padding(10, 12).Gap(10).
							AlignItems(ui.Start).Radius(6).BorderWidth(1).Cursor(ui.CursorPointer).
							Transition(theme.HoverTransition())
						if selected {
							row.Background(p.Accent.Alpha(0.12)).BorderColor(p.Accent)
						} else if row.Hovered() {
							row.Background(p.Hover).BorderColor(p.PopupBorder)
						} else {
							row.Background(p.CardBg).BorderColor(p.Border)
						}
						row.Children(func() {
							// Radio indicator
							radioBorder := p.Border
							if selected {
								radioBorder = p.Accent
							}
							ui.Row(c).Width(14).Height(14).Shrink(0).Margin(2, 0, 0, 0).Center().
								Radius(7).BorderWidth(1.5).BorderColor(radioBorder).Children(func() {
								if selected {
									ui.Box(c).Width(6).Height(6).Radius(3).Background(p.Accent)
								}
							})
							ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
								ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
									ui.Text(c, item.title).FontSize(12).Bold().TextColor(p.Text).SingleLine()
									ui.Row(c).Height(17).Padding(0, 5).Center().Radius(4).Background(p.Hover).Children(func() {
										ui.Text(c, item.flag).FontSize(10).TextColor(p.TextMuted).SingleLine()
									})
								})
								ui.Text(c, item.desc).FontSize(11).TextColor(p.TextMuted)
							})
						})
						if row.Clicked() {
							a.gitPullModalStrategy = item.val
						}
					}
				})

				// Remember default checkbox
				ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
					ui.Checkbox(c.Key("pull-strat-remember"), &a.gitPullModalRemember,
						a.tr("记住此选择作为默认拉取策略（可在 设置 → Git 中修改）", "Remember as default pull strategy (changeable in Settings → Git)"))
				})

				// Footer buttons
				submit := func() {
					chosen := a.gitPullModalStrategy
					if chosen != "merge" && chosen != "rebase" && chosen != "ff-only" {
						chosen = "merge"
					}
					tgt := a.gitPullModalTarget
					if a.gitPullModalRemember {
						a.cfg.GitPullStrategy = chosen
						a.persistSettings()
					}
					a.gitPullModalOpen = false
					a.triggerGitPull(tgt, git.PullStrategy(chosen))
				}

				ui.Row(c).FillWidth().Justify(ui.End).Gap(8).Padding(4, 0, 0, 0).Children(func() {
					if wincPillBtn(c, p, "pull-strat-cancel", a.tr("取消", "Cancel"), false) {
						a.gitPullModalOpen = false
					}
					if wincPillBtn(c, p, "pull-strat-ok", a.tr("立即拉取 (Pull)", "Pull Now"), true) ||
						(!a.gitConfirmOpen && c.Shortcut(0, ui.KeyEnter)) {
						submit()
					}
				})
			})
		})
	})
}

// pullStrategyMenu populates a context menu or submenu with explicit Git Pull
// reconciliation strategy actions plus the interactive strategy dialog.
func (a *App) pullStrategyMenu(m *ui.Menu, targetBranch string) {
	if m.Item(a.tr("合并拉取 (Merge · --no-rebase)", "Pull with Merge (--no-rebase)")).Chosen() {
		a.branchPickerOpen = false
		a.triggerGitPull(targetBranch, git.PullStrategyMerge)
	}
	if m.Item(a.tr("变基拉取 (Rebase · --rebase --autostash)", "Pull with Rebase (--rebase --autostash)")).Chosen() {
		a.branchPickerOpen = false
		a.triggerGitPull(targetBranch, git.PullStrategyRebase)
	}
	if m.Item(a.tr("仅快进拉取 (FF-Only)", "Pull Fast-Forward Only (--ff-only)")).Chosen() {
		a.branchPickerOpen = false
		a.triggerGitPull(targetBranch, git.PullStrategyFFOnly)
	}
	m.Separator()
	if m.Item(a.tr("选择拉取策略...", "Choose Pull Strategy...")).Chosen() {
		a.branchPickerOpen = false
		a.openGitPullStrategyModal(targetBranch, "")
	}
}

// pushCurrentBranchQuick performs a one-click smart push of the current branch
// (auto-setting `-u <remote> <branch>` if no upstream is configured yet).
func (a *App) pushCurrentBranchQuick() {
	if a.gitRepo == nil {
		return
	}
	if a.eng != nil && a.eng.IsMultiRoot() {
		a.openGitPushDialog("")
		return
	}
	repo := a.gitRepo
	pushedBranch := strings.TrimSpace(a.gitStatus.Branch)
	hasWin := a.win != nil
	a.runGitOp("Git Push", func(ctx context.Context) error {
		err := repo.PushSmart(ctx)
		if err == nil {
			if !hasWin {
				a.onGitBranchPushedForPR(pushedBranch)
			} else {
				a.postUI(func() { a.onGitBranchPushedForPR(pushedBranch) })
			}
		}
		return err
	})
}

type gitPushUIState struct {
	selectedSHA     string
	selectedFile    string
	filesRepo       string
	filesBySHA      map[string][]git.CommitFile
	filesLoadingSHA string
	filesSeq        uint64
}

var (
	gitPushStateMu sync.Mutex
	gitPushStates  = map[*App]*gitPushUIState{}
)

func (a *App) gitPushState() *gitPushUIState {
	gitPushStateMu.Lock()
	defer gitPushStateMu.Unlock()
	st, ok := gitPushStates[a]
	if !ok {
		st = &gitPushUIState{}
		gitPushStates[a] = st
	}
	return st
}

func deleteGitPushState(a *App) {
	gitPushStateMu.Lock()
	delete(gitPushStates, a)
	gitPushStateMu.Unlock()
}

func (a *App) resetGitPushState() {
	gitPushStateMu.Lock()
	st := gitPushStates[a]
	gitPushStateMu.Unlock()
	if st == nil {
		return
	}
	st.selectedSHA = ""
	st.selectedFile = ""
	st.filesRepo = ""
	st.filesBySHA = nil
	st.filesLoadingSHA = ""
	st.filesSeq++
}

func pushPreviewCommitKey(cm git.Commit) string {
	if cm.FullSHA != "" {
		return cm.FullSHA
	}
	return cm.SHA
}

func (a *App) selectPushPreviewCommit(sha string) {
	st := a.gitPushState()
	if st.selectedSHA != sha {
		st.selectedFile = ""
	}
	st.selectedSHA = sha
	if sha == "" || a.gitRepo == nil {
		st.filesLoadingSHA = ""
		return
	}
	activeRoot := filepath.Clean(a.activeGitRootDir())
	if st.filesRepo != activeRoot {
		st.filesRepo = activeRoot
		st.filesBySHA = make(map[string][]git.CommitFile)
	}
	if _, ok := st.filesBySHA[sha]; ok {
		st.filesLoadingSHA = ""
		return
	}
	// Reuse immutable CommitFiles cache from Git Log when already warm.
	if cached, ok := a.gitLogState().lookupCommitFiles(activeRoot, sha); ok {
		if st.filesBySHA == nil {
			st.filesBySHA = make(map[string][]git.CommitFile)
		}
		st.filesBySHA[sha] = cached
		st.filesLoadingSHA = ""
		return
	}
	st.filesSeq++
	seq := st.filesSeq
	repo := a.gitRepo
	if a.win == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		files := repo.CommitFiles(ctx, sha)
		if st.filesBySHA == nil {
			st.filesBySHA = make(map[string][]git.CommitFile)
		}
		st.filesBySHA[sha] = files
		st.filesLoadingSHA = ""
		return
	}
	st.filesLoadingSHA = sha
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		files := repo.CommitFiles(ctx, sha)
		a.postUI(func() {
			if a.gitRepo != repo || !a.gitPushModalOpen || st.filesSeq != seq {
				return
			}
			if st.filesRepo != activeRoot {
				st.filesRepo = activeRoot
				st.filesBySHA = make(map[string][]git.CommitFile)
			}
			if st.filesBySHA == nil {
				st.filesBySHA = make(map[string][]git.CommitFile)
			}
			st.filesBySHA[sha] = files
			if st.filesLoadingSHA == sha {
				st.filesLoadingSHA = ""
			}
		})
	}()
}

// openGitPushDialog opens the IDEA-style 2-pane Push Commits Preview modal and loads
// outgoing commits, remote/upstream metadata, and ahead/behind counts off the UI thread.
func (a *App) openGitPushDialog(targetBranch string) {
	a.loadGitPushPreview(targetBranch, true)
}

// reloadGitPushPreview refreshes the currently open Push Commits Preview modal in place
// (preserving user-selected push flags like --tags and --force-with-lease).
func (a *App) reloadGitPushPreview() {
	if !a.gitPushModalOpen {
		return
	}
	a.loadGitPushPreview(a.gitPushModalBranch, false)
}

func (a *App) loadGitPushPreview(targetBranch string, resetOpts bool) {
	if a.gitRepo == nil {
		return
	}
	branch := strings.TrimSpace(targetBranch)
	a.gitPushModalOpen = true
	a.gitPushModalBranch = branch
	a.gitPushModalErr = ""
	if resetOpts {
		a.gitPushModalPreview = nil
		a.gitPushForceLease = false
		a.gitPushTags = false
		a.gitPushSetUpstream = false
		a.resetGitPushState()
	}

	st := a.gitPushState()
	prevSel := st.selectedSHA

	a.gitPushPreviewSeq++
	seq := a.gitPushPreviewSeq
	repo := a.gitRepo
	load := func() (git.PushPreviewInfo, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		return repo.PushPreview(ctx, branch)
	}

	applyLoaded := func(prev git.PushPreviewInfo) {
		pCopy := prev
		a.gitPushModalPreview = &pCopy
		if resetOpts || !prev.HasUpstream {
			a.gitPushSetUpstream = !prev.HasUpstream
		}
		if len(prev.Commits) == 0 {
			st.selectedSHA = ""
			st.filesLoadingSHA = ""
			return
		}
		nextSel := ""
		if prevSel != "" {
			for _, cm := range prev.Commits {
				if pushPreviewCommitKey(cm) == prevSel || cm.SHA == prevSel {
					nextSel = pushPreviewCommitKey(cm)
					break
				}
			}
		}
		if nextSel == "" {
			nextSel = pushPreviewCommitKey(prev.Commits[0])
		}
		a.selectPushPreviewCommit(nextSel)
	}

	if a.win == nil {
		a.gitPushModalLoading = false
		prev, err := load()
		if err != nil {
			a.gitPushModalErr = err.Error()
			return
		}
		applyLoaded(prev)
		return
	}

	a.gitPushModalLoading = true
	go func() {
		prev, err := load()
		a.postUI(func() {
			if a.gitPushPreviewSeq != seq || !a.gitPushModalOpen || a.gitRepo != repo {
				return
			}
			a.gitPushModalLoading = false
			if err != nil {
				a.gitPushModalErr = err.Error()
				return
			}
			applyLoaded(prev)
		})
	}()
}

func (a *App) gitPushPreviewModal(c *ui.Context, p theme.Palette) {
	if !a.gitPushModalOpen {
		return
	}
	prev := a.gitPushModalPreview
	st := a.gitPushState()

	hasCommits := !a.gitPushModalLoading && a.gitPushModalErr == "" && prev != nil && len(prev.Commits) > 0
	modalW := float32(540)
	if hasCommits {
		modalW = 760
	}

	// Resolve active selected commit in the outgoing commits list.
	selIdx := -1
	var selectedCommit *git.Commit
	if hasCommits {
		for i := range prev.Commits {
			k := pushPreviewCommitKey(prev.Commits[i])
			if k == st.selectedSHA || prev.Commits[i].SHA == st.selectedSHA {
				selIdx = i
				selectedCommit = &prev.Commits[i]
				break
			}
		}
		if selIdx < 0 {
			selIdx = 0
			selectedCommit = &prev.Commits[0]
			a.selectPushPreviewCommit(pushPreviewCommitKey(prev.Commits[0]))
		}
	}

	canSubmit := !a.gitPushModalLoading && a.gitPushModalErr == "" && prev != nil && !prev.Detached && !prev.NoRemote
	submit := func() {
		if !canSubmit {
			return
		}
		opts := git.PushOptions{
			SetUpstream:    a.gitPushSetUpstream,
			ForceWithLease: a.gitPushForceLease,
			PushTags:       a.gitPushTags,
		}
		// If targeting current branch with an existing upstream and not setting upstream,
		// omit Remote/Branch so git push honors custom branch.<name>.merge refspecs.
		curBr := strings.TrimSpace(a.gitStatus.Branch)
		isCurBranch := a.gitPushModalBranch == "" || (curBr != "" && a.gitPushModalBranch == curBr)
		if !isCurBranch || !prev.HasUpstream || opts.SetUpstream {
			opts.Remote = prev.Remote
			opts.Branch = a.gitPushModalBranch
			if opts.Branch == "" {
				opts.Branch = prev.Branch
			}
		}
		label := "Git Push"
		if opts.ForceWithLease {
			label = "Git Push (--force-with-lease)"
		} else if prev.Branch != "" {
			label = a.tr("推送 ", "Push ") + prev.Branch
		}
		pushedBranch := strings.TrimSpace(opts.Branch)
		if pushedBranch == "" {
			pushedBranch = strings.TrimSpace(prev.Branch)
		}
		if pushedBranch == "" {
			pushedBranch = curBr
		}
		a.gitPushModalOpen = false
		repo := a.gitRepo
		hasWin := a.win != nil
		a.runGitOp(label, func(ctx context.Context) error {
			err := repo.PushWithOptions(ctx, opts)
			if err == nil {
				if !hasWin {
					a.onGitBranchPushedForPR(pushedBranch)
				} else {
					a.postUI(func() { a.onGitBranchPushedForPR(pushedBranch) })
				}
			}
			return err
		})
	}

	wincDialog(c, p, &a.gitPushModalOpen, modalW, 0, true, func() {
		root := ui.Column(c.Key("git-push-preview-dialog")).FillWidth().Focusable()
		// Attach keyboard shortcuts INSIDE wincDialog's .Modal() subtree so Enter, ↑/↓,
		// ⌘D, and ⌘R work reliably without being blocked by the modal boundary.
		if !a.gitConfirmOpen {
			if root.OverlayShortcut(0, ui.KeyUp) {
				if hasCommits && selIdx > 0 {
					a.selectPushPreviewCommit(pushPreviewCommitKey(prev.Commits[selIdx-1]))
				}
			} else if root.OverlayShortcut(0, ui.KeyDown) {
				if hasCommits && selIdx >= 0 && selIdx+1 < len(prev.Commits) {
					a.selectPushPreviewCommit(pushPreviewCommitKey(prev.Commits[selIdx+1]))
				}
			} else if root.OverlayShortcut(ui.Cmd, ui.KeyD) {
				if selectedCommit != nil && st.filesBySHA != nil {
					cm := *selectedCommit
					selKey := pushPreviewCommitKey(cm)
					if files := st.filesBySHA[selKey]; len(files) > 0 {
						targetFile := files[0]
						if st.selectedFile != "" {
							for _, cf := range files {
								if cf.RelPath == st.selectedFile {
									targetFile = cf
									break
								}
							}
						}
						parent := ""
						if len(cm.Parents) > 0 {
							parent = cm.Parents[0]
						}
						a.gitPushModalOpen = false
						a.openCommitFileDiffTabPinned(cm.FullSHA, cm.SHA, parent, cm.Subject, targetFile.RelPath, targetFile.OldPath)
					}
				}
			} else if root.OverlayShortcut(ui.Cmd, ui.KeyR) {
				a.reloadGitPushPreview()
			} else if canSubmit && !a.gitPushForceLease &&
				(root.OverlayShortcut(0, ui.KeyEnter) || root.OverlayShortcut(ui.Cmd, ui.KeyEnter)) {
				submit()
			}
		}

		root.Children(func() {
			// Header
			ui.Row(c).Height(42).Padding(0, 14).Gap(8).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				theme.DrawIcon(c, theme.IconPush, 14, p.Accent)
				ui.Text(c, a.tr("推送提交预览 (Push Commits)", "Push Commits Preview")).
					FontSize(13).Bold().TextColor(p.Text).Shrink(0)
				if a.eng != nil && a.eng.IsMultiRoot() {
					ui.Text(c, a.gitTargetName()).Bold().FontSize(12).TextColor(p.Accent).MaxWidth(150).SingleLine().Ellipsis("…").Tooltip(a.activeGitRoot)
				}
				ui.Box(c).Grow(1)
				if prev != nil {
					if prev.Detached {
						ui.Row(c).Height(20).Padding(0, 7).Center().Radius(4).Background(p.Warning.Alpha(0.16)).Children(func() {
							ui.Text(c, "HEAD (Detached)").FontSize(10.5).Bold().TextColor(p.Warning).SingleLine()
						})
					} else {
						dst := prev.Upstream
						if !prev.HasUpstream {
							dst = prev.Remote + "/" + prev.Branch + a.tr(" (新建上游 -u)", " (new upstream -u)")
						}
						ui.Row(c).Height(20).Padding(0, 7).Center().Radius(4).Background(p.Accent.Alpha(0.14)).Children(func() {
							ui.Text(c, prev.Branch+" → "+dst).FontSize(10.5).Bold().TextColor(p.Accent).MaxWidth(300).SingleLine().Ellipsis("…")
						})
					}
				}
				if wincIconBtn(c, p, "push-prev-refresh", theme.IconRefresh, 22, false, false, a.tr("刷新预览 (⌘R)", "Refresh preview (⌘R)")) {
					a.reloadGitPushPreview()
				}
				if wincIconBtn(c, p, "push-prev-close", theme.IconClose, 22, false, false, a.tr("关闭", "Close")) {
					a.gitPushModalOpen = false
				}
			})

			ui.Column(c).Padding(16).Gap(10).FillWidth().Children(func() {
				switch {
				case a.gitPushModalLoading:
					ui.Row(c).FillWidth().Height(120).Center().Gap(8).Children(func() {
						wincSpinner(c, 16, p.Accent)
						ui.Text(c, a.tr("正在计算待推送提交...", "Loading outgoing commits...")).FontSize(12).TextColor(p.TextMuted)
					})

				case a.gitPushModalErr != "":
					ui.Row(c).FillWidth().Padding(10, 12).Gap(8).Radius(6).AlignItems(ui.Center).
						Background(p.Error.Alpha(0.12)).BorderWidth(1).BorderColor(p.Error.Alpha(0.35)).Children(func() {
						theme.DrawIcon(c, theme.IconErrorCircle, 15, p.Error)
						ui.Text(c, a.gitPushModalErr).FontSize(11.5).TextColor(p.Error).Grow(1).MinWidth(0)
					})

				case prev != nil:
					if prev.Detached {
						ui.Row(c).FillWidth().Padding(10, 12).Gap(8).Radius(6).AlignItems(ui.Center).
							Background(p.Warning.Alpha(0.12)).BorderWidth(1).BorderColor(p.Warning.Alpha(0.38)).Children(func() {
							theme.DrawIcon(c, theme.IconAlert, 15, p.Warning)
							ui.Text(c, a.tr("当前处于游离 HEAD 状态，无法直接推送；请先创建或切换到本地分支。", "Currently in detached HEAD state; create or checkout a local branch before pushing.")).
								FontSize(11.5).TextColor(p.Warning).Grow(1).MinWidth(0)
						})
					} else if prev.NoRemote {
						ui.Row(c).FillWidth().Padding(10, 12).Gap(8).Radius(6).AlignItems(ui.Center).
							Background(p.Warning.Alpha(0.12)).BorderWidth(1).BorderColor(p.Warning.Alpha(0.38)).Children(func() {
							theme.DrawIcon(c, theme.IconAlert, 15, p.Warning)
							ui.Text(c, a.tr("当前仓库尚未配置任何远程仓库（git remote 为空），请先添加 remote 后再推送。", "No Git remote is configured for this repository. Add a remote before pushing.")).
								FontSize(11.5).TextColor(p.Warning).Grow(1).MinWidth(0)
						})
					} else if prev.Behind > 0 {
						ui.Column(c).FillWidth().Padding(10, 12).Gap(6).Radius(6).
							Background(p.Warning.Alpha(0.12)).BorderWidth(1).BorderColor(p.Warning.Alpha(0.38)).Children(func() {
							ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Start).Children(func() {
								theme.DrawIcon(c, theme.IconAlert, 15, p.Warning)
								ui.Text(c, fmt.Sprintf(
									a.tr("远程领先 ↓%d 个提交，普通推送可能被拒绝；建议先拉取更新，或仅在确认改写历史后使用 Force with Lease。",
										"Remote is ahead by ↓%d commit(s); normal push may be rejected. Pull first, or use Force with Lease only if rewriting history intentionally."),
									prev.Behind,
								)).FontSize(11.5).TextColor(p.Warning).Grow(1).MinWidth(0)
							})
							isCurPrev := prev.Branch == "" || (strings.TrimSpace(a.gitStatus.Branch) != "" && prev.Branch == strings.TrimSpace(a.gitStatus.Branch))
							if isCurPrev {
								ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
									if wincPillBtn(c, p, "push-prev-pull-first", a.tr("先去拉取 (Pull)...", "Pull First..."), false) {
										br := prev.Branch
										a.gitPushModalOpen = false
										a.openGitPullStrategyModal(br, "")
									}
								})
							}
						})
					}

					if !hasCommits {
						// Compact empty outgoing commits panel
						ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, a.tr("待推送提交", "Outgoing Commits")).FontSize(11.5).Bold().TextColor(p.TextMuted)
							if prev.Behind > 0 {
								ui.Row(c).Height(17).Padding(0, 6).Center().Radius(8).Background(p.Warning.Alpha(0.16)).Children(func() {
									ui.Textf(c, "↓%d", prev.Behind).FontSize(10).Bold().TextColor(p.Warning).SingleLine()
								})
							}
						})
						ui.Column(c).FillWidth().Padding(22, 12).Center().Gap(4).
							Background(p.CardBg).Radius(6).BorderWidth(1).BorderColor(p.Border).Children(func() {
							ui.Text(c, a.tr("当前分支没有待推送的提交", "No outgoing commits to push on this branch")).
								FontSize(12).TextColor(p.TextMuted)
							if a.gitPushTags {
								ui.Text(c, a.tr("已勾选推送本地标签，仍可执行推送。", "Local tags are selected and will still be pushed.")).
									FontSize(11).TextColor(p.TextDim)
							}
						})
					} else {
						// IDEA-style 2-pane interactive preview: Left = Outgoing Commits, Right = Selected Commit Files
						ui.Row(c.Key("push-prev-2pane")).FillWidth().Height(268).
							Background(p.CardBg).Radius(6).BorderWidth(1).BorderColor(p.Border).Clip().Children(func() {
							// LEFT PANE: Outgoing commits
							ui.Column(c.Key("push-prev-left")).Grow(1.15).MinWidth(0).FillHeight().
								BorderWidth(0, 1, 0, 0).BorderColor(p.Border).Children(func() {
								ui.Row(c).Height(28).Shrink(0).FillWidth().Padding(0, 10).Gap(6).AlignItems(ui.Center).
									Background(p.GroupBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
									ui.Text(c, a.tr("待推送提交", "Outgoing Commits")).FontSize(11).Bold().TextColor(p.TextMuted).SingleLine()
									if prev.Ahead > 0 {
										ui.Row(c).Height(16).Padding(0, 6).Center().Radius(8).Background(p.GitAdd.Alpha(0.16)).Children(func() {
											ui.Textf(c, "↑%d", prev.Ahead).FontSize(9.5).Bold().TextColor(p.GitAdd).FontFeatures("tnum").SingleLine()
										})
									}
									if prev.Behind > 0 {
										ui.Row(c).Height(16).Padding(0, 6).Center().Radius(8).Background(p.Warning.Alpha(0.16)).Children(func() {
											ui.Textf(c, "↓%d", prev.Behind).FontSize(9.5).Bold().TextColor(p.Warning).FontFeatures("tnum").SingleLine()
										})
									}
									ui.Box(c).Grow(1)
									ui.Text(c, a.tr("↑↓ 切换 · 双击看差异", "↑↓ select · dbl-click diff")).FontSize(10).TextColor(p.TextDim).SingleLine()
								})

								ui.Scroll(c.Key("push-commits-scroll")).Grow(1).MinHeight(0).FillWidth().Children(func() {
									ui.Column(c).FillWidth().Padding(4, 4).Gap(1).Children(func() {
										for i, item := range prev.Commits {
											cm := item
											key := pushPreviewCommitKey(cm)
											selected := i == selIdx
											row := ui.Row(c.Key(fmt.Sprintf("push-cm:%s:%d", cm.SHA, i))).FillWidth().Height(30).
												Padding(0, 8).Gap(7).AlignItems(ui.Center).Radius(theme.RadiusRow).
												Cursor(ui.CursorPointer).Tooltip(cm.Subject + " (" + cm.Author + ", " + cm.TimeAgo + ")").
												Transition(theme.HoverTransition())
											if selected {
												row.Background(p.Accent.Alpha(0.16))
											} else if row.Hovered() {
												row.Background(p.Hover)
											}
											row.Children(func() {
												if selected {
													ui.Box(c).Width(2).Height(16).Radius(1).Background(p.Accent).Shrink(0)
												} else {
													ui.Box(c).Width(2).Height(16).Shrink(0)
												}
												ui.Text(c, cm.SHA).FontSize(10.5).Bold().TextColor(p.Accent).Width(56).Shrink(0).SingleLine()
												ui.Text(c, cm.Subject).FontSize(11.5).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
												ui.Text(c, cm.Author).FontSize(10).TextColor(p.TextMuted).MaxWidth(78).Shrink(0).SingleLine().Ellipsis("…")
												ui.Text(c, cm.TimeAgo).FontSize(9.5).TextColor(p.TextDim).Shrink(0).SingleLine()
											})
											if row.DoubleClicked() {
												firstParent := ""
												if len(cm.Parents) > 0 {
													firstParent = cm.Parents[0]
												}
												a.gitPushModalOpen = false
												a.openCommitDiffTab(cm.FullSHA, cm.SHA, firstParent, cm.Subject)
											} else if row.Clicked() {
												a.selectPushPreviewCommit(key)
											}
										}
										if prev.Ahead > len(prev.Commits) {
											ui.Row(c).FillWidth().Padding(6, 10).Center().Children(func() {
												ui.Textf(c, a.tr("... 以及另外 %d 个待推送提交", "... and %d more outgoing commit(s)"), prev.Ahead-len(prev.Commits)).
													FontSize(10.5).TextColor(p.TextDim)
											})
										}
									})
								})
							})

							// RIGHT PANE: Changed files of selected outgoing commit
							ui.Column(c.Key("push-prev-right")).Width(292).Shrink(0).FillHeight().Children(func() {
								selKey := ""
								firstParent := ""
								if selectedCommit != nil {
									selKey = pushPreviewCommitKey(*selectedCommit)
									if len(selectedCommit.Parents) > 0 {
										firstParent = selectedCommit.Parents[0]
									}
								}
								var files []git.CommitFile
								if selKey != "" && st.filesBySHA != nil {
									files = st.filesBySHA[selKey]
								}
								filesLoading := selKey != "" && st.filesLoadingSHA == selKey

								ui.Row(c).Height(28).Shrink(0).FillWidth().Padding(0, 10).Gap(5).AlignItems(ui.Center).
									Background(p.GroupBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
									ui.Text(c, a.tr("变更文件", "Changed Files")).FontSize(11).Bold().TextColor(p.TextMuted).SingleLine()
									if !filesLoading && selectedCommit != nil {
										ui.Row(c).Height(15).Padding(0, 5).Center().Radius(7.5).Background(p.Hover).Shrink(0).Children(func() {
											ui.Textf(c, "%d", len(files)).FontSize(9.5).Bold().TextColor(p.TextMuted).FontFeatures("tnum")
										})
									}
									ui.Box(c).Grow(1)
									if selectedCommit != nil && len(files) > 0 {
										cm := *selectedCommit
										parent := firstParent
										if diffMicroTextBtn(c, p, "push-prev-all-diff:"+cm.SHA, a.tr("全部差异", "All Diff"), false, a.tr("打开此提交的全部文件差异", "Open full diff for this commit")) {
											a.gitPushModalOpen = false
											a.openCommitDiffTab(cm.FullSHA, cm.SHA, parent, cm.Subject)
										}
									}
								})

								if filesLoading {
									ui.Row(c).Grow(1).FillWidth().Center().Gap(6).Children(func() {
										wincSpinner(c, 13, p.Accent)
										ui.Text(c, a.tr("加载变更文件...", "Loading changed files...")).FontSize(11).TextColor(p.TextMuted)
									})
								} else if len(files) == 0 {
									ui.Column(c).Grow(1).FillWidth().Center().Padding(12).Children(func() {
										ui.Text(c, a.tr("此提交无文件变更", "No file changes in this commit")).
											FontSize(11).TextColor(p.TextDim)
									})
								} else {
									ui.Scroll(c.Key("push-files-scroll:" + selKey)).Grow(1).MinHeight(0).FillWidth().Children(func() {
										ui.Column(c).FillWidth().Padding(4, 5).Gap(1).Children(func() {
											cm := *selectedCommit
											parent := firstParent
											for _, cf := range files {
												f := cf
												base := filepath.Base(f.RelPath)
												dir := formatCompactParentDir(filepath.Dir(f.RelPath))
												tip := f.RelPath
												if f.OldPath != "" && f.OldPath != f.RelPath {
													tip = f.OldPath + " → " + f.RelPath
												}
												tip += " · " + a.tr("双击打开 Diff (⌘D)", "Double-click for Diff (⌘D)")
												fileSelected := st.selectedFile == f.RelPath
												r := ui.Row(c.Key("push-cf:"+cm.SHA+":"+f.RelPath)).FillWidth().Height(24).
													Padding(0, 6).Gap(5).AlignItems(ui.Center).Radius(theme.RadiusRow).
													Cursor(ui.CursorPointer).Tooltip(tip).Transition(theme.HoverTransition())
												if fileSelected {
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
													ui.Text(c, base).FontSize(11).TextColor(p.Text).Shrink(1).MinWidth(32).SingleLine().Ellipsis("…")
													if dir != "" {
														ui.Text(c, dir).FontSize(10).TextColor(p.TextDim).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
													} else {
														ui.Box(c).Grow(1)
													}
													if f.Binary {
														ui.Text(c, "BIN").FontSize(9.5).Bold().TextColor(p.TextDim).SingleLine()
													} else {
														if f.Added > 0 {
															ui.Textf(c, "+%d", f.Added).FontSize(9.5).Bold().TextColor(p.GitAdd).FontFeatures("tnum").SingleLine()
														}
														if f.Deleted > 0 {
															ui.Textf(c, "-%d", f.Deleted).FontSize(9.5).Bold().TextColor(p.GitDel).FontFeatures("tnum").SingleLine()
														}
													}
													ui.Row(c).Width(13).Center().Children(func() {
														ui.Text(c, f.Status).FontSize(9.5).Bold().TextColor(col)
													})
												})
												r.ContextMenu(func(m *ui.Menu) {
													rel := f.RelPath
													oldP := f.OldPath
													if m.Item(a.tr("查看此文件差异 (Diff)", "View File Diff")).Chosen() {
														a.gitPushModalOpen = false
														a.openCommitFileDiffTabPinned(cm.FullSHA, cm.SHA, parent, cm.Subject, rel, oldP)
													}
													if m.Item(a.tr("查看整次提交差异 (All Diff)", "View Full Commit Diff")).Chosen() {
														a.gitPushModalOpen = false
														a.openCommitDiffTab(cm.FullSHA, cm.SHA, parent, cm.Subject)
													}
													m.Separator()
													if m.Item(a.tr("复制相对路径", "Copy Relative Path")).Chosen() {
														c.WriteClipboard(rel)
														a.notifyToast(a.tr("已复制路径", "Path Copied"), rel, "info")
													}
												})
												if r.DoubleClicked() {
													a.gitPushModalOpen = false
													a.openCommitFileDiffTabPinned(cm.FullSHA, cm.SHA, parent, cm.Subject, f.RelPath, f.OldPath)
												} else if r.Clicked() {
													st.selectedFile = f.RelPath
												}
											}
										})
									})
								}
							})
						})
					}

					// Push options
					ui.Column(c.Key("push-options")).FillWidth().Gap(6).Padding(2, 0, 0, 0).Children(func() {
						ui.Row(c).FillWidth().Gap(16).AlignItems(ui.Center).Wrap().Children(func() {
							ui.Checkbox(c.Key("push-opt-tags"), &a.gitPushTags,
								a.tr("推送所有本地标签 (--tags)", "Push all local tags (--tags)"))
							ui.Checkbox(c.Key("push-opt-force"), &a.gitPushForceLease,
								a.tr("强制推送保护 (--force-with-lease)", "Force push with lease (--force-with-lease)"))
						})
						if !prev.HasUpstream && !prev.Detached {
							ui.Checkbox(c.Key("push-opt-upstream"), &a.gitPushSetUpstream,
								a.tr("自动设置远程上游跟踪 (-u)", "Set upstream tracking branch (-u)"))
						}
						if a.gitPushForceLease {
							ui.Row(c).FillWidth().Padding(8, 10).Gap(7).Radius(6).AlignItems(ui.Center).
								Background(p.Error.Alpha(0.11)).BorderWidth(1).BorderColor(p.Error.Alpha(0.35)).Children(func() {
								theme.DrawIcon(c, theme.IconAlert, 14, p.Error)
								ui.Text(c, a.tr("注意：--force-with-lease 将覆盖远程分支历史（若远端有未拉取的新提交会安全拒绝，避免误覆他人工作）。",
									"Caution: --force-with-lease overwrites remote branch history (safely refuses if remote received new commits you haven't fetched).")).
									FontSize(11).TextColor(p.Error).Grow(1).MinWidth(0)
							})
						}
					})
				}

				// Footer
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Padding(4, 0, 0, 0).Children(func() {
					if canSubmit && !a.gitPushForceLease {
						hint := a.tr("Enter 推送 · ⌘R 刷新", "Enter push · ⌘R refresh")
						if hasCommits {
							hint = a.tr("Enter 推送 · ⌘R 刷新 · 双击文件或 ⌘D 对比差异", "Enter push · ⌘R refresh · double-click file or ⌘D for diff")
						}
						ui.Text(c, hint).FontSize(10.5).TextColor(p.TextDim).SingleLine()
					}
					ui.Box(c).Grow(1)
					if wincPillBtn(c, p, "push-prev-cancel", a.tr("取消", "Cancel"), false) {
						a.gitPushModalOpen = false
					}
					if canSubmit {
						if a.gitPushForceLease {
							if wincDangerBtn(c, p, "push-prev-ok-force", a.tr("强制推送 (Force with Lease)", "Force Push (with Lease)")) {
								submit()
							}
						} else if wincPillBtn(c, p, "push-prev-ok", a.tr("推送 (Push)", "Push"), true) {
							submit()
						}
					}
				})
			})
		})
	})
}

// openGitStashDialog opens the named Stash creation dialog with granular options.
func (a *App) openGitStashDialog() {
	if a.gitRepo == nil {
		return
	}
	a.gitStashModalOpen = true
	a.gitStashMsg = ""
	a.gitStashUntracked = true
	a.gitStashStagedOnly = false
	a.gitStashKeepIndex = false
}

func (a *App) gitStashCreateModal(c *ui.Context, p theme.Palette) {
	if !a.gitStashModalOpen {
		return
	}
	wincDialog(c, p, &a.gitStashModalOpen, 430, 0, true, func() {
		ui.Column(c.Key("git-stash-dialog")).FillWidth().Children(func() {
			ui.Row(c).Height(40).Padding(0, 14).Gap(8).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				theme.DrawIcon(c, theme.IconStash, 14, p.Accent)
				ui.Text(c, a.tr("命名储藏 (Stash Changes)", "Stash Changes")).
					FontSize(13).Bold().TextColor(p.Text).Grow(1)
				if wincIconBtn(c, p, "git-stash-close", theme.IconClose, 22, false, false, a.tr("关闭", "Close")) {
					a.gitStashModalOpen = false
				}
			})

			ui.Column(c).Padding(16).Gap(12).FillWidth().Children(func() {
				submit := func() {
					opts := git.StashSaveOptions{
						Message:          strings.TrimSpace(a.gitStashMsg),
						IncludeUntracked: a.gitStashUntracked,
						StagedOnly:       a.gitStashStagedOnly,
						KeepIndex:        a.gitStashKeepIndex,
					}
					a.gitStashModalOpen = false
					repo := a.gitRepo
					a.runGitOp("Git Stash", func(ctx context.Context) error {
						return repo.StashSaveWithOptions(ctx, opts)
					})
				}

				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Text(c, a.tr("储藏说明 (Message)", "Stash Message")).FontSize(11.5).TextColor(p.TextMuted)
					inp := ui.TextInput(c.Key("git-stash-msg-input"), &a.gitStashMsg).FillWidth().AutoFocus().
						Placeholder(a.tr("可选：例如 WIP: 重构登录校验", "Optional: e.g. WIP: refactor auth"))
					if inp.Submitted() {
						submit()
					}
				})

				ui.Column(c.Key("git-stash-opts")).FillWidth().Gap(7).Children(func() {
					ui.Checkbox(c.Key("git-stash-untracked"), &a.gitStashUntracked,
						a.tr("包含未跟踪文件 (-u)", "Include untracked files (-u)")).
						Disabled(a.gitStashStagedOnly)
					ui.Checkbox(c.Key("git-stash-staged"), &a.gitStashStagedOnly,
						a.tr("仅储藏已暂存更改 (--staged)", "Stash staged changes only (--staged)"))
					ui.Checkbox(c.Key("git-stash-keep"), &a.gitStashKeepIndex,
						a.tr("保留暂存区不动 (--keep-index)", "Keep index (--keep-index)")).
						Disabled(a.gitStashStagedOnly)
				})

				if a.gitStashStagedOnly {
					ui.Text(c, a.tr("提示：仅储藏暂存区修改，工作区未暂存改动与未跟踪文件将保持不变。",
						"Note: only staged changes are stashed; unstaged and untracked files remain untouched.")).
						FontSize(11).TextColor(p.TextMuted)
				}

				ui.Row(c).FillWidth().Justify(ui.End).Gap(8).Padding(4, 0, 0, 0).Children(func() {
					if wincPillBtn(c, p, "git-stash-cancel", a.tr("取消", "Cancel"), false) {
						a.gitStashModalOpen = false
					}
					if wincPillBtn(c, p, "git-stash-ok", a.tr("创建储藏 (Stash)", "Stash"), true) {
						submit()
					}
				})
			})
		})
	})
}

// openGitStashCreateBranchModal opens the compact modal to turn a stash entry
// into a new branch via `git stash branch`.
func (a *App) openGitStashCreateBranchModal(stashID string) {
	if a.gitRepo == nil {
		return
	}
	id := strings.TrimSpace(stashID)
	if id == "" {
		id = "stash@{0}"
	}
	a.gitStashBranchOpen = true
	a.gitStashBranchID = id
	a.gitStashBranchName = ""
}

func (a *App) gitStashBranchModal(c *ui.Context, p theme.Palette) {
	if !a.gitStashBranchOpen {
		return
	}
	wincFloatingCard(c, p, &a.gitStashBranchOpen, 380, func() {
		ui.Column(c.Key("git-stash-br-card")).FillWidth().Padding(14).Gap(10).Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				theme.DrawIcon(c, theme.IconGit, 14, p.Accent)
				ui.Text(c, a.tr("从储藏新建分支", "Create Branch from Stash")).FontSize(13).Bold().TextColor(p.Text).Grow(1)
				if wincIconBtn(c, p, "stash-br-close", theme.IconClose, 20, false, false, a.tr("关闭", "Close")) {
					a.gitStashBranchOpen = false
				}
			})

			ui.Text(c, fmt.Sprintf(a.tr("来源储藏: %s（将在其原始提交上创建分支并应用后删除该储藏）", "Source: %s (creates branch at original commit, applies stash, and drops it)"), a.gitStashBranchID)).
				FontSize(11).TextColor(p.TextMuted)

			submit := func() {
				name := strings.TrimSpace(a.gitStashBranchName)
				if name == "" {
					a.statusMsg = a.tr("请输入新分支名称", "Please enter a branch name")
					return
				}
				id := a.gitStashBranchID
				a.gitStashBranchOpen = false
				repo := a.gitRepo
				a.runGitConflictAwareOp("Stash Branch "+name, func(ctx context.Context) error {
					return repo.StashCreateBranch(ctx, name, id)
				})
			}

			inp := ui.TextInput(c.Key("stash-br-input"), &a.gitStashBranchName).FillWidth().AutoFocus().
				Placeholder(a.tr("输入新分支名称（如 feat/from-stash）", "New branch name (e.g. feat/from-stash)"))
			if inp.Submitted() {
				submit()
			}

			ui.Row(c).FillWidth().Justify(ui.End).Gap(6).Children(func() {
				if wincPillBtn(c, p, "stash-br-cancel", a.tr("取消", "Cancel"), false) {
					a.gitStashBranchOpen = false
				}
				if wincPillBtn(c, p, "stash-br-ok", a.tr("创建分支", "Create Branch"), true) {
					submit()
				}
			})
		})
	})
}

func (a *App) isHeadCommit(sha, shortSHA string) bool {
	for _, cm := range a.gitCommits {
		if (sha != "" && cm.FullSHA == sha) || (shortSHA != "" && cm.SHA == shortSHA) {
			for _, dec := range cm.Decorations {
				if dec.IsHead || dec.Kind == "head" {
					return true
				}
			}
			return false
		}
	}
	return false
}

// openGitRewordModal opens the multi-line Commit Reword modal prefilled with
// subject and optional body.
func (a *App) openGitRewordModal(sha, shortSHA, subject, body string) {
	sha = strings.TrimSpace(sha)
	if sha == "" || a.gitRepo == nil {
		return
	}
	short := strings.TrimSpace(shortSHA)
	if short == "" {
		if len(sha) > 7 {
			short = sha[:7]
		} else {
			short = sha
		}
	}
	msg := strings.TrimSpace(subject)
	if b := strings.TrimSpace(body); b != "" {
		if msg != "" {
			msg += "\n\n" + b
		} else {
			msg = b
		}
	}
	a.gitRewordOpen = true
	a.gitRewordSHA = sha
	a.gitRewordShortSHA = short
	a.gitRewordMsg = msg
}

func (a *App) gitRewordModal(c *ui.Context, p theme.Palette) {
	if !a.gitRewordOpen {
		return
	}
	isHead := a.isHeadCommit(a.gitRewordSHA, a.gitRewordShortSHA)

	wincDialog(c, p, &a.gitRewordOpen, 460, 0, true, func() {
		ui.Column(c.Key("git-reword-dialog")).FillWidth().Children(func() {
			ui.Row(c).Height(40).Padding(0, 14).Gap(8).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Text(c, a.tr("修改提交说明 (Reword)", "Reword Commit Message")).
					FontSize(13).Bold().TextColor(p.Text).Shrink(0)
				ui.Row(c).Height(19).Padding(0, 6).Center().Radius(4).Background(p.Accent.Alpha(0.14)).Children(func() {
					ui.Text(c, a.gitRewordShortSHA).FontSize(10.5).Bold().TextColor(p.Accent).SingleLine()
				})
				ui.Box(c).Grow(1)
				if wincIconBtn(c, p, "git-reword-close", theme.IconClose, 22, false, false, a.tr("关闭", "Close")) {
					a.gitRewordOpen = false
				}
			})

			ui.Column(c).Padding(16).Gap(10).FillWidth().Children(func() {
				if !isHead {
					ui.Row(c).FillWidth().Padding(8, 10).Gap(7).Radius(6).AlignItems(ui.Center).
						Background(p.Warning.Alpha(0.10)).BorderWidth(1).BorderColor(p.Warning.Alpha(0.32)).Children(func() {
						theme.DrawIcon(c, theme.IconInfo, 14, p.Warning)
						ui.Text(c, a.tr("将通过变基改写该提交说明，本地未提交更改会自动暂存恢复。",
							"This commit will be reworded via rebase; uncommitted local changes will be auto-stashed and restored.")).
							FontSize(11).TextColor(p.Warning).Grow(1).MinWidth(0)
					})
				}

				submit := func() {
					msg := strings.TrimSpace(a.gitRewordMsg)
					if msg == "" {
						a.statusMsg = a.tr("提交说明不能为空", "Commit message cannot be empty")
						return
					}
					sha := a.gitRewordSHA
					short := a.gitRewordShortSHA
					a.gitRewordOpen = false
					repo := a.gitRepo
					a.runGitConflictAwareOp(a.tr("修改提交说明 ", "Reword ")+short, func(ctx context.Context) error {
						return repo.RewordCommit(ctx, sha, msg)
					})
				}

				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Text(c, a.tr("完整提交说明（第一行为标题，空一行后可填写正文）", "Full commit message (summary on first line, optional body after blank line)")).
						FontSize(11).TextColor(p.TextMuted)
					ui.Box(c).FillWidth().Height(132).Background(p.CardBg).Radius(6).
						BorderWidth(1).BorderColor(p.Border).Padding(6, 8).Children(func() {
						ta := ui.TextArea(c.Key("git-reword-msg"), &a.gitRewordMsg).Fill().AutoFocus().
							Background(ui.Transparent).BorderWidth(0).
							Placeholder(a.tr("输入新的提交说明...", "Enter new commit message..."))
						if ta.Focused() && c.Shortcut(ui.Cmd, ui.KeyEnter) {
							submit()
						}
					})
				})

				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Padding(2, 0, 0, 0).Children(func() {
					ui.Text(c, fmt.Sprintf(a.tr("%s 保存", "%s to save"), keymap.DisplayStroke("⌘↵"))).
						FontSize(10.5).TextColor(p.TextDim).Grow(1)
					if wincPillBtn(c, p, "git-reword-cancel", a.tr("取消", "Cancel"), false) {
						a.gitRewordOpen = false
					}
					if wincPillBtn(c, p, "git-reword-ok", a.tr("保存修改 (Reword)", "Save Message"), true) {
						submit()
					}
				})
			})
		})
	})
}

// openGitReflogModal opens the Git Reflog recovery modal and loads recent HEAD
// operation history off the UI thread.
func (a *App) openGitReflogModal() {
	if a.gitRepo == nil {
		return
	}
	a.gitReflogOpen = true
	a.gitReflogQuery = ""
	a.gitReflogSelected = 0
	a.reloadGitReflog()
}

func (a *App) reloadGitReflog() {
	if a.gitRepo == nil {
		return
	}
	a.gitReflogErr = ""
	a.gitReflogLoadSeq++
	seq := a.gitReflogLoadSeq
	repo := a.gitRepo
	load := func() ([]git.ReflogEntry, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return repo.Reflog(ctx, 80)
	}

	if a.win == nil {
		a.gitReflogLoading = false
		entries, err := load()
		if err != nil {
			a.gitReflogErr = err.Error()
			a.statusMsg = a.tr("加载 Reflog 失败: ", "Failed to load Reflog: ") + err.Error()
			return
		}
		a.gitReflogEntries = entries
		a.gitReflogSelected = 0
		return
	}

	a.gitReflogLoading = true
	win := a.win
	go func() {
		entries, err := load()
		win.Update(func() {
			if a.gitReflogLoadSeq != seq || !a.gitReflogOpen || a.gitRepo != repo {
				return
			}
			a.gitReflogLoading = false
			if err != nil {
				a.gitReflogErr = err.Error()
				a.statusMsg = a.tr("加载 Reflog 失败: ", "Failed to load Reflog: ") + err.Error()
				return
			}
			a.gitReflogEntries = entries
			if a.gitReflogSelected >= len(entries) {
				a.gitReflogSelected = 0
			}
		})
	}()
}

func reflogActionColor(action string, p theme.Palette) ui.Color {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "commit":
		return p.GitAdd
	case "checkout":
		return p.Accent
	case "reset", "rebase":
		return p.Warning
	case "merge", "pull":
		return p.AIViolet
	default:
		return p.TextMuted
	}
}

func (a *App) gitReflogModal(c *ui.Context, p theme.Palette) {
	if !a.gitReflogOpen {
		return
	}

	q := strings.ToLower(strings.TrimSpace(a.gitReflogQuery))
	filtered := a.gitReflogEntries
	if q != "" {
		filtered = make([]git.ReflogEntry, 0, len(a.gitReflogEntries))
		for _, e := range a.gitReflogEntries {
			if strings.Contains(strings.ToLower(e.Selector), q) ||
				strings.Contains(strings.ToLower(e.SHA), q) ||
				strings.Contains(strings.ToLower(e.FullSHA), q) ||
				strings.Contains(strings.ToLower(e.Action), q) ||
				strings.Contains(strings.ToLower(e.Message), q) {
				filtered = append(filtered, e)
			}
		}
	}
	if len(filtered) == 0 {
		a.gitReflogSelected = 0
	} else if a.gitReflogSelected < 0 {
		a.gitReflogSelected = 0
	} else if a.gitReflogSelected >= len(filtered) {
		a.gitReflogSelected = len(filtered) - 1
	}

	wincDialog(c, p, &a.gitReflogOpen, 640, 0, true, func() {
		if !a.gitConfirmOpen && len(filtered) > 0 {
			if c.Shortcut(0, ui.KeyDown) && a.gitReflogSelected < len(filtered)-1 {
				a.gitReflogSelected++
			}
			if c.Shortcut(0, ui.KeyUp) && a.gitReflogSelected > 0 {
				a.gitReflogSelected--
			}
		}

		ui.Column(c.Key("git-reflog-dialog")).FillWidth().Children(func() {
			// Header
			ui.Row(c).Height(42).Padding(0, 14).Gap(8).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				theme.DrawIcon(c, theme.IconHistory, 15, p.Accent)
				ui.Text(c, a.tr("Git 操作历史 / 后悔药 (Reflog)", "Git Reflog (Operation History)")).
					FontSize(13).Bold().TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				ui.SearchField(c.Key("reflog-search"), &a.gitReflogQuery).Width(180).
					Placeholder(a.tr("筛选操作 / SHA...", "Filter action / SHA..."))
				if wincIconBtn(c, p, "reflog-refresh", theme.IconRefresh, 24, false, a.gitReflogLoading, a.tr("刷新 Reflog", "Refresh Reflog")) {
					a.reloadGitReflog()
				}
				if wincIconBtn(c, p, "reflog-close", theme.IconClose, 22, false, false, a.tr("关闭", "Close")) {
					a.gitReflogOpen = false
				}
			})

			// Scrollable list
			ui.Scroll(c.Key("reflog-list")).FillWidth().MaxHeight(340).Children(func() {
				switch {
				case a.gitReflogLoading && len(a.gitReflogEntries) == 0:
					ui.Row(c).FillWidth().Height(120).Center().Gap(8).Children(func() {
						wincSpinner(c, 16, p.Accent)
						ui.Text(c, a.tr("正在加载操作历史...", "Loading Git reflog...")).FontSize(12).TextColor(p.TextMuted)
					})
				case a.gitReflogErr != "":
					ui.Row(c).FillWidth().Padding(16).Gap(8).AlignItems(ui.Center).Children(func() {
						theme.DrawIcon(c, theme.IconErrorCircle, 15, p.Error)
						ui.Text(c, a.gitReflogErr).FontSize(11.5).TextColor(p.Error).Grow(1).MinWidth(0)
					})
				case len(filtered) == 0:
					ui.Column(c).FillWidth().Padding(28, 16).Center().Gap(4).Children(func() {
						ui.Text(c, a.tr("未找到匹配的 Reflog 记录", "No matching reflog entries")).FontSize(12).TextColor(p.TextMuted)
					})
				default:
					ui.Column(c).FillWidth().Padding(4, 0).Children(func() {
						for idx, entry := range filtered {
							i := idx
							e := entry
							sel := i == a.gitReflogSelected
							row := ui.Row(c.Key(fmt.Sprintf("reflog-row:%d:%s:%s", i, e.Selector, e.SHA))).
								FillWidth().Height(30).Padding(0, 12).Gap(8).AlignItems(ui.Center).
								Cursor(ui.CursorPointer)
							if sel {
								row.Background(p.Accent.Alpha(0.15))
							} else if row.Hovered() {
								row.Background(p.Hover)
							}
							row.Children(func() {
								ui.Text(c, e.Selector).FontSize(11).TextColor(p.TextMuted).Width(68).Shrink(0).SingleLine()
								actCol := reflogActionColor(e.Action, p)
								ui.Row(c).Height(18).Padding(0, 6).Center().Radius(4).Shrink(0).
									Background(actCol.Alpha(0.16)).Children(func() {
									ui.Text(c, e.Action).FontSize(10).Bold().TextColor(actCol).SingleLine()
								})
								ui.Text(c, e.SHA).FontSize(11).Bold().TextColor(p.Accent).Width(56).Shrink(0).SingleLine()
								ui.Text(c, e.Message).FontSize(11.5).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
								ui.Text(c, e.TimeAgo).FontSize(10.5).TextColor(p.TextDim).Shrink(0).SingleLine()
							})
							if row.Clicked() {
								a.gitReflogSelected = i
							}
						}
					})
				}
			})

			// Bottom action bar for selected entry
			ui.Column(c.Key("reflog-actions")).FillWidth().Padding(10, 14).Gap(8).
				Background(p.GroupBg).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
				if len(filtered) == 0 {
					ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
						if wincPillBtn(c, p, "reflog-done", a.tr("关闭", "Close"), false) {
							a.gitReflogOpen = false
						}
					})
					return
				}

				sel := filtered[a.gitReflogSelected]
				targetRef := sel.FullSHA
				if targetRef == "" {
					targetRef = sel.SHA
				}
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, sel.Selector).FontSize(11).Bold().TextColor(p.Accent).Shrink(0).SingleLine()
					ui.Text(c, "· "+sel.SHA+" ·").FontSize(11).TextColor(p.TextDim).Shrink(0).SingleLine()
					ui.Text(c, sel.Message).FontSize(11).TextColor(p.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				})

				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
					if wincPillBtn(c, p, "reflog-soft", a.tr("软重置 (--soft)", "Soft Reset (--soft)"), false) {
						a.gitReflogOpen = false
						repo := a.gitRepo
						a.runGitOp("Reset --soft "+sel.SHA, func(ctx context.Context) error {
							return repo.Reset(ctx, targetRef, "soft")
						})
					}
					if wincPillBtn(c, p, "reflog-mixed", a.tr("混合重置 (--mixed)", "Mixed Reset (--mixed)"), false) {
						a.gitReflogOpen = false
						repo := a.gitRepo
						a.runGitOp("Reset --mixed "+sel.SHA, func(ctx context.Context) error {
							return repo.Reset(ctx, targetRef, "mixed")
						})
					}
					if wincDangerBtn(c, p, "reflog-hard", a.tr("硬重置恢复 (--hard)", "Hard Reset (--hard)")) {
						selCopy := sel
						refCopy := targetRef
						a.openGitConfirmModal(
							a.tr("确认硬重置 (Reset --hard)", "Confirm Hard Reset"),
							fmt.Sprintf(
								a.tr("将把当前分支强制恢复到 %s (%s)。所有未提交的工作区与暂存区更改将被永久丢弃！",
									"Force-reset the current branch to %s (%s). All uncommitted working tree and staged changes will be permanently discarded!"),
								selCopy.Selector, selCopy.SHA,
							),
							a.tr("确认硬重置 (--hard)", "Hard Reset (--hard)"),
							true,
							func() {
								a.gitReflogOpen = false
								repo := a.gitRepo
								if repo == nil {
									return
								}
								a.runGitOp("Reset --hard "+selCopy.SHA, func(ctx context.Context) error {
									return repo.Reset(ctx, refCopy, "hard")
								})
							},
						)
					}
					ui.Box(c).Grow(1)
					if wincPillBtn(c, p, "reflog-checkout", a.tr("检出 (Checkout)", "Checkout"), false) {
						a.gitReflogOpen = false
						a.checkoutBranch(targetRef, false)
					}
					if wincPillBtn(c, p, "reflog-new-br", a.tr("从此新建分支...", "New Branch Here..."), true) {
						a.gitReflogOpen = false
						a.openNewBranchFormFrom(sel.SHA, false, "")
					}
				})
			})
		})
	})
}

// openGitSetUpstreamModal opens the dialog to set or unset the upstream
// tracking branch for a local branch.
func (a *App) openGitSetUpstreamModal(branch, currentUpstream string) {
	if a.gitRepo == nil {
		return
	}
	br := strings.TrimSpace(branch)
	if br == "" {
		br = strings.TrimSpace(a.gitStatus.Branch)
	}
	a.gitUpstreamModalOpen = true
	a.gitUpstreamBranch = br
	a.gitUpstreamValue = strings.TrimSpace(currentUpstream)
}

func (a *App) currentBranchUpstream(branch string) string {
	branch = strings.TrimSpace(branch)
	for _, lb := range a.gitLocalBranches {
		if lb.Name == branch {
			return strings.TrimSpace(lb.Upstream)
		}
	}
	if branch != "" && branch == strings.TrimSpace(a.gitStatus.Branch) {
		return strings.TrimSpace(a.gitStatus.Upstream)
	}
	return ""
}

func (a *App) gitSetUpstreamModal(c *ui.Context, p theme.Palette) {
	if !a.gitUpstreamModalOpen {
		return
	}
	existingUpstream := a.currentBranchUpstream(a.gitUpstreamBranch)

	wincDialog(c, p, &a.gitUpstreamModalOpen, 440, 0, true, func() {
		ui.Column(c.Key("git-upstream-dialog")).FillWidth().Children(func() {
			ui.Row(c).Height(40).Padding(0, 14).Gap(8).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				theme.DrawIcon(c, theme.IconGlobe, 14, p.Accent)
				ui.Text(c, a.tr("配置上游跟踪分支 (Set Upstream)", "Set Upstream Tracking Branch")).
					FontSize(13).Bold().TextColor(p.Text).Grow(1)
				if wincIconBtn(c, p, "git-up-close", theme.IconClose, 22, false, false, a.tr("关闭", "Close")) {
					a.gitUpstreamModalOpen = false
				}
			})

			ui.Column(c).Padding(16).Gap(10).FillWidth().Children(func() {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, a.tr("本地分支:", "Local branch:")).FontSize(11.5).TextColor(p.TextMuted)
					ui.Text(c, a.gitUpstreamBranch).FontSize(12).Bold().TextColor(p.Text).SingleLine()
					if existingUpstream != "" {
						ui.Text(c, "→ "+existingUpstream).FontSize(11).TextColor(p.TextDim).SingleLine()
					}
				})

				submit := func() {
					up := strings.TrimSpace(a.gitUpstreamValue)
					if up == "" {
						a.statusMsg = a.tr("请输入或选择上游分支（如 origin/main）", "Enter or pick an upstream branch (e.g. origin/main)")
						return
					}
					br := a.gitUpstreamBranch
					a.gitUpstreamModalOpen = false
					repo := a.gitRepo
					a.runGitOp(a.tr("设置上游 ", "Set Upstream ")+br, func(ctx context.Context) error {
						return repo.SetUpstream(ctx, br, up)
					})
				}

				inp := ui.TextInput(c.Key("git-upstream-input"), &a.gitUpstreamValue).FillWidth().AutoFocus().
					Placeholder("origin/main")
				if inp.Submitted() {
					submit()
				}

				if len(a.gitRemoteBranches) > 0 {
					ui.Column(c).FillWidth().Gap(4).Children(func() {
						ui.Text(c, a.tr("可用远程分支（点击选择）", "Available Remote Branches (click to select)")).
							FontSize(11).TextColor(p.TextMuted)
						ui.Scroll(c.Key("git-upstream-remotes")).FillWidth().MaxHeight(160).
							Background(p.CardBg).Radius(6).BorderWidth(1).BorderColor(p.Border).Children(func() {
							ui.Column(c).FillWidth().Padding(4, 0).Children(func() {
								for i, rb := range a.gitRemoteBranches {
									name := rb.Name
									sel := strings.TrimSpace(a.gitUpstreamValue) == name
									row := ui.Row(c.Key(fmt.Sprintf("git-up-rb:%d:%s", i, name))).
										FillWidth().Height(26).Padding(0, 10).Gap(6).AlignItems(ui.Center).
										Cursor(ui.CursorPointer)
									if sel {
										row.Background(p.Accent.Alpha(0.15))
									} else if row.Hovered() {
										row.Background(p.Hover)
									}
									row.Children(func() {
										theme.DrawIcon(c, theme.IconGlobe, 12, p.TextMuted)
										txt := ui.Text(c, name).FontSize(11.5).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
										if sel {
											txt.Bold().TextColor(p.Accent)
										} else {
											txt.TextColor(p.Text)
										}
										if rb.TimeAgo != "" {
											ui.Text(c, rb.TimeAgo).FontSize(10).TextColor(p.TextDim).Shrink(0).SingleLine()
										}
									})
									if row.Clicked() {
										a.gitUpstreamValue = name
									}
								}
							})
						})
					})
				}

				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Padding(4, 0, 0, 0).Children(func() {
					if existingUpstream != "" {
						if wincDangerBtn(c, p, "git-up-unset", a.tr("清除上游跟踪 (Unset)", "Unset Upstream")) {
							br := a.gitUpstreamBranch
							a.gitUpstreamModalOpen = false
							repo := a.gitRepo
							a.runGitOp(a.tr("清除上游 ", "Unset Upstream ")+br, func(ctx context.Context) error {
								return repo.UnsetUpstream(ctx, br)
							})
						}
					}
					ui.Box(c).Grow(1)
					if wincPillBtn(c, p, "git-up-cancel", a.tr("取消", "Cancel"), false) {
						a.gitUpstreamModalOpen = false
					}
					if wincPillBtn(c, p, "git-up-ok", a.tr("保存设置", "Set Upstream"), true) {
						submit()
					}
				})
			})
		})
	})
}

func worktreeDisplayName(a *App, wt git.WorktreeInfo) string {
	if wt.Main {
		return a.tr("主工作树", "Main Worktree")
	}
	if name := strings.TrimSpace(wt.Name); name != "" {
		return name
	}
	return filepath.Base(strings.TrimSpace(wt.Path))
}

func (a *App) findWorktreeByPath(path string) (git.WorktreeInfo, bool) {
	for _, wt := range a.gitWorktrees {
		if git.SamePath(wt.Path, path) {
			return wt, true
		}
	}
	return git.WorktreeInfo{}, false
}

// openWorktreeLockModal opens the modal to lock a linked worktree with an optional reason.
func (a *App) openWorktreeLockModal(wt git.WorktreeInfo) {
	if a.gitRepo == nil || strings.TrimSpace(wt.Path) == "" {
		return
	}
	a.wtLockOpen = true
	a.wtLockPath = strings.TrimSpace(wt.Path)
	a.wtLockName = worktreeDisplayName(a, wt)
	a.wtLockReason = strings.TrimSpace(wt.LockReason)
}

func (a *App) worktreeLockModal(c *ui.Context, p theme.Palette) {
	if !a.wtLockOpen {
		return
	}
	wincFloatingCard(c, p, &a.wtLockOpen, 400, func() {
		ui.Column(c.Key("wt-lock-card")).FillWidth().Padding(14).Gap(10).Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				theme.DrawIcon(c, theme.IconFolder, 14, p.Accent)
				ui.Text(c, a.tr("锁定工作树 (Lock Worktree)", "Lock Worktree")).FontSize(13).Bold().TextColor(p.Text).Grow(1)
				if wincIconBtn(c, p, "wt-lock-close", theme.IconClose, 20, false, false, a.tr("关闭", "Close")) {
					a.wtLockOpen = false
				}
			})

			ui.Column(c).FillWidth().Gap(2).Children(func() {
				ui.Text(c, a.wtLockName).FontSize(12).Bold().TextColor(p.Text).SingleLine().Ellipsis("…")
				ui.Text(c, a.wtLockPath).FontSize(10.5).TextColor(p.TextDim).SingleLine().Ellipsis("…")
			})

			ui.Text(c, a.tr("锁定后可防止该工作树被 git worktree prune 或意外移除。", "Locking prevents this worktree from being pruned or accidentally removed.")).
				FontSize(11).TextColor(p.TextMuted)

			submit := func() {
				wtPath := a.wtLockPath
				name := a.wtLockName
				reason := strings.TrimSpace(a.wtLockReason)
				a.wtLockOpen = false
				repo := a.gitRepo
				a.runGitOp(a.tr("锁定工作树 ", "Lock Worktree ")+name, func(ctx context.Context) error {
					return repo.LockWorktree(ctx, wtPath, reason)
				})
			}

			inp := ui.TextInput(c.Key("wt-lock-reason"), &a.wtLockReason).FillWidth().AutoFocus().
				Placeholder(a.tr("可选：锁定原因（如 长期发布分支）", "Optional lock reason (e.g. long-lived release)"))
			if inp.Submitted() {
				submit()
			}

			ui.Row(c).FillWidth().Justify(ui.End).Gap(6).Children(func() {
				if wincPillBtn(c, p, "wt-lock-cancel", a.tr("取消", "Cancel"), false) {
					a.wtLockOpen = false
				}
				if wincPillBtn(c, p, "wt-lock-ok", a.tr("锁定 (Lock)", "Lock"), true) {
					submit()
				}
			})
		})
	})
}

// openWorktreeMoveModal opens the modal to relocate a linked worktree to a new directory.
func (a *App) openWorktreeMoveModal(wt git.WorktreeInfo) {
	if a.gitRepo == nil || strings.TrimSpace(wt.Path) == "" {
		return
	}
	a.wtMoveOpen = true
	a.wtMoveSrcPath = strings.TrimSpace(wt.Path)
	a.wtMoveName = worktreeDisplayName(a, wt)
	a.wtMoveDstPath = strings.TrimSpace(wt.Path)
}

func (a *App) worktreeMoveModal(c *ui.Context, p theme.Palette) {
	if !a.wtMoveOpen {
		return
	}
	wincDialog(c, p, &a.wtMoveOpen, 460, 0, true, func() {
		ui.Column(c.Key("wt-move-dialog")).FillWidth().Children(func() {
			ui.Row(c).Height(40).Padding(0, 14).Gap(8).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				theme.DrawIcon(c, theme.IconFolder, 14, p.Accent)
				ui.Text(c, a.tr("移动工作树目录 (Move Worktree)", "Move Worktree")).
					FontSize(13).Bold().TextColor(p.Text).Grow(1)
				if wincIconBtn(c, p, "wt-move-close", theme.IconClose, 22, false, false, a.tr("关闭", "Close")) {
					a.wtMoveOpen = false
				}
			})

			ui.Column(c).Padding(16).Gap(10).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Gap(2).Children(func() {
					ui.Text(c, a.tr("当前工作树:", "Current Worktree:")+" "+a.wtMoveName).FontSize(12).Bold().TextColor(p.Text)
					ui.Text(c, a.wtMoveSrcPath).FontSize(11).TextColor(p.TextDim).SingleLine().Ellipsis("…")
				})

				submit := func() {
					src := strings.TrimSpace(a.wtMoveSrcPath)
					dst := strings.TrimSpace(a.wtMoveDstPath)
					if dst == "" {
						a.statusMsg = a.tr("请输入目标目录路径", "Please enter a destination path")
						return
					}
					resolvedDst := dst
					if !filepath.IsAbs(resolvedDst) && a.gitRepo != nil {
						resolvedDst = filepath.Clean(filepath.Join(a.gitRepo.Root(), resolvedDst))
					}
					if git.SamePath(src, resolvedDst) {
						a.wtMoveOpen = false
						return
					}
					name := a.wtMoveName
					wasCurrent := git.SamePath(src, a.activeGitRootDir())
					a.wtMoveOpen = false
					repo := a.gitRepo
					win := a.win
					a.runGitOp(a.tr("移动工作树 ", "Move Worktree ")+name, func(ctx context.Context) error {
						movedPath, err := repo.MoveWorktree(ctx, src, dst)
						if err != nil {
							return err
						}
						if wasCurrent && movedPath != "" {
							switchFn := func() {
								a.switchWorkspace(movedPath)
							}
							if win != nil {
								win.Update(switchFn)
							} else {
								switchFn()
							}
						}
						return nil
					})
				}

				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Text(c, a.tr("目标路径（支持绝对路径或相对仓库根目录的路径）", "Destination Path (absolute or relative to repo root)")).
						FontSize(11.5).TextColor(p.TextMuted)
					inp := ui.TextInput(c.Key("wt-move-dst"), &a.wtMoveDstPath).FillWidth().AutoFocus().
						Placeholder("../repo-worktree-new")
					if inp.Submitted() {
						submit()
					}
				})

				ui.Row(c).FillWidth().Justify(ui.End).Gap(8).Padding(4, 0, 0, 0).Children(func() {
					if wincPillBtn(c, p, "wt-move-cancel", a.tr("取消", "Cancel"), false) {
						a.wtMoveOpen = false
					}
					if wincPillBtn(c, p, "wt-move-ok", a.tr("移动工作树 (Move)", "Move Worktree"), true) {
						submit()
					}
				})
			})
		})
	})
}

// openWorktreeRemoveModal opens the Worktree removal modal with dirty warning
// and optional associated branch deletion.
func (a *App) openWorktreeRemoveModal(wt git.WorktreeInfo) {
	if a.gitRepo == nil || strings.TrimSpace(wt.Path) == "" {
		return
	}
	a.wtRemoveOpen = true
	a.wtRemovePath = strings.TrimSpace(wt.Path)
	a.wtRemoveName = worktreeDisplayName(a, wt)
	if !wt.Detached {
		a.wtRemoveBranch = strings.TrimSpace(wt.Branch)
	} else {
		a.wtRemoveBranch = ""
	}
	a.wtRemoveForce = false
	a.wtRemoveDeleteBranch = false
	a.wtRemoveForceBranch = false
}

func (a *App) worktreeRemoveModal(c *ui.Context, p theme.Palette) {
	if !a.wtRemoveOpen {
		return
	}
	liveWT, found := a.findWorktreeByPath(a.wtRemovePath)

	wincDialog(c, p, &a.wtRemoveOpen, 450, 0, true, func() {
		ui.Column(c.Key("wt-rm-dialog")).FillWidth().Children(func() {
			ui.Row(c).Height(40).Padding(0, 14).Gap(8).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				theme.DrawIcon(c, theme.IconClear, 14, p.Error)
				ui.Text(c, a.tr("移除工作树 (Remove Worktree)", "Remove Worktree")).
					FontSize(13).Bold().TextColor(p.Text).Grow(1)
				if wincIconBtn(c, p, "wt-rm-close", theme.IconClose, 22, false, false, a.tr("关闭", "Close")) {
					a.wtRemoveOpen = false
				}
			})

			ui.Column(c).Padding(16).Gap(10).FillWidth().Children(func() {
				// Worktree identity summary
				ui.Column(c).FillWidth().Padding(10, 12).Gap(3).Radius(6).
					Background(p.CardBg).BorderWidth(1).BorderColor(p.Border).Children(func() {
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						theme.DrawIcon(c, theme.IconFolder, 13, p.TextMuted)
						ui.Text(c, a.wtRemoveName).FontSize(12).Bold().TextColor(p.Text).SingleLine().Ellipsis("…")
						if a.wtRemoveBranch != "" {
							ui.Row(c).Height(18).Padding(0, 6).Center().Radius(4).Background(p.Accent.Alpha(0.14)).Children(func() {
								ui.Text(c, a.wtRemoveBranch).FontSize(10.5).Bold().TextColor(p.Accent).SingleLine()
							})
						} else {
							ui.Text(c, a.tr("(游离 HEAD)", "(Detached HEAD)")).FontSize(10.5).TextColor(p.TextDim).SingleLine()
						}
					})
					ui.Text(c, a.wtRemovePath).FontSize(11).TextColor(p.TextDim).SingleLine().Ellipsis("…")
				})

				// Dirty warning banner
				if found && liveWT.DirtyCount > 0 {
					ui.Row(c).FillWidth().Padding(9, 11).Gap(8).Radius(6).AlignItems(ui.Start).
						Background(p.Warning.Alpha(0.12)).BorderWidth(1).BorderColor(p.Warning.Alpha(0.38)).Children(func() {
						theme.DrawIcon(c, theme.IconAlert, 15, p.Warning)
						ui.Text(c, fmt.Sprintf(
							a.tr("该工作树存在 %d 处未提交的更改！普通移除将被拒绝，勾选「强制移除」将永久丢弃这些更改。",
								"This worktree has %d uncommitted change(s)! Normal removal will be refused; forcing removal permanently discards them."),
							liveWT.DirtyCount,
						)).FontSize(11.5).TextColor(p.Warning).Grow(1).MinWidth(0)
					})
				}

				// Locked warning banner
				if found && liveWT.Locked {
					lockNote := a.tr("该工作树当前已锁定，请先解锁后再移除。", "This worktree is currently locked; unlock it before removing.")
					if strings.TrimSpace(liveWT.LockReason) != "" {
						lockNote += " (" + strings.TrimSpace(liveWT.LockReason) + ")"
					}
					ui.Row(c).FillWidth().Padding(9, 11).Gap(8).Radius(6).AlignItems(ui.Center).
						Background(p.Error.Alpha(0.10)).BorderWidth(1).BorderColor(p.Error.Alpha(0.32)).Children(func() {
						theme.DrawIcon(c, theme.IconAlert, 14, p.Error)
						ui.Text(c, lockNote).FontSize(11).TextColor(p.Error).Grow(1).MinWidth(0)
						if wincPillBtn(c, p, "wt-rm-unlock-now", a.tr("立即解锁", "Unlock"), false) {
							wtPath := a.wtRemovePath
							name := a.wtRemoveName
							repo := a.gitRepo
							a.runGitOp(a.tr("解锁工作树 ", "Unlock Worktree ")+name, func(ctx context.Context) error {
								return repo.UnlockWorktree(ctx, wtPath)
							})
						}
					})
				}

				// Options checkboxes
				ui.Column(c.Key("wt-rm-opts")).FillWidth().Gap(7).Children(func() {
					ui.Checkbox(c.Key("wt-rm-force"), &a.wtRemoveForce,
						a.tr("强制移除（含未提交更改 --force）", "Force remove (include uncommitted changes --force)"))
					if a.wtRemoveBranch != "" {
						ui.Checkbox(c.Key("wt-rm-del-branch"), &a.wtRemoveDeleteBranch,
							fmt.Sprintf(a.tr("同时删除关联本地分支 '%s'", "Also delete local branch '%s'"), a.wtRemoveBranch))
						ui.Row(c).FillWidth().Padding(0, 0, 0, 20).Children(func() {
							ui.Checkbox(c.Key("wt-rm-force-branch"), &a.wtRemoveForceBranch,
								a.tr("强制删除分支 (-D)", "Force delete branch (-D)")).
								Disabled(!a.wtRemoveDeleteBranch)
						})
					}
				})

				ui.Row(c).FillWidth().Justify(ui.End).Gap(8).Padding(4, 0, 0, 0).Children(func() {
					if wincPillBtn(c, p, "wt-rm-cancel", a.tr("取消", "Cancel"), false) {
						a.wtRemoveOpen = false
					}
					isLocked := found && liveWT.Locked
					isPrunable := found && liveWT.Prunable
					rmLabel := a.tr("移除工作树 (Remove)", "Remove Worktree")
					if isPrunable {
						rmLabel = a.tr("清理无效记录 (Prune)", "Prune Stale Worktree")
					}
					if !isLocked && wincDangerBtn(c, p, "wt-rm-ok", rmLabel) {
						wtPath := a.wtRemovePath
						name := a.wtRemoveName
						branch := a.wtRemoveBranch
						forceWT := a.wtRemoveForce
						delBr := a.wtRemoveDeleteBranch && branch != ""
						forceBr := a.wtRemoveForceBranch && delBr
						a.wtRemoveOpen = false
						repo := a.gitRepo
						if isPrunable {
							a.runGitOp(a.tr("清理无效工作树 ", "Prune Worktree ")+name, func(ctx context.Context) error {
								if err := repo.PruneWorktrees(ctx); err != nil {
									return err
								}
								if delBr {
									if forceBr {
										return repo.ForceDeleteBranch(ctx, branch)
									}
									return repo.DeleteBranch(ctx, branch)
								}
								return nil
							})
						} else {
							a.runGitOp(a.tr("移除工作树 ", "Remove Worktree ")+name, func(ctx context.Context) error {
								return repo.RemoveWorktreeAndBranch(ctx, wtPath, branch, forceWT, delBr, forceBr)
							})
						}
					}
				})
			})
		})
	})
}

// openWorktreeInFinder reveals path in the operating system's native file manager
// without blocking the UI thread.
func (a *App) openWorktreeInFinder(path string) {
	path = strings.TrimSpace(path)
	if path == "" {
		return
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", path)
	case "windows":
		cmd = exec.Command("explorer", filepath.FromSlash(path))
	default:
		cmd = exec.Command("xdg-open", path)
	}
	if err := cmd.Start(); err != nil {
		a.statusMsg = a.tr("打开目录失败: ", "Failed to open directory: ") + err.Error()
		a.notifyToast(a.tr("打开目录失败", "Open Directory Failed"), err.Error(), "error")
		return
	}
	go func() {
		_ = cmd.Wait()
	}()
}

// openWorktreeInTerminal spawns a new embedded terminal session in path and
// reveals the Terminal panel.
func (a *App) openWorktreeInTerminal(path string) {
	path = strings.TrimSpace(path)
	if path == "" {
		return
	}
	a.spawnTerminalSessionInDir(filepath.Base(path), path)
	a.openTerminalPanel()
}

// openGitConfirmModal opens a reusable confirmation dialog for destructive Git operations.
func (a *App) openGitConfirmModal(title, body, btnLabel string, danger bool, onConfirm func()) {
	a.gitConfirmOpen = true
	a.gitConfirmTitle = strings.TrimSpace(title)
	a.gitConfirmBody = strings.TrimSpace(body)
	a.gitConfirmBtnLabel = strings.TrimSpace(btnLabel)
	if a.gitConfirmBtnLabel == "" {
		a.gitConfirmBtnLabel = a.tr("确认", "Confirm")
	}
	a.gitConfirmDanger = danger
	a.gitConfirmAction = onConfirm
}

func (a *App) gitConfirmModal(c *ui.Context, p theme.Palette) {
	if !a.gitConfirmOpen {
		return
	}
	wincFloatingCard(c, p, &a.gitConfirmOpen, 400, func() {
		ui.Column(c.Key("git-confirm-card")).FillWidth().Padding(16).Gap(12).Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				if a.gitConfirmDanger {
					theme.DrawIcon(c, theme.IconAlert, 16, p.Error)
				} else {
					theme.DrawIcon(c, theme.IconInfo, 16, p.Accent)
				}
				ui.Text(c, a.gitConfirmTitle).FontSize(13.5).Bold().TextColor(p.Text).Grow(1).MinWidth(0)
				if wincIconBtn(c, p, "git-cfm-close", theme.IconClose, 20, false, false, a.tr("关闭", "Close")) {
					a.gitConfirmOpen = false
					a.gitConfirmAction = nil
				}
			})

			if a.gitConfirmBody != "" {
				ui.Scroll(c.Key("git-confirm-body")).FillWidth().MaxHeight(250).Children(func() {
					ui.Text(c, a.gitConfirmBody).FontSize(12).TextColor(p.TextMuted).FillWidth().Wrap().Selectable()
				})
			}

			ui.Row(c).FillWidth().Justify(ui.End).Gap(8).Padding(4, 0, 0, 0).Children(func() {
				if wincPillBtn(c, p, "git-cfm-cancel", a.tr("取消", "Cancel"), false) {
					a.gitConfirmOpen = false
					a.gitConfirmAction = nil
				}
				confirmClicked := false
				if a.gitConfirmDanger {
					confirmClicked = wincDangerBtn(c, p, "git-cfm-ok", a.gitConfirmBtnLabel)
				} else {
					confirmClicked = wincPillBtn(c, p, "git-cfm-ok", a.gitConfirmBtnLabel, true)
				}
				if confirmClicked {
					fn := a.gitConfirmAction
					a.gitConfirmOpen = false
					a.gitConfirmAction = nil
					if fn != nil {
						fn()
					}
				}
			})
		})
	})
	if !a.gitConfirmOpen {
		a.gitConfirmAction = nil
	}
}

// undoLastCommitAction performs `git reset --soft HEAD~1` off the UI thread,
// keeps all changes staged, restores the undone commit message into the Git
// commit box when empty, and refreshes Git state.
func (a *App) undoLastCommitAction() {
	if a.gitRepo == nil {
		return
	}
	repo := a.gitRepo
	label := a.tr("撤销上次提交", "Undo Last Commit")
	opID := a.beginGitOp(label)
	a.statusMsg = label + "..."

	execFn := func() (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return repo.UndoLastCommit(ctx)
	}

	apply := func(oldMsg string, err error) {
		a.endGitOp(opID)
		if err != nil {
			a.statusMsg = label + a.tr("失败: ", " failed: ") + err.Error()
			a.notifyToast(label+a.tr(" 失败", " Failed"), err.Error(), "error")
		} else {
			if strings.TrimSpace(a.gitCommitMsg) == "" && strings.TrimSpace(oldMsg) != "" {
				a.gitCommitMsg = oldMsg
			}
			a.focusSidebar(sidebarGit)
			msg := a.tr("已撤销上次提交，更改已保留在暂存区", "Last commit undone; changes kept staged")
			a.statusMsg = msg
			a.notifyToast(label, msg, "success")
		}
		if a.win != nil {
			a.refreshFiles()
		}
		a.refreshGit()
	}

	if a.win == nil {
		oldMsg, err := execFn()
		apply(oldMsg, err)
		return
	}

	win := a.win
	go func() {
		oldMsg, err := execFn()
		win.Update(func() {
			apply(oldMsg, err)
		})
	}()
}
