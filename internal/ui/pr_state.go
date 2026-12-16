package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"gode/internal/ai"
	"gode/internal/config"
	"gode/internal/git"
	"gode/internal/pr"
	"gode/internal/theme"
)

const (
	gitSidebarModeChanges = 0
	gitSidebarModePR      = 1

	prSidebarViewInbox = 0
	prSidebarViewFiles = 1

	prSubtabOverview = 0
	prSubtabFiles    = 1
	prSubtabCommits  = 2
	prSubtabChecks   = 3
)

type prInlineComposer struct {
	FilePath       string
	Line           int
	StartLine      int
	Side           string // "RIGHT" or "LEFT"
	OrigLine       string
	Text           string
	WithSuggestion bool
	SuggestionCode string
	Submitting     bool
	Err            string
}

type prCreateModalState struct {
	Open         bool
	RepoRoot     string
	RepoRef      pr.RepoRef
	Title        string
	Body         string
	Head         string
	Base         string
	Draft        bool
	BaseOptions  []string
	Submitting   bool
	AIGenerating bool
	Err          string
}

type prReviewModalState struct {
	Open       bool
	TabKey     string
	Event      string // pr.ReviewEventApprove | pr.ReviewEventRequestChanges | pr.ReviewEventComment
	Body       string
	Submitting bool
	Err        string
}

type prReviewerModalState struct {
	Open       bool
	TabKey     string
	Input      string
	Submitting bool
	Err        string
}

type prLabelModalState struct {
	Open       bool
	TabKey     string
	Search     string
	Selected   map[string]bool   // lowercased label name -> true
	Names      map[string]string // lowercased label name -> canonical label name
	Available  []pr.Label
	Loading    bool
	Submitting bool
	Err        string
}

type prHostFormState struct {
	EditingID   string
	Host        string
	OwnerFilter string
	APIBaseURL  string
	TokenInput  string // "$ENV_VAR" or raw token to store in OS keychain
	Err         string
	TestRunning bool
	TestMsg     string
	TestOK      bool
}

type prRepoCache struct {
	RepoRoot        string
	RepoRef         pr.RepoRef
	RemoteResolved  bool
	RemoteErr       string
	AuthStatus      pr.AuthStatus
	PRs             []pr.PullRequest
	PRsByBranch     map[string]*pr.PullRequest
	CurrentBranch   string
	CurrentBranchPR *pr.PullRequest
	Loading         bool
	Err             string
	LoadedAt        time.Time
	ListSeq         uint64
	BranchSeq       uint64
	PostPushBranch  string
	Labels          []pr.Label
	LabelsLoaded    bool
}

type prTab struct {
	Key      string
	RepoRoot string
	RepoRef  pr.RepoRef
	Number   int

	Summary pr.PullRequest
	Detail  *pr.PRDetail
	Loading bool
	Err     string

	DetailSeq uint64
	Subtab    int // 0=Overview, 1=Files, 2=Commits, 3=Checks
	DiffMode  int // 0=Split, 1=Unified

	Files            []git.FileDiffData
	LocalDiffReady   bool
	LocalDiffLoading bool
	ActiveFileIdx    int
	FocusLine        int
	ViewedFiles      map[string]bool
	DirCollapsed     map[string]bool
	FileFilter       string

	ShowResolved       bool
	OverviewComment    string
	OverviewScroll     ui.ScrollState
	OverviewRailScroll ui.ScrollState
	DiffScroll         ui.ScrollState
	ReplyDrafts        map[string]string
	AppliedSuggestions map[string]bool
	Composer           *prInlineComposer

	ActiveCheckIdx  int
	CheckLogs       map[string]string
	CheckLogLoading map[string]bool

	AIReviewSessionID      string
	AIReviewSyncedMsgCount int
	AIReviewSyncedTextLen  int
	AIReviewLoading        bool
	AIReviewExpanded       bool
	AIReview               *ai.PRReviewReport
	AIReviewErr            string
	DraftedHotspots        map[string]bool

	ActionBusy      string
	EditingTitle    bool
	TitleDraft      string
	TitleSaving     bool
	PostMergeBanner bool
	MergedLocalHint string // branch or worktree path eligible for cleanup after merge

	mdOpts     *markdown.Options
	cmOpts     *markdown.Options
	mdPalette  string
	mdDark     bool
	mdFontSize float32
}

type prUIState struct {
	gitSidebarMode int // 0=Changes, 1=Pull Requests
	sidebarView    int // 0=Inbox, 1=PR Files Tree

	inboxTab    string         // "review", "mine", "all"
	stateFilter pr.FilterState // open, merged, closed, all
	searchQuery string

	repos        map[string]*prRepoCache
	tabs         []*prTab
	activeTabKey string

	createModal   prCreateModalState
	reviewModal   prReviewModalState
	reviewerModal prReviewerModalState
	labelModal    prLabelModalState
	hostForm      prHostFormState

	providerMu    sync.Mutex
	resolver      *pr.AuthResolver
	provider      pr.Provider
	hostConfigs   []config.PRHostConfig
	testProvider  pr.Provider
	testRemoteRef *pr.RepoRef
}

func (a *App) ensurePRState() {
	if a.pr.repos == nil {
		a.pr.repos = make(map[string]*prRepoCache)
	}
	if a.pr.inboxTab == "" {
		a.pr.inboxTab = "all"
	}
	if a.pr.stateFilter == "" {
		a.pr.stateFilter = pr.FilterOpen
	}
}

func (a *App) prHostConfigs() []pr.HostAuthConfig {
	if len(a.cfg.GitPRHosts) == 0 {
		return nil
	}
	out := make([]pr.HostAuthConfig, 0, len(a.cfg.GitPRHosts))
	for _, h := range a.cfg.GitPRHosts {
		out = append(out, pr.HostAuthConfig{
			Provider:    h.Provider,
			Host:        h.Host,
			OwnerFilter: h.OwnerFilter,
			APIBaseURL:  h.APIBaseURL,
			TokenRef:    h.TokenRef,
		})
	}
	return out
}

func (a *App) syncPRAuthConfigs() {
	hosts := slices.Clone(a.cfg.GitPRHosts)
	authHosts := a.prHostConfigs()
	a.pr.providerMu.Lock()
	a.pr.hostConfigs = hosts
	if a.pr.resolver != nil {
		a.pr.resolver.UpdateConfigs(authHosts)
	}
	a.pr.providerMu.Unlock()
}

func (a *App) prProvider() pr.Provider {
	hosts := slices.Clone(a.cfg.GitPRHosts)
	authHosts := a.prHostConfigs()
	a.pr.providerMu.Lock()
	defer a.pr.providerMu.Unlock()
	a.pr.hostConfigs = hosts
	if a.pr.testProvider != nil {
		return a.pr.testProvider
	}
	if a.pr.resolver == nil {
		a.pr.resolver = pr.NewAuthResolver(authHosts)
	}
	if a.pr.provider == nil {
		a.pr.provider = pr.NewGitHubProvider(a.pr.resolver)
	}
	return a.pr.provider
}

func (a *App) activePRRepoRoot() string {
	root := filepath.Clean(a.activeGitRootDir())
	if root == "." || root == "" {
		if a.gitRepo != nil {
			root = filepath.Clean(a.gitRepo.Root())
		}
	}
	return root
}

func (a *App) prRepoCacheFor(root string) *prRepoCache {
	a.ensurePRState()
	root = filepath.Clean(root)
	c, ok := a.pr.repos[root]
	if !ok {
		c = &prRepoCache{
			RepoRoot:    root,
			PRsByBranch: make(map[string]*pr.PullRequest),
		}
		a.pr.repos[root] = c
	}
	return c
}

func (a *App) activePRTab() *prTab {
	if a.pr.activeTabKey == "" {
		return nil
	}
	for _, pt := range a.pr.tabs {
		if pt.Key == a.pr.activeTabKey {
			return pt
		}
	}
	return nil
}

func (a *App) activatePRTab(key string) {
	a.pr.activeTabKey = key
	a.activeDiffKey = ""
	a.plugins.activeTabKey = ""
	a.page = 0
	a.lastScrolledTabKey = ""
}

func (a *App) closePRTab(key string) {
	for i, pt := range a.pr.tabs {
		if pt.Key != key {
			continue
		}
		a.pr.tabs = slices.Delete(a.pr.tabs, i, i+1)
		if a.pr.activeTabKey == key {
			if len(a.pr.tabs) > 0 {
				next := i
				if next >= len(a.pr.tabs) {
					next = len(a.pr.tabs) - 1
				}
				a.pr.activeTabKey = a.pr.tabs[next].Key
			} else {
				a.pr.activeTabKey = ""
				if a.pr.sidebarView == prSidebarViewFiles {
					a.pr.sidebarView = prSidebarViewInbox
				}
			}
		}
		return
	}
}

func (a *App) prTabKey(repoRoot string, number int) string {
	return fmt.Sprintf("pr:%s#%d", filepath.Clean(repoRoot), number)
}

func remoteInfoToRepoRef(ri git.RemoteInfo) pr.RepoRef {
	return pr.RepoRef{
		Provider:  ri.Provider,
		Host:      ri.Host,
		HostAlias: ri.HostAlias,
		Owner:     ri.Owner,
		Repo:      ri.Repo,
		Remote:    ri.Name,
	}
}

func (a *App) resolveRepoRefForGitRepo(ctx context.Context, repo *git.Repo) (pr.RepoRef, error) {
	a.pr.providerMu.Lock()
	override := a.pr.testRemoteRef
	hosts := slices.Clone(a.pr.hostConfigs)
	a.pr.providerMu.Unlock()
	if override != nil {
		return *override, nil
	}
	if repo == nil {
		return pr.RepoRef{}, fmt.Errorf("当前目录不是 Git 仓库")
	}
	ri, err := repo.PrimaryRemoteInfo(ctx)
	if err != nil {
		return pr.RepoRef{}, err
	}
	if ri.Provider == "" || ri.Provider == "unknown" {
		// Check if user explicitly configured this host in settings (e.g. GitHub Enterprise).
		if cfg, ok := (&config.Settings{GitPRHosts: hosts}).MatchPRHost(ri.Host, ri.HostAlias, ri.Owner); ok {
			if cfg.Provider != "" {
				ri.Provider = cfg.Provider
			} else {
				ri.Provider = "github"
			}
		}
	}
	return remoteInfoToRepoRef(ri), nil
}

// openPRSidebar switches the left sidebar to Git -> PR Inbox and loads PRs if needed.
func (a *App) openPRSidebar() {
	a.ensurePRState()
	a.focusSidebar(sidebarGit)
	a.pr.gitSidebarMode = gitSidebarModePR
	a.pr.sidebarView = prSidebarViewInbox
	cache := a.prRepoCacheFor(a.activePRRepoRoot())
	if !cache.Loading && (cache.LoadedAt.IsZero() || time.Since(cache.LoadedAt) > 60*time.Second) {
		a.refreshPRList(false)
	}
}

// findCachedPRForBranch returns the cached PR matching branch (exact or stripped origin/ prefix).
func (a *App) findCachedPRForBranch(branch string) *pr.PullRequest {
	branch = strings.TrimSpace(branch)
	if branch == "" {
		return nil
	}
	cache := a.prRepoCacheFor(a.activePRRepoRoot())
	if cache.CurrentBranchPR != nil && strings.EqualFold(cache.CurrentBranchPR.HeadRef, branch) {
		return cache.CurrentBranchPR
	}
	if p, ok := cache.PRsByBranch[branch]; ok && p != nil {
		return p
	}
	if _, short, ok := git.SplitRemoteBranch(branch); ok {
		if p, ok2 := cache.PRsByBranch[short]; ok2 && p != nil {
			return p
		}
	}
	return nil
}

// onGitStateRefreshedForPR is called by refreshGit() once Stage 1 knows the active branch.
// It keeps the current-branch PR chip in the status bar and PR sidebar spotlight fresh
// without ever blocking local Git operations.
func (a *App) onGitStateRefreshedForPR() {
	if !a.gitStatus.IsRepo || a.gitRepo == nil {
		return
	}
	a.ensurePRState()
	root := a.activePRRepoRoot()
	branch := strings.TrimSpace(a.gitStatus.Branch)
	cache := a.prRepoCacheFor(root)
	branchChanged := branch != "" && branch != cache.CurrentBranch
	cache.CurrentBranch = branch
	if branchChanged {
		cache.PostPushBranch = ""
		if existing, ok := cache.PRsByBranch[branch]; ok {
			cache.CurrentBranchPR = existing
		} else {
			cache.CurrentBranchPR = nil
		}
	}
	// If the PR sidebar is actively visible and cache is empty/stale, refresh full list.
	if a.sidebarTab == 2 && a.pr.gitSidebarMode == gitSidebarModePR && !cache.Loading {
		if cache.LoadedAt.IsZero() || branchChanged {
			a.refreshPRList(false)
			return
		}
	}
	// Otherwise lazily resolve only the current branch's PR (single fast GraphQL query)
	// when running inside a real window (avoid unsolicited network calls during headless unit tests).
	if branch == "" || (a.windowSnapshot() == nil && a.pr.testProvider == nil) {
		return
	}
	if !branchChanged && cache.CurrentBranchPR != nil && time.Since(cache.LoadedAt) < 90*time.Second {
		return
	}
	if branchChanged || !cache.RemoteResolved {
		a.refreshCurrentBranchPR(root, branch)
	}
}

// onGitBranchPushedForPR is invoked after a successful git push so Gode can either
// refresh an existing PR's commits/checks or offer a one-click "Create PR" prompt.
func (a *App) onGitBranchPushedForPR(branch string) {
	branch = strings.TrimSpace(branch)
	if branch == "" {
		branch = strings.TrimSpace(a.gitStatus.Branch)
	}
	if branch == "" || a.gitRepo == nil {
		return
	}
	root := a.activePRRepoRoot()
	cache := a.prRepoCacheFor(root)
	if existing := a.findCachedPRForBranch(branch); existing != nil {
		a.refreshPRList(false)
		if tab := a.findPRTab(root, existing.Number); tab != nil {
			a.loadPRTabDetail(tab, true)
		}
		return
	}
	if branch != "main" && branch != "master" && branch != "develop" {
		cache.PostPushBranch = branch
	}
	a.refreshCurrentBranchPR(root, branch)
}

func (a *App) findPRTab(repoRoot string, number int) *prTab {
	key := a.prTabKey(repoRoot, number)
	for _, pt := range a.pr.tabs {
		if pt.Key == key {
			return pt
		}
	}
	return nil
}

func (a *App) refreshCurrentBranchPR(repoRoot, branch string) {
	if a.gitRepo == nil || branch == "" {
		return
	}
	cache := a.prRepoCacheFor(repoRoot)
	cache.BranchSeq++
	seq := cache.BranchSeq
	repo := a.gitRepo
	prov := a.prProvider()

	run := func() (pr.RepoRef, *pr.PullRequest, pr.AuthStatus, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		ref, err := a.resolveRepoRefForGitRepo(ctx, repo)
		if err != nil {
			return pr.RepoRef{}, nil, pr.AuthStatus{}, err
		}
		if ref.Provider != "github" {
			return ref, nil, pr.AuthStatus{}, nil
		}
		authSt := prov.AuthStatus(ctx)
		if !authSt.Authenticated {
			return ref, nil, authSt, nil
		}
		found, err := prov.FindBranchPR(ctx, ref, branch)
		return ref, found, authSt, err
	}
	apply := func(ref pr.RepoRef, found *pr.PullRequest, authSt pr.AuthStatus, err error) {
		c := a.prRepoCacheFor(repoRoot)
		if c.BranchSeq != seq {
			return
		}
		c.RemoteResolved = true
		if err == nil {
			c.RepoRef = ref
			c.RemoteErr = ""
		} else if ref.Owner == "" {
			c.RemoteErr = err.Error()
		}
		if authSt.Host != "" || authSt.Source != "" {
			c.AuthStatus = authSt
		}
		if err == nil && c.CurrentBranch == branch {
			c.CurrentBranchPR = found
			if found != nil {
				cp := *found
				c.PRsByBranch[branch] = &cp
				if c.PostPushBranch == branch {
					c.PostPushBranch = ""
				}
			}
		}
	}

	if a.isHeadless() {
		ref, found, authSt, err := run()
		apply(ref, found, authSt, err)
		return
	}
	if a.winClosed.Load() {
		return
	}
	go func() {
		ref, found, authSt, err := run()
		a.postUI(func() {
			apply(ref, found, authSt, err)
		})
	}()
}

// refreshPRList loads PRs for the active Git repository off the UI thread.
func (a *App) refreshPRList(clearAuthCache bool) {
	if a.gitRepo == nil {
		return
	}
	a.ensurePRState()
	root := a.activePRRepoRoot()
	cache := a.prRepoCacheFor(root)
	cache.ListSeq++
	seq := cache.ListSeq
	cache.Loading = true
	cache.Err = ""
	stateFilter := a.pr.stateFilter
	if stateFilter == "" {
		stateFilter = pr.FilterOpen
	}
	curBranch := strings.TrimSpace(a.gitStatus.Branch)
	repo := a.gitRepo
	prov := a.prProvider()
	if clearAuthCache {
		a.pr.providerMu.Lock()
		if a.pr.resolver != nil {
			a.pr.resolver.ClearCache()
		}
		a.pr.providerMu.Unlock()
	}

	run := func() (pr.RepoRef, []pr.PullRequest, *pr.PullRequest, pr.AuthStatus, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		ref, err := a.resolveRepoRefForGitRepo(ctx, repo)
		if err != nil {
			return pr.RepoRef{}, nil, nil, pr.AuthStatus{}, err
		}
		if ref.Provider != "github" {
			return ref, nil, nil, pr.AuthStatus{}, fmt.Errorf(a.tr("暂仅支持 GitHub 仓库（当前识别为 %s · %s）", "Only GitHub repositories are supported currently (detected %s · %s)"), ref.Provider, ref.Host)
		}
		authSt := prov.AuthStatus(ctx)
		if !authSt.Authenticated {
			return ref, nil, nil, authSt, pr.ErrUnauthenticated
		}
		list, err := prov.ListPRs(ctx, ref, pr.ListOptions{
			State: stateFilter,
			Limit: 40,
		})
		if err != nil {
			return ref, nil, nil, authSt, err
		}
		var branchPR *pr.PullRequest
		if curBranch != "" {
			for i := range list {
				if strings.EqualFold(list[i].HeadRef, curBranch) && (list[i].State == pr.StateOpen || list[i].State == pr.StateDraft) {
					cp := list[i]
					branchPR = &cp
					break
				}
			}
			if branchPR == nil {
				if found, fErr := prov.FindBranchPR(ctx, ref, curBranch); fErr == nil && found != nil {
					branchPR = found
				}
			}
		}
		return ref, list, branchPR, authSt, nil
	}

	apply := func(ref pr.RepoRef, list []pr.PullRequest, branchPR *pr.PullRequest, authSt pr.AuthStatus, err error) {
		c := a.prRepoCacheFor(root)
		if c.ListSeq != seq {
			return
		}
		c.Loading = false
		c.RemoteResolved = true
		if ref.Owner != "" {
			c.RepoRef = ref
			c.RemoteErr = ""
		}
		c.AuthStatus = authSt
		if err != nil {
			c.Err = err.Error()
			return
		}
		c.Err = ""
		c.PRs = list
		c.LoadedAt = time.Now()
		byBranch := make(map[string]*pr.PullRequest, len(list))
		for i := range list {
			p := list[i]
			if p.HeadRef != "" {
				if _, exists := byBranch[p.HeadRef]; !exists || p.State == pr.StateOpen || p.State == pr.StateDraft {
					cp := p
					byBranch[p.HeadRef] = &cp
				}
			}
		}
		c.PRsByBranch = byBranch
		if curBranch != "" {
			c.CurrentBranch = curBranch
			c.CurrentBranchPR = branchPR
			if branchPR != nil {
				cp := *branchPR
				c.PRsByBranch[curBranch] = &cp
				if c.PostPushBranch == curBranch {
					c.PostPushBranch = ""
				}
			}
		}
	}

	if a.isHeadless() {
		ref, list, branchPR, authSt, err := run()
		apply(ref, list, branchPR, authSt, err)
		return
	}
	if a.winClosed.Load() {
		return
	}
	go func() {
		ref, list, branchPR, authSt, err := run()
		a.postUI(func() {
			apply(ref, list, branchPR, authSt, err)
		})
	}()
}

// openPRTab opens (or focuses) an independent Editor Tab for PR #number and loads full details.
func (a *App) openPRTab(number int, summary *pr.PullRequest) {
	if number <= 0 {
		return
	}
	a.ensurePRState()
	root := a.activePRRepoRoot()
	cache := a.prRepoCacheFor(root)
	key := a.prTabKey(root, number)

	var target *prTab
	for _, pt := range a.pr.tabs {
		if pt.Key == key {
			target = pt
			break
		}
	}
	if target == nil {
		sum := pr.PullRequest{Number: number, Title: fmt.Sprintf("PR #%d", number), State: pr.StateOpen}
		if summary != nil {
			sum = *summary
		} else {
			for i := range cache.PRs {
				if cache.PRs[i].Number == number {
					sum = cache.PRs[i]
					break
				}
			}
		}
		target = &prTab{
			Key:                key,
			RepoRoot:           root,
			RepoRef:            cache.RepoRef,
			Number:             number,
			Summary:            sum,
			Subtab:             prSubtabOverview,
			DiffMode:           a.diffLayout,
			ViewedFiles:        make(map[string]bool),
			DirCollapsed:       make(map[string]bool),
			ReplyDrafts:        make(map[string]string),
			AppliedSuggestions: make(map[string]bool),
			CheckLogs:          make(map[string]string),
			CheckLogLoading:    make(map[string]bool),
			DraftedHotspots:    make(map[string]bool),
			AIReviewExpanded:   true,
		}
		a.pr.tabs = append(a.pr.tabs, target)
	} else if summary != nil {
		target.Summary = *summary
	}

	a.activatePRTab(target.Key)
	if target.Subtab == prSubtabFiles {
		a.pr.sidebarView = prSidebarViewFiles
	} else {
		a.pr.sidebarView = prSidebarViewInbox
	}

	if target.Detail == nil && !target.Loading {
		a.loadPRTabDetail(target, false)
	}
}

func (a *App) switchPRSubtab(pt *prTab, subtab int) {
	if pt == nil {
		return
	}
	pt.Subtab = subtab
	if subtab == prSubtabFiles {
		a.focusSidebar(sidebarGit)
		a.pr.gitSidebarMode = gitSidebarModePR
		a.pr.sidebarView = prSidebarViewFiles
	} else if subtab == prSubtabOverview && a.pr.sidebarView == prSidebarViewFiles {
		a.pr.sidebarView = prSidebarViewInbox
	}
	if subtab == prSubtabChecks && pt.Detail != nil && len(pt.Detail.Checks) > 0 {
		if pt.ActiveCheckIdx >= len(pt.Detail.Checks) {
			pt.ActiveCheckIdx = 0
		}
		a.loadPRCheckLog(pt, pt.Detail.Checks[pt.ActiveCheckIdx])
	}
}

func (a *App) jumpPRToFileLine(pt *prTab, filePath string, line int) {
	if pt == nil {
		return
	}
	norm := filepath.ToSlash(strings.TrimSpace(filePath))
	for i, f := range pt.Files {
		if filepath.ToSlash(f.RelPath) == norm {
			pt.ActiveFileIdx = i
			pt.FocusLine = line
			break
		}
	}
	a.switchPRSubtab(pt, prSubtabFiles)
}

func prFilesToDiffData(files []pr.PRFile) []git.FileDiffData {
	if len(files) == 0 {
		return nil
	}
	out := make([]git.FileDiffData, 0, len(files))
	for _, f := range files {
		fd := git.ParsePRDiffPatch(f.Path, f.PreviousPath, f.Status, f.Patch)
		if fd.Added == 0 && f.Additions > 0 {
			fd.Added = f.Additions
		}
		if fd.Deleted == 0 && f.Deletions > 0 {
			fd.Deleted = f.Deletions
		}
		out = append(out, fd)
	}
	return out
}

func (a *App) loadPRTabDetail(pt *prTab, forceRefresh bool) {
	if pt == nil {
		return
	}
	pt.DetailSeq++
	seq := pt.DetailSeq
	pt.Loading = true
	pt.Err = ""
	repo := a.gitRepo
	prov := a.prProvider()
	repoRef := pt.RepoRef
	num := pt.Number

	run := func() (pr.RepoRef, *pr.PRDetail, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 22*time.Second)
		defer cancel()
		ref := repoRef
		if ref.Owner == "" || ref.Repo == "" {
			resolved, err := a.resolveRepoRefForGitRepo(ctx, repo)
			if err != nil {
				return pr.RepoRef{}, nil, err
			}
			ref = resolved
		}
		det, err := prov.GetPRDetail(ctx, ref, num)
		return ref, det, err
	}

	apply := func(ref pr.RepoRef, det *pr.PRDetail, err error) {
		if pt.DetailSeq != seq {
			return
		}
		pt.Loading = false
		if ref.Owner != "" {
			pt.RepoRef = ref
		}
		if err != nil {
			pt.Err = err.Error()
			return
		}
		pt.Err = ""
		pt.Detail = det
		if det != nil {
			pt.Summary = det.PR
			if !pt.LocalDiffReady || forceRefresh || len(pt.Files) == 0 {
				pt.Files = prFilesToDiffData(det.Files)
				pt.LocalDiffReady = false
			}
			if pt.ActiveFileIdx >= len(pt.Files) {
				pt.ActiveFileIdx = 0
			}
			// Keep repo cache in sync.
			cache := a.prRepoCacheFor(pt.RepoRoot)
			for i := range cache.PRs {
				if cache.PRs[i].Number == det.PR.Number {
					cache.PRs[i] = det.PR
					break
				}
			}
			if cache.CurrentBranchPR != nil && cache.CurrentBranchPR.Number == det.PR.Number {
				cp := det.PR
				cache.CurrentBranchPR = &cp
			}
			if pt.Subtab == prSubtabChecks && len(det.Checks) > 0 {
				if pt.ActiveCheckIdx >= len(det.Checks) {
					pt.ActiveCheckIdx = 0
				}
				a.loadPRCheckLog(pt, det.Checks[pt.ActiveCheckIdx])
			}
			// Kick off silent non-intrusive local 3-dot merge-base diff enrichment in background.
			if a.windowSnapshot() != nil && repo != nil {
				a.enrichPRLocalDiff(pt, det.PR)
			}
		}
	}

	if a.isHeadless() {
		ref, det, err := run()
		apply(ref, det, err)
		return
	}
	if a.winClosed.Load() {
		return
	}
	go func() {
		ref, det, err := run()
		a.postUI(func() {
			apply(ref, det, err)
		})
	}()
}

// enrichPRLocalDiff silently fetches refs/pull/<n>/head into an isolated internal ref
// and computes a clean 3-dot merge-base diff without touching HEAD or working tree.
func (a *App) enrichPRLocalDiff(pt *prTab, prInfo pr.PullRequest) {
	if pt == nil || a.gitRepo == nil || pt.LocalDiffLoading || a.winClosed.Load() {
		return
	}
	pt.LocalDiffLoading = true
	repo := a.gitRepo
	seq := pt.DetailSeq
	ignoreWS := a.cfg.DiffIgnoreWhitespace
	remote := pt.RepoRef.Remote
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		baseRef, headRef, err := repo.FetchPRRefs(ctx, remote, prInfo.Number, prInfo.BaseRef, prInfo.HeadRef)
		if err != nil || baseRef == "" || headRef == "" {
			a.postUI(func() { pt.LocalDiffLoading = false })
			return
		}
		files, err := repo.CompareMergeBaseDiff(ctx, baseRef, headRef, ignoreWS)
		a.postUI(func() {
			pt.LocalDiffLoading = false
			if pt.DetailSeq != seq || err != nil || len(files) == 0 {
				return
			}
			pt.Files = files
			pt.LocalDiffReady = true
			if pt.ActiveFileIdx >= len(pt.Files) {
				pt.ActiveFileIdx = 0
			}
		})
	}()
}

func (a *App) loadPRCheckLog(pt *prTab, chk pr.CheckRun) {
	if pt == nil || chk.ID == "" {
		return
	}
	if _, ok := pt.CheckLogs[chk.ID]; ok {
		return
	}
	if pt.CheckLogLoading[chk.ID] {
		return
	}
	pt.CheckLogLoading[chk.ID] = true
	prov := a.prProvider()
	repoRef := pt.RepoRef

	run := func() (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		return prov.GetCheckLog(ctx, repoRef, chk)
	}
	apply := func(logText string, err error) {
		delete(pt.CheckLogLoading, chk.ID)
		if err != nil {
			pt.CheckLogs[chk.ID] = a.tr("加载日志失败：", "Failed to load check log: ") + err.Error()
			return
		}
		if strings.TrimSpace(logText) == "" {
			logText = a.tr("该检查项暂无可显示的文本日志。", "No text log output available for this check.")
		}
		pt.CheckLogs[chk.ID] = logText
	}
	if a.isHeadless() {
		logText, err := run()
		apply(logText, err)
		return
	}
	if a.winClosed.Load() {
		return
	}
	go func() {
		logText, err := run()
		a.postUI(func() { apply(logText, err) })
	}()
}

// ==================== PR MUTATIONS & LINKED GIT ACTIONS ====================

func (a *App) openCreatePRModal(headBranch string) {
	a.ensurePRState()
	root := a.activePRRepoRoot()
	cache := a.prRepoCacheFor(root)
	head := strings.TrimSpace(headBranch)
	if head == "" {
		head = strings.TrimSpace(a.gitStatus.Branch)
	}
	baseOptions := []string{}
	defaultBase := ""
	seen := map[string]bool{}
	addBase := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" || name == head || seen[name] {
			return
		}
		seen[name] = true
		baseOptions = append(baseOptions, name)
	}
	for _, pref := range []string{"develop", "main", "master"} {
		for _, b := range a.gitLocalBranches {
			if b.Name == pref {
				if defaultBase == "" {
					defaultBase = pref
				}
				addBase(pref)
			}
		}
		for _, rb := range a.gitRemoteBranches {
			if _, short, ok := git.SplitRemoteBranch(rb.Name); ok && short == pref {
				if defaultBase == "" {
					defaultBase = pref
				}
				addBase(pref)
			}
		}
	}
	for _, b := range a.gitLocalBranches {
		addBase(b.Name)
	}
	if defaultBase == "" {
		if len(baseOptions) > 0 {
			defaultBase = baseOptions[0]
		} else {
			defaultBase = "main"
			baseOptions = append(baseOptions, "main")
		}
	}
	suggestedTitle := ""
	if a.gitRepo != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if msg, err := a.gitRepo.HeadCommitMessage(ctx); err == nil {
			if first, _, _ := strings.Cut(strings.TrimSpace(msg), "\n"); first != "" {
				suggestedTitle = first
			}
		}
	}
	a.pr.createModal = prCreateModalState{
		Open:        true,
		RepoRoot:    root,
		RepoRef:     cache.RepoRef,
		Title:       suggestedTitle,
		Head:        head,
		Base:        defaultBase,
		BaseOptions: baseOptions,
	}
}

func (a *App) generatePRDraftWithAI() {
	m := &a.pr.createModal
	if m.AIGenerating || a.gitRepo == nil {
		return
	}
	if a.ai.mgr == nil {
		a.initAI()
	}
	mgr := a.ai.mgr
	backendID := a.activeUtilityAIBackendID()
	repo := a.gitRepo
	root := m.RepoRoot
	head := m.Head
	base := m.Base
	m.AIGenerating = true
	m.Err = ""

	run := func() (ai.PRDraft, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		baseRef := base
		if remote := repo.DefaultRemote(ctx); remote != "" {
			if _, err := repo.BranchCommitsBetween(ctx, remote+"/"+base, head, 30); err == nil {
				baseRef = remote + "/" + base
			}
		}
		commits, _ := repo.BranchCommitsBetween(ctx, baseRef, head, 30)
		commitLines := make([]string, 0, len(commits))
		for _, cm := range commits {
			commitLines = append(commitLines, fmt.Sprintf("%s %s", cm.SHA, cm.Subject))
		}
		diffText, err := repo.RawMergeBaseDiff(ctx, baseRef, head, 18*1024)
		if err != nil {
			diffText, _ = repo.RawDiff(ctx, false)
		}
		return ai.GeneratePRDraft(ctx, mgr, backendID, root, head, base, commitLines, diffText)
	}

	apply := func(draft ai.PRDraft, err error) {
		a.pr.createModal.AIGenerating = false
		if err != nil {
			a.pr.createModal.Err = err.Error()
			return
		}
		if strings.TrimSpace(draft.Title) != "" {
			a.pr.createModal.Title = draft.Title
		}
		if strings.TrimSpace(draft.Body) != "" {
			a.pr.createModal.Body = draft.Body
		}
		a.notifyToast(a.tr("AI 已生成 PR 描述", "AI Generated PR Draft"), draft.Title, "ok")
	}

	if a.isHeadless() {
		d, err := run()
		apply(d, err)
		return
	}
	if a.winClosed.Load() {
		return
	}
	go func() {
		d, err := run()
		a.postUI(func() { apply(d, err) })
	}()
}

func (a *App) submitCreatePR() {
	m := &a.pr.createModal
	if m.Submitting {
		return
	}
	title := strings.TrimSpace(m.Title)
	head := strings.TrimSpace(m.Head)
	base := strings.TrimSpace(m.Base)
	if title == "" {
		m.Err = a.tr("请填写 PR 标题", "PR title is required")
		return
	}
	if head == "" || base == "" {
		m.Err = a.tr("源分支和目标分支不能为空", "Head and base branches are required")
		return
	}
	m.Submitting = true
	m.Err = ""
	params := pr.CreatePRParams{
		Title: title,
		Body:  m.Body,
		Head:  head,
		Base:  base,
		Draft: m.Draft,
	}
	repo := a.gitRepo
	repoRef := m.RepoRef
	root := m.RepoRoot
	prov := a.prProvider()

	run := func() (*pr.PullRequest, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		ref := repoRef
		if ref.Owner == "" || ref.Repo == "" {
			resolved, err := a.resolveRepoRefForGitRepo(ctx, repo)
			if err != nil {
				return nil, err
			}
			ref = resolved
		}
		return prov.CreatePR(ctx, ref, params)
	}
	apply := func(created *pr.PullRequest, err error) {
		a.pr.createModal.Submitting = false
		if err != nil {
			a.pr.createModal.Err = err.Error()
			return
		}
		a.pr.createModal.Open = false
		cache := a.prRepoCacheFor(root)
		cache.PostPushBranch = ""
		if created != nil {
			cp := *created
			cache.PRs = append([]pr.PullRequest{cp}, cache.PRs...)
			cache.PRsByBranch[cp.HeadRef] = &cp
			if strings.EqualFold(cache.CurrentBranch, cp.HeadRef) {
				cache.CurrentBranchPR = &cp
			}
			a.notifyToast(a.tr("已创建 Pull Request", "Pull Request Created"), fmt.Sprintf("#%d %s", cp.Number, cp.Title), "ok")
			a.openPRTab(cp.Number, &cp)
		}
	}

	if a.isHeadless() {
		created, err := run()
		apply(created, err)
		return
	}
	if a.winClosed.Load() {
		return
	}
	go func() {
		created, err := run()
		a.postUI(func() { apply(created, err) })
	}()
}

func (a *App) postPRGeneralComment(pt *prTab) {
	if pt == nil || pt.ActionBusy != "" {
		return
	}
	body := strings.TrimSpace(pt.OverviewComment)
	if body == "" {
		return
	}
	pt.ActionBusy = "comment"
	prov := a.prProvider()
	ref := pt.RepoRef
	num := pt.Number
	nodeID := pt.Summary.ID

	run := func() (*pr.Comment, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return prov.AddComment(ctx, ref, num, nodeID, body)
	}
	apply := func(cm *pr.Comment, err error) {
		pt.ActionBusy = ""
		if err != nil {
			a.notifyToast(a.tr("评论发送失败", "Comment Failed"), err.Error(), "error")
			return
		}
		pt.OverviewComment = ""
		if pt.Detail != nil && cm != nil {
			pt.Detail.Timeline = append(pt.Detail.Timeline, *cm)
			pt.Detail.PR.CommentCount++
			pt.Summary.CommentCount++
		}
		a.notifyToast(a.tr("评论已发布", "Comment Posted"), fmt.Sprintf("PR #%d", num), "ok")
	}
	if a.isHeadless() {
		cm, err := run()
		apply(cm, err)
		return
	}
	if a.winClosed.Load() {
		return
	}
	go func() {
		cm, err := run()
		a.postUI(func() { apply(cm, err) })
	}()
}

func (a *App) submitPRInlineComment(pt *prTab, asPending bool) {
	if pt == nil || pt.Composer == nil || pt.Composer.Submitting {
		return
	}
	comp := pt.Composer
	body := strings.TrimSpace(comp.Text)
	if comp.WithSuggestion {
		body = pr.FormatSuggestion(body, comp.SuggestionCode)
	}
	if strings.TrimSpace(body) == "" {
		comp.Err = a.tr("请输入评论内容", "Please enter a comment")
		return
	}
	comp.Submitting = true
	comp.Err = ""
	prov := a.prProvider()
	ref := pt.RepoRef
	pendingReviewID := ""
	if pt.Detail != nil {
		pendingReviewID = pt.Detail.PendingReviewID
	}
	params := pr.AddInlineCommentParams{
		PRNumber:        pt.Number,
		PRNodeID:        pt.Summary.ID,
		PendingReviewID: pendingReviewID,
		CommitSHA:       pt.Summary.HeadSHA,
		Path:            comp.FilePath,
		Line:            comp.Line,
		StartLine:       comp.StartLine,
		Side:            comp.Side,
		Body:            body,
		AsPending:       asPending,
	}

	run := func() (*pr.ReviewThread, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return prov.AddInlineComment(ctx, ref, params)
	}
	apply := func(th *pr.ReviewThread, err error) {
		if pt.Composer != nil {
			pt.Composer.Submitting = false
		}
		if err != nil {
			if pt.Composer != nil {
				pt.Composer.Err = err.Error()
			}
			a.notifyToast(a.tr("行内评论失败", "Inline Comment Failed"), err.Error(), "error")
			return
		}
		pt.Composer = nil
		if pt.Detail != nil && th != nil {
			pt.Detail.Threads = append(pt.Detail.Threads, *th)
			if th.IsPending && th.ReviewID != "" {
				pt.Detail.PendingReviewID = th.ReviewID
			}
		}
		if asPending {
			a.notifyToast(a.tr("已加入待提交 Review", "Added to Pending Review"), fmt.Sprintf("%s:%d", params.Path, params.Line), "ok")
		} else {
			a.notifyToast(a.tr("已发布行内评论", "Inline Comment Posted"), fmt.Sprintf("%s:%d", params.Path, params.Line), "ok")
		}
	}
	if a.isHeadless() {
		th, err := run()
		apply(th, err)
		return
	}
	if a.winClosed.Load() {
		return
	}
	go func() {
		th, err := run()
		a.postUI(func() { apply(th, err) })
	}()
}

func (a *App) replyPRThread(pt *prTab, th pr.ReviewThread) {
	if pt == nil || pt.ActionBusy != "" {
		return
	}
	body := strings.TrimSpace(pt.ReplyDrafts[th.ID])
	if body == "" {
		return
	}
	pt.ActionBusy = "reply:" + th.ID
	var replyToDBID int64
	if len(th.Comments) > 0 {
		replyToDBID = th.Comments[0].DatabaseID
	}
	prov := a.prProvider()
	ref := pt.RepoRef
	num := pt.Number

	run := func() (*pr.Comment, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return prov.ReplyToThread(ctx, ref, num, th.ID, replyToDBID, body)
	}
	apply := func(cm *pr.Comment, err error) {
		pt.ActionBusy = ""
		if err != nil {
			a.notifyToast(a.tr("回复失败", "Reply Failed"), err.Error(), "error")
			return
		}
		delete(pt.ReplyDrafts, th.ID)
		if pt.Detail != nil && cm != nil {
			for i := range pt.Detail.Threads {
				if pt.Detail.Threads[i].ID == th.ID {
					pt.Detail.Threads[i].Comments = append(pt.Detail.Threads[i].Comments, *cm)
					break
				}
			}
		}
	}
	if a.isHeadless() {
		cm, err := run()
		apply(cm, err)
		return
	}
	if a.winClosed.Load() {
		return
	}
	go func() {
		cm, err := run()
		a.postUI(func() { apply(cm, err) })
	}()
}

func (a *App) toggleResolvePRThread(pt *prTab, th pr.ReviewThread) {
	if pt == nil {
		return
	}
	wantResolve := !th.IsResolved
	prov := a.prProvider()
	ref := pt.RepoRef

	run := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		return prov.ResolveThread(ctx, ref, th.ID, wantResolve)
	}
	apply := func(err error) {
		if err != nil {
			a.notifyToast(a.tr("更新讨论状态失败", "Failed to Update Thread"), err.Error(), "error")
			return
		}
		if pt.Detail != nil {
			for i := range pt.Detail.Threads {
				if pt.Detail.Threads[i].ID == th.ID {
					pt.Detail.Threads[i].IsResolved = wantResolve
					break
				}
			}
		}
	}
	if a.isHeadless() {
		apply(run())
		return
	}
	if a.winClosed.Load() {
		return
	}
	go func() {
		err := run()
		a.postUI(func() { apply(err) })
	}()
}

func (a *App) openPRReviewModal(pt *prTab) {
	a.openPRReviewModalWithDraft(pt, "")
}

func (a *App) openPRReviewModalWithDraft(pt *prTab, draftBody string) {
	if pt == nil {
		return
	}
	a.pr.reviewModal = prReviewModalState{
		Open:   true,
		TabKey: pt.Key,
		Event:  pr.ReviewEventApprove,
		Body:   strings.TrimSpace(draftBody),
	}
}

func (a *App) submitPRReviewModal() {
	m := &a.pr.reviewModal
	if m.Submitting {
		return
	}
	var pt *prTab
	for _, t := range a.pr.tabs {
		if t.Key == m.TabKey {
			pt = t
			break
		}
	}
	if pt == nil {
		m.Open = false
		return
	}
	if m.Event == "" {
		m.Event = pr.ReviewEventComment
	}
	m.Submitting = true
	m.Err = ""
	pendingReviewID := ""
	if pt.Detail != nil {
		pendingReviewID = pt.Detail.PendingReviewID
	}
	params := pr.SubmitReviewParams{
		PRNumber:        pt.Number,
		PRNodeID:        pt.Summary.ID,
		PendingReviewID: pendingReviewID,
		CommitSHA:       pt.Summary.HeadSHA,
		Event:           m.Event,
		Body:            strings.TrimSpace(m.Body),
	}
	prov := a.prProvider()
	ref := pt.RepoRef

	run := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
		defer cancel()
		return prov.SubmitReview(ctx, ref, params)
	}
	apply := func(err error) {
		a.pr.reviewModal.Submitting = false
		if err != nil {
			a.pr.reviewModal.Err = err.Error()
			return
		}
		a.pr.reviewModal.Open = false
		if pt.Detail != nil {
			pt.Detail.PendingReviewID = ""
			for i := range pt.Detail.Threads {
				pt.Detail.Threads[i].IsPending = false
			}
		}
		a.notifyToast(a.tr("Review 已提交", "Review Submitted"), fmt.Sprintf("PR #%d (%s)", pt.Number, params.Event), "ok")
		a.loadPRTabDetail(pt, true)
	}
	if a.isHeadless() {
		apply(run())
		return
	}
	if a.winClosed.Load() {
		return
	}
	go func() {
		err := run()
		a.postUI(func() { apply(err) })
	}()
}

func (a *App) openPRReviewerModal(pt *prTab) {
	if pt == nil {
		return
	}
	a.pr.reviewerModal = prReviewerModalState{
		Open:   true,
		TabKey: pt.Key,
	}
}

func (a *App) submitPRReviewerModal() {
	m := &a.pr.reviewerModal
	if m.Submitting {
		return
	}
	var pt *prTab
	for _, t := range a.pr.tabs {
		if t.Key == m.TabKey {
			pt = t
			break
		}
	}
	if pt == nil {
		m.Open = false
		return
	}
	parts := strings.FieldsFunc(m.Input, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n'
	})
	logins := make([]string, 0, len(parts))
	for _, s := range parts {
		s = strings.TrimPrefix(strings.TrimSpace(s), "@")
		if s != "" {
			logins = append(logins, s)
		}
	}
	if len(logins) == 0 {
		m.Err = a.tr("请输入至少一个 GitHub 用户名", "Enter at least one GitHub username")
		return
	}
	m.Submitting = true
	m.Err = ""
	prov := a.prProvider()
	ref := pt.RepoRef

	run := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return prov.RequestReviewers(ctx, ref, pt.Number, logins)
	}
	apply := func(err error) {
		a.pr.reviewerModal.Submitting = false
		if err != nil {
			a.pr.reviewerModal.Err = err.Error()
			return
		}
		a.pr.reviewerModal.Open = false
		a.notifyToast(a.tr("已请求 Review", "Reviewers Requested"), strings.Join(logins, ", "), "ok")
		a.loadPRTabDetail(pt, true)
	}
	if a.isHeadless() {
		apply(run())
		return
	}
	if a.winClosed.Load() {
		return
	}
	go func() {
		err := run()
		a.postUI(func() { apply(err) })
	}()
}

func (a *App) mergePRTab(pt *prTab, method pr.MergeMethod) {
	if pt == nil || pt.ActionBusy != "" {
		return
	}
	pt.ActionBusy = "merge"
	prov := a.prProvider()
	ref := pt.RepoRef
	params := pr.MergeParams{
		PRNumber: pt.Number,
		Method:   method,
		SHA:      pt.Summary.HeadSHA,
	}
	repo := a.gitRepo

	run := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := prov.MergePR(ctx, ref, params); err != nil {
			return err
		}
		if repo != nil {
			_ = repo.Fetch(ctx)
		}
		return nil
	}
	apply := func(err error) {
		pt.ActionBusy = ""
		if err != nil {
			a.notifyToast(a.tr("合并 PR 失败", "Merge PR Failed"), err.Error(), "error")
			return
		}
		pt.Summary.State = pr.StateMerged
		if pt.Detail != nil {
			pt.Detail.PR.State = pr.StateMerged
		}
		if strings.EqualFold(strings.TrimSpace(a.gitStatus.Branch), pt.Summary.HeadRef) {
			pt.PostMergeBanner = true
			pt.MergedLocalHint = pt.Summary.HeadRef
		}
		a.notifyToast(a.tr("PR 已合并", "PR Merged"), fmt.Sprintf("#%d → %s (%s)", pt.Number, pt.Summary.BaseRef, method), "ok")
		a.refreshGit()
		a.refreshPRList(false)
	}
	if a.isHeadless() {
		apply(run())
		return
	}
	if a.winClosed.Load() {
		return
	}
	go func() {
		err := run()
		a.postUI(func() { apply(err) })
	}()
}

func (a *App) cleanupMergedPRBranch(pt *prTab) {
	if pt == nil || a.gitRepo == nil {
		return
	}
	base := strings.TrimSpace(pt.Summary.BaseRef)
	head := strings.TrimSpace(pt.Summary.HeadRef)
	if base == "" {
		base = "main"
	}
	pt.PostMergeBanner = false
	repo := a.gitRepo
	a.runGitOp(fmt.Sprintf(a.tr("切回 %s 并清理已合并分支 %s", "Switch to %s & delete %s"), base, head), func(ctx context.Context) error {
		if err := repo.Checkout(ctx, base); err != nil {
			return err
		}
		_ = repo.Pull(ctx)
		if head != "" && head != base {
			if err := repo.DeleteBranch(ctx, head); err != nil {
				// Squash-merged branches are not strict ancestors, so fall back to -D only after confirmed PR merge.
				return repo.ForceDeleteBranch(ctx, head)
			}
		}
		return nil
	})
}

// openPRInNewWorktree creates (or reuses) a linked worktree for the PR and opens it
// in an independent Gode window so the user's current branch/worktree is untouched.
func (a *App) openPRInNewWorktree(pt *prTab) {
	if pt == nil || a.gitRepo == nil || pt.ActionBusy != "" {
		return
	}
	// If an existing worktree already checks out this PR's head branch, open it directly!
	for _, wt := range a.gitWorktrees {
		if !wt.Prunable && wt.Branch != "" && strings.EqualFold(wt.Branch, pt.Summary.HeadRef) {
			a.openWorkspaceInNewWindow(wt.Path)
			a.notifyToast(a.tr("已在新窗口打开 Worktree", "Opened PR Worktree"), wt.Path, "ok")
			return
		}
	}
	branchSlug := pt.Summary.HeadRef
	if branchSlug == "" {
		branchSlug = fmt.Sprintf("pr-%d", pt.Number)
	}
	dirPath := a.defaultWorktreePath(fmt.Sprintf("pr-%d-%s", pt.Number, branchSlug))
	pt.ActionBusy = "worktree"
	repo := a.gitRepo
	remote := pt.RepoRef.Remote
	num := pt.Number
	headBranch := pt.Summary.HeadRef

	run := func() (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		return repo.CreatePRWorktree(ctx, dirPath, remote, num, headBranch)
	}
	apply := func(wtPath string, err error) {
		pt.ActionBusy = ""
		if err != nil {
			a.notifyToast(a.tr("创建 PR Worktree 失败", "Create PR Worktree Failed"), err.Error(), "error")
			return
		}
		a.refreshGit()
		a.openWorkspaceInNewWindow(wtPath)
		a.notifyToast(a.tr("已在独立 Worktree 窗口打开 PR", "Opened PR in New Worktree Window"), fmt.Sprintf("PR #%d · %s", num, wtPath), "ok")
	}
	if a.isHeadless() {
		p, err := run()
		apply(p, err)
		return
	}
	if a.winClosed.Load() {
		return
	}
	go func() {
		p, err := run()
		a.postUI(func() { apply(p, err) })
	}()
}

// checkoutPRBranchLocally fetches and checks out the PR branch in the current workspace.
func (a *App) checkoutPRBranchLocally(pt *prTab) {
	if pt == nil || a.gitRepo == nil {
		return
	}
	repo := a.gitRepo
	remote := pt.RepoRef.Remote
	if remote == "" {
		remote = "origin"
	}
	head := strings.TrimSpace(pt.Summary.HeadRef)
	num := pt.Number
	a.runGitOp(fmt.Sprintf(a.tr("检出 PR #%d (%s)", "Checkout PR #%d (%s)"), num, head), func(ctx context.Context) error {
		if _, _, err := repo.FetchPRRefs(ctx, remote, num, pt.Summary.BaseRef, head); err != nil {
			return err
		}
		if head != "" {
			if err := repo.Checkout(ctx, head); err == nil {
				return nil
			}
			if err := repo.CheckoutRemote(ctx, remote+"/"+head); err == nil {
				return nil
			}
		}
		return repo.Checkout(ctx, fmt.Sprintf("refs/gode-pr/%s/%d/head", remote, num))
	})
}

// applyPRSuggestionLocally applies a GitHub suggestion block to the local file when
// the current workspace is checked out on the PR's head branch.
func (a *App) applyPRSuggestionLocally(pt *prTab, th pr.ReviewThread, sug pr.SuggestionBlock) {
	if pt == nil || a.gitRepo == nil {
		return
	}
	curBranch := strings.TrimSpace(a.gitStatus.Branch)
	if pt.Summary.HeadRef != "" && !strings.EqualFold(curBranch, pt.Summary.HeadRef) {
		a.notifyToast(
			a.tr("当前不在该 PR 分支", "Not on PR Branch"),
			fmt.Sprintf(a.tr("请先通过顶部 Worktree ▾ 检出 %s 再应用代码建议", "Checkout %s via Worktree ▾ before applying suggestions"), pt.Summary.HeadRef),
			"warning",
		)
		return
	}
	startLine := th.StartLine
	endLine := th.Line
	if startLine <= 0 {
		startLine = endLine
	}
	if endLine <= 0 {
		endLine = startLine
	}
	if err := a.gitRepo.ApplySuggestionToFile(th.Path, startLine, endLine, sug.Code); err != nil {
		a.notifyToast(a.tr("应用代码建议失败", "Apply Suggestion Failed"), err.Error(), "error")
		return
	}
	pt.AppliedSuggestions[th.ID] = true
	a.refreshGit()
	if a.gitRepo != nil {
		a.syncOpenBufferFromDisk(filepath.Join(a.gitRepo.Root(), filepath.FromSlash(th.Path)))
	}
	a.notifyToast(a.tr("已应用代码建议到本地文件", "Applied Suggestion Locally"), fmt.Sprintf("%s:%d（可在 Git 变更区提交并推送）", th.Path, endLine), "ok")
}

// triggerPRAIReview opens or starts a dedicated read-only streaming AI Review
// conversation in Gode's right-hand AI Agent sidebar, and syncs its summary &
// file:line risk hotspots back into the PR Overview card. It NEVER posts comments
// or modifies GitHub automatically.
func (a *App) triggerPRAIReview(pt *prTab) {
	a.startPRAIReviewChat(pt, false)
}

func (a *App) openPRAIReviewSession(pt *prTab) bool {
	if pt == nil || pt.AIReviewSessionID == "" || a.ai.mgr == nil {
		return false
	}
	if _, _, _, ok := a.ai.mgr.SnapshotSession(pt.AIReviewSessionID); !ok {
		pt.AIReviewSessionID = ""
		return false
	}
	a.ai.show = true
	a.ai.popover = ""
	a.selectAIConversation(pt.AIReviewSessionID)
	a.ai.lastScrollSess = ""
	return true
}

func (a *App) startPRAIReviewChat(pt *prTab, forceNew bool) {
	if pt == nil {
		return
	}
	if a.ai.mgr == nil {
		a.initAI()
	}
	if a.ai.mgr == nil {
		pt.AIReviewErr = a.tr("AI 管理器未初始化", "AI manager is not initialized")
		return
	}
	if !forceNew && a.openPRAIReviewSession(pt) {
		pt.AIReviewExpanded = true
		return
	}

	bID, bKind, model := a.defaultAIBackendAndModel()
	approval := a.defaultAIApproval()
	if cur := a.currentAISessionSnapshot(); cur != nil {
		if cur.BackendID != "" && a.ai.mgr.Backend(cur.BackendID) != nil {
			bID = cur.BackendID
			bKind = cur.BackendKind
		}
		if cur.Model != "" {
			model = cur.Model
		}
		if cur.Approval != "" {
			approval = cur.Approval
		}
	}
	if bID == "" || a.ai.mgr.Backend(bID) == nil {
		if all := a.ai.mgr.Backends(); len(all) > 0 {
			bID = all[0].ID()
			bKind = all[0].Kind()
		}
	}
	if bID == "" || a.ai.mgr.Backend(bID) == nil {
		msg := a.tr("未找到可用的 AI 后端，请先在设置 → AI 与 MCP 中配置 CLI 或 API 预设",
			"No available AI backend; configure a CLI or API preset in Settings → AI & MCP")
		pt.AIReviewErr = msg
		pt.AIReviewExpanded = true
		a.notifyToast(a.tr("AI Review 无法启动", "AI Review Unavailable"), msg, "error")
		return
	}

	root := pt.RepoRoot
	if root == "" && a.eng != nil {
		root = a.eng.RootDir()
	}
	filePaths := make([]string, 0, len(pt.Files))
	for _, f := range pt.Files {
		if f.RelPath != "" {
			filePaths = append(filePaths, f.RelPath)
		}
	}
	var diffBuilder strings.Builder
	if pt.Detail != nil {
		// Prioritize core source files before tests/docs/lockfiles when building the context chip.
		const maxReviewDiffBytes = 20 * 1024
		appendFiles := func(wantTestsOrDocs bool) {
			for _, f := range pt.Detail.Files {
				if f.Patch == "" || diffBuilder.Len() >= maxReviewDiffBytes {
					continue
				}
				low := strings.ToLower(f.Path)
				isSecondary := strings.HasSuffix(low, "_test.go") ||
					strings.HasSuffix(low, ".md") ||
					strings.HasSuffix(low, ".lock") ||
					strings.HasSuffix(low, ".sum") ||
					strings.Contains(low, "mock")
				if isSecondary != wantTestsOrDocs {
					continue
				}
				chunk := "--- a/" + f.Path + "\n+++ b/" + f.Path + "\n" + f.Patch + "\n"
				if diffBuilder.Len()+len(chunk) > maxReviewDiffBytes {
					rem := maxReviewDiffBytes - diffBuilder.Len()
					if rem > 128 {
						diffBuilder.WriteString(chunk[:rem])
						diffBuilder.WriteString("\n... [truncated]\n")
					}
					break
				}
				diffBuilder.WriteString(chunk)
			}
		}
		appendFiles(false)
		appendFiles(true)
	}

	prompt, att := ai.BuildPRReviewChatPrompt(
		pt.Number,
		pt.Summary.Title,
		pt.Summary.HeadRef,
		pt.Summary.BaseRef,
		pt.Summary.Body,
		filePaths,
		diffBuilder.String(),
	)

	sess := ai.NewDraftSession(root, bID, bKind, model, ai.ModePlan, approval)
	shortTitle := strings.TrimSpace(pt.Summary.Title)
	if r := []rune(shortTitle); len(r) > 36 {
		shortTitle = string(r[:36]) + "…"
	}
	if shortTitle != "" {
		sess.Title = fmt.Sprintf("PR #%d Review · %s", pt.Number, shortTitle)
	} else {
		sess.Title = fmt.Sprintf("PR #%d Review", pt.Number)
	}
	a.ai.mgr.PutSession(sess)
	a.selectAIConversation(sess.ID)
	a.ai.show = true
	a.ai.popover = ""
	a.ai.forkNext = false
	a.ai.lastScrollSess = ""
	a.probeLocalCLIsAsync(false)

	pt.AIReviewSessionID = sess.ID
	pt.AIReviewSyncedMsgCount = 0
	pt.AIReviewSyncedTextLen = 0
	pt.AIReview = nil
	pt.AIReviewErr = ""
	pt.AIReviewLoading = true
	pt.AIReviewExpanded = true

	if err := a.ai.mgr.SendPrompt(sess, bID, prompt, []ai.ContextAttachment{att}, false); err != nil {
		pt.AIReviewLoading = false
		pt.AIReviewErr = err.Error()
		a.notifyToast(a.tr("启动 AI Review 对话失败", "Failed to Start AI Review Chat"), err.Error(), "error")
		return
	}
}

func extractAssistantMessageText(msg ai.Message) string {
	var sb strings.Builder
	for _, b := range msg.Blocks {
		if b.Type == "text" && b.Text != "" {
			if sb.Len() > 0 {
				sb.WriteString("\n\n")
			}
			sb.WriteString(b.Text)
		}
	}
	if sb.Len() > 0 {
		return sb.String()
	}
	return msg.Text
}

// syncPRAIReviewFromSession pulls live streaming status & parsed review findings
// from the PR's linked AI sidebar conversation without any blocking I/O.
func (a *App) syncPRAIReviewFromSession(pt *prTab) {
	if pt == nil || pt.AIReviewSessionID == "" || a.ai.mgr == nil {
		return
	}
	snap, running, _, ok := a.ai.mgr.SnapshotSession(pt.AIReviewSessionID)
	if !ok {
		pt.AIReviewLoading = false
		return
	}
	pt.AIReviewLoading = running

	var lastAsst *ai.Message
	for i := len(snap.Messages) - 1; i >= 0; i-- {
		if snap.Messages[i].Role == "assistant" {
			m := snap.Messages[i]
			lastAsst = &m
			break
		}
	}
	if lastAsst == nil {
		return
	}
	if strings.TrimSpace(lastAsst.Error) != "" && !running {
		pt.AIReviewErr = strings.TrimSpace(lastAsst.Error)
	} else if running {
		pt.AIReviewErr = ""
	}
	text := strings.TrimSpace(extractAssistantMessageText(*lastAsst))
	if text == "" {
		return
	}
	if len(snap.Messages) == pt.AIReviewSyncedMsgCount && len(text) == pt.AIReviewSyncedTextLen && pt.AIReview != nil {
		return
	}
	knownFiles := make([]string, 0, len(pt.Files))
	for _, f := range pt.Files {
		if f.RelPath != "" {
			knownFiles = append(knownFiles, f.RelPath)
		}
	}
	if rep, parsed := ai.ParsePRReviewReport(text, knownFiles); parsed {
		pt.AIReview = &rep
		pt.AIReviewSyncedMsgCount = len(snap.Messages)
		pt.AIReviewSyncedTextLen = len(text)
	}
}

// prefillPRInlineCommentFromHotspot jumps to the hotspot's file/line in Files diff
// and pre-populates the LOCAL inline comment composer (never auto-posting to GitHub).
func (a *App) prefillPRInlineCommentFromHotspot(pt *prTab, h ai.PRReviewHotspot) {
	if pt == nil {
		return
	}
	a.jumpPRToFileLine(pt, h.FilePath, h.Line)
	line := h.Line
	if line <= 0 {
		line = 1
	}
	filePath := filepath.ToSlash(strings.TrimSpace(h.FilePath))
	if pt.ActiveFileIdx >= 0 && pt.ActiveFileIdx < len(pt.Files) {
		filePath = filepath.ToSlash(pt.Files[pt.ActiveFileIdx].RelPath)
	}
	pt.Composer = &prInlineComposer{
		FilePath: filePath,
		Line:     line,
		Side:     "RIGHT",
		Text:     strings.TrimSpace(h.Note),
	}
}

func prHotspotDraftKey(h ai.PRReviewHotspot) string {
	return fmt.Sprintf("%s:%d", filepath.ToSlash(strings.TrimSpace(h.FilePath)), h.Line)
}

func formatHotspotDraftComment(h ai.PRReviewHotspot) string {
	sev := strings.ToUpper(strings.TrimSpace(h.Severity))
	note := strings.TrimSpace(h.Note)
	if sev != "" && !strings.HasPrefix(strings.ToUpper(note), "["+sev+"]") {
		return fmt.Sprintf("[%s] %s", sev, note)
	}
	return note
}

// addHotspotAsPendingReview saves one AI-identified risk hotspot as a private
// GitHub Pending review comment (never published until the user explicitly submits).
func (a *App) addHotspotAsPendingReview(pt *prTab, h ai.PRReviewHotspot) {
	if pt == nil || pt.ActionBusy != "" {
		return
	}
	if pt.DraftedHotspots == nil {
		pt.DraftedHotspots = make(map[string]bool)
	}
	key := prHotspotDraftKey(h)
	if pt.DraftedHotspots[key] {
		return
	}
	line := h.Line
	if line <= 0 {
		line = 1
	}
	filePath := filepath.ToSlash(strings.TrimSpace(h.FilePath))
	if filePath == "" {
		return
	}
	body := formatHotspotDraftComment(h)
	if body == "" {
		return
	}
	pt.ActionBusy = "pending:" + key
	prov := a.prProvider()
	ref := pt.RepoRef
	pendingReviewID := ""
	if pt.Detail != nil {
		pendingReviewID = pt.Detail.PendingReviewID
	}
	params := pr.AddInlineCommentParams{
		PRNumber:        pt.Number,
		PRNodeID:        pt.Summary.ID,
		PendingReviewID: pendingReviewID,
		CommitSHA:       pt.Summary.HeadSHA,
		Path:            filePath,
		Line:            line,
		Side:            "RIGHT",
		Body:            body,
		AsPending:       true,
	}

	run := func() (*pr.ReviewThread, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return prov.AddInlineComment(ctx, ref, params)
	}
	apply := func(th *pr.ReviewThread, err error) {
		pt.ActionBusy = ""
		if err != nil {
			a.notifyToast(a.tr("加入待提交 Review 失败", "Add Pending Draft Failed"), err.Error(), "error")
			return
		}
		pt.DraftedHotspots[key] = true
		if pt.Detail != nil && th != nil {
			pt.Detail.Threads = append(pt.Detail.Threads, *th)
			if th.IsPending && th.ReviewID != "" {
				pt.Detail.PendingReviewID = th.ReviewID
			}
		}
		a.notifyToast(a.tr("已加入待提交 Review 草稿", "Added to Pending Review"), fmt.Sprintf("%s:%d（点顶部 Review ▾ 确认后才会发出）", filePath, line), "ok")
	}
	if a.isHeadless() {
		th, err := run()
		apply(th, err)
		return
	}
	if a.winClosed.Load() {
		return
	}
	go func() {
		th, err := run()
		a.postUI(func() { apply(th, err) })
	}()
}

// addAllHotspotsAsPendingReview batches all undrafted AI review hotspots into
// the user's private Pending review queue so they can inspect and submit once.
func (a *App) addAllHotspotsAsPendingReview(pt *prTab) {
	if pt == nil || pt.AIReview == nil || pt.ActionBusy != "" {
		return
	}
	if pt.DraftedHotspots == nil {
		pt.DraftedHotspots = make(map[string]bool)
	}
	var todo []ai.PRReviewHotspot
	for _, h := range pt.AIReview.Hotspots {
		if strings.TrimSpace(h.FilePath) == "" || strings.TrimSpace(h.Note) == "" {
			continue
		}
		if pt.DraftedHotspots[prHotspotDraftKey(h)] {
			continue
		}
		todo = append(todo, h)
	}
	if len(todo) == 0 {
		return
	}
	pt.ActionBusy = "pending:all"
	prov := a.prProvider()
	ref := pt.RepoRef
	prNum := pt.Number
	prNodeID := pt.Summary.ID
	headSHA := pt.Summary.HeadSHA
	initPendingID := ""
	if pt.Detail != nil {
		initPendingID = pt.Detail.PendingReviewID
	}

	type batchResult struct {
		added     []*pr.ReviewThread
		addedKeys []string
		pendingID string
		firstErr  error
	}
	run := func() batchResult {
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		var res batchResult
		res.pendingID = initPendingID
		for _, h := range todo {
			line := h.Line
			if line <= 0 {
				line = 1
			}
			th, err := prov.AddInlineComment(ctx, ref, pr.AddInlineCommentParams{
				PRNumber:        prNum,
				PRNodeID:        prNodeID,
				PendingReviewID: res.pendingID,
				CommitSHA:       headSHA,
				Path:            filepath.ToSlash(strings.TrimSpace(h.FilePath)),
				Line:            line,
				Side:            "RIGHT",
				Body:            formatHotspotDraftComment(h),
				AsPending:       true,
			})
			if err != nil {
				if res.firstErr == nil {
					res.firstErr = err
				}
				continue
			}
			if th != nil {
				res.added = append(res.added, th)
				if th.IsPending && th.ReviewID != "" {
					res.pendingID = th.ReviewID
				}
			}
			res.addedKeys = append(res.addedKeys, prHotspotDraftKey(h))
		}
		return res
	}
	apply := func(res batchResult) {
		pt.ActionBusy = ""
		for _, k := range res.addedKeys {
			pt.DraftedHotspots[k] = true
		}
		if pt.Detail != nil {
			for _, th := range res.added {
				pt.Detail.Threads = append(pt.Detail.Threads, *th)
			}
			if res.pendingID != "" {
				pt.Detail.PendingReviewID = res.pendingID
			}
		}
		if len(res.addedKeys) > 0 {
			a.notifyToast(
				a.tr("已批量加入待提交 Review", "Added Hotspots to Pending Review"),
				fmt.Sprintf(a.tr("已加入 %d 条草稿，审阅后点顶部 Review ▾ 一次性发出", "Added %d pending draft(s); click Review ▾ to confirm and submit"), len(res.addedKeys)),
				"ok",
			)
		} else if res.firstErr != nil {
			a.notifyToast(a.tr("批量加入待提交 Review 失败", "Batch Pending Draft Failed"), res.firstErr.Error(), "error")
		}
	}
	if a.isHeadless() {
		apply(run())
		return
	}
	if a.winClosed.Load() {
		return
	}
	go func() {
		res := run()
		a.postUI(func() { apply(res) })
	}()
}

// countPendingPRThreads returns how many unresolved pending review threads exist on pt.
func countPendingPRThreads(pt *prTab) int {
	if pt == nil || pt.Detail == nil {
		return 0
	}
	n := 0
	for _, th := range pt.Detail.Threads {
		if th.IsPending {
			n++
		}
	}
	return n
}

func formatRelativeTimeShort(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "刚刚"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	default:
		return t.Format("01-02")
	}
}

func ensurePRMarkdownOptions(a *App, services ui.Services, p theme.Palette, pt *prTab) (*markdown.Options, *markdown.Options) {
	bodySize := float32(a.cfg.FontSize)
	if bodySize <= 0 {
		bodySize = 13.5
	}
	baseDir := pt.RepoRoot
	if baseDir == "" && a.eng != nil {
		baseDir = a.eng.RootDir()
	}
	if pt.mdOpts == nil {
		pt.mdOpts = &markdown.Options{}
		pt.cmOpts = &markdown.Options{}
		pt.mdPalette = ""
	}
	if pt.mdOpts.Theme == nil || pt.mdPalette != string(p.ID) || pt.mdDark != p.Dark || pt.mdFontSize != bodySize {
		pt.mdOpts.Theme = buildMarkdownTheme(p, bodySize)
		if pt.cmOpts != nil {
			pt.cmOpts.Theme = buildMarkdownTheme(p, max(11.5, bodySize-1.5))
		}
		pt.mdPalette = string(p.ID)
		pt.mdDark = p.Dark
		pt.mdFontSize = bodySize
	}
	opts := pt.mdOpts
	cmOpts := pt.cmOpts
	onLink := func(rawURL string) {
		rawURL = strings.TrimSpace(rawURL)
		if rawURL == "" {
			return
		}
		a.handleMarkdownLink(services, baseDir, opts, rawURL)
	}
	codeLink := func(code string) (string, bool) {
		cand := strings.TrimSpace(code)
		if cand == "" || strings.ContainsAny(cand, " \t\n") || !strings.ContainsAny(cand, "./:") {
			return "", false
		}
		targetPath, _, _ := parseLocalFileLink(cand)
		if targetPath == "" {
			return "", false
		}
		if resolved := a.resolveMarkdownTarget(baseDir, targetPath); resolved != "" {
			return cand, true
		}
		return "", false
	}
	opts.OnLink = onLink
	opts.CodeLink = codeLink
	if cmOpts != nil {
		cmOpts.OnLink = onLink
		cmOpts.CodeLink = codeLink
	}
	return opts, cmOpts
}

func (a *App) openPRLabelModal(pt *prTab) {
	if pt == nil {
		return
	}
	selected := make(map[string]bool)
	names := make(map[string]string)
	curLabels := pt.Summary.Labels
	if pt.Detail != nil && len(pt.Detail.PR.Labels) > 0 {
		curLabels = pt.Detail.PR.Labels
	}
	for _, lb := range curLabels {
		name := strings.TrimSpace(lb.Name)
		if name == "" {
			continue
		}
		low := strings.ToLower(name)
		selected[low] = true
		names[low] = name
	}
	cache := a.prRepoCacheFor(pt.RepoRoot)
	avail := append([]pr.Label(nil), cache.Labels...)
	a.pr.labelModal = prLabelModalState{
		Open:      true,
		TabKey:    pt.Key,
		Selected:  selected,
		Names:     names,
		Available: avail,
	}
	a.loadPRRepoLabels(pt, !cache.LabelsLoaded)
}

func (a *App) loadPRRepoLabels(pt *prTab, force bool) {
	if pt == nil {
		return
	}
	cache := a.prRepoCacheFor(pt.RepoRoot)
	if !force && cache.LabelsLoaded {
		a.pr.labelModal.Available = append([]pr.Label(nil), cache.Labels...)
		a.pr.labelModal.Loading = false
		return
	}
	a.pr.labelModal.Loading = true
	a.pr.labelModal.Err = ""
	prov := a.prProvider()
	ref := pt.RepoRef
	root := pt.RepoRoot
	tabKey := pt.Key

	run := func() ([]pr.Label, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return prov.ListRepoLabels(ctx, ref)
	}
	apply := func(labels []pr.Label, err error) {
		c := a.prRepoCacheFor(root)
		if err == nil {
			c.Labels = labels
			c.LabelsLoaded = true
		}
		if !a.pr.labelModal.Open || a.pr.labelModal.TabKey != tabKey {
			return
		}
		a.pr.labelModal.Loading = false
		if err != nil {
			a.pr.labelModal.Err = err.Error()
			return
		}
		a.pr.labelModal.Available = append([]pr.Label(nil), labels...)
	}
	if a.isHeadless() {
		labels, err := run()
		apply(labels, err)
		return
	}
	if a.winClosed.Load() {
		return
	}
	go func() {
		labels, err := run()
		a.postUI(func() { apply(labels, err) })
	}()
}

func (a *App) togglePRModalLabel(name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	m := &a.pr.labelModal
	if m.Selected == nil {
		m.Selected = make(map[string]bool)
	}
	if m.Names == nil {
		m.Names = make(map[string]string)
	}
	low := strings.ToLower(name)
	if m.Selected[low] {
		delete(m.Selected, low)
		delete(m.Names, low)
		return
	}
	m.Selected[low] = true
	m.Names[low] = name
}

func (a *App) addCustomPRModalLabel(name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	m := &a.pr.labelModal
	if m.Selected == nil {
		m.Selected = make(map[string]bool)
	}
	if m.Names == nil {
		m.Names = make(map[string]string)
	}
	low := strings.ToLower(name)
	// Preserve canonical casing if the label already exists in repo labels.
	for _, lb := range m.Available {
		if strings.EqualFold(lb.Name, name) {
			name = lb.Name
			break
		}
	}
	m.Selected[low] = true
	m.Names[low] = name
	m.Search = ""
}

func (a *App) submitPRLabelModal() {
	m := &a.pr.labelModal
	if !m.Open || m.Submitting {
		return
	}
	var pt *prTab
	for _, t := range a.pr.tabs {
		if t.Key == m.TabKey {
			pt = t
			break
		}
	}
	if pt == nil {
		m.Open = false
		return
	}
	// Preserve deterministic order: available repo labels first, then any custom labels sorted.
	labels := make([]string, 0, len(m.Selected))
	added := make(map[string]bool, len(m.Selected))
	for _, lb := range m.Available {
		low := strings.ToLower(strings.TrimSpace(lb.Name))
		if m.Selected[low] && !added[low] {
			labels = append(labels, lb.Name)
			added[low] = true
		}
	}
	var extras []string
	for low, ok := range m.Selected {
		if !ok || added[low] {
			continue
		}
		if name := strings.TrimSpace(m.Names[low]); name != "" {
			extras = append(extras, name)
		}
	}
	slices.Sort(extras)
	labels = append(labels, extras...)

	m.Submitting = true
	m.Err = ""
	prov := a.prProvider()
	ref := pt.RepoRef
	num := pt.Number

	run := func() ([]pr.Label, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return prov.SetPRLabels(ctx, ref, num, labels)
	}
	apply := func(updated []pr.Label, err error) {
		a.pr.labelModal.Submitting = false
		if err != nil {
			a.pr.labelModal.Err = err.Error()
			return
		}
		pt.Summary.Labels = updated
		if pt.Detail != nil {
			pt.Detail.PR.Labels = updated
		}
		cache := a.prRepoCacheFor(pt.RepoRoot)
		for i := range cache.PRs {
			if cache.PRs[i].Number == num {
				cache.PRs[i].Labels = updated
				break
			}
		}
		if cache.CurrentBranchPR != nil && cache.CurrentBranchPR.Number == num {
			cache.CurrentBranchPR.Labels = updated
		}
		a.pr.labelModal.Open = false
		a.notifyToast(a.tr("已更新 PR 标签", "PR Labels Updated"), fmt.Sprintf("#%d · %d %s", num, len(updated), a.tr("个标签", "labels")), "ok")
	}
	if a.isHeadless() {
		updated, err := run()
		apply(updated, err)
		return
	}
	if a.winClosed.Load() {
		return
	}
	go func() {
		updated, err := run()
		a.postUI(func() { apply(updated, err) })
	}()
}

// prTabAvailableWidth estimates the live content width of the PR editor island
// (window width minus any open left sidebar and right AI sidebar).
func (a *App) prTabAvailableWidth(c *ui.Context) float32 {
	winW, _ := c.Size()
	if winW <= 0 {
		return 0
	}
	avail := winW - 2*theme.IslandMargin
	if a.showSidebar {
		sbW := a.sidebarWidth
		if sbW <= 0 {
			sbW = 240
		}
		avail -= sbW + theme.IslandGap
	}
	if a.ai.show {
		aiW := a.ai.width
		if aiW <= 0 {
			aiW = aiSidebarDefaultW
		}
		avail -= aiW + theme.IslandGap
	}
	if avail < 320 {
		avail = 320
	}
	return avail
}

func (a *App) startEditingPRTitle(pt *prTab) {
	if pt == nil || pt.TitleSaving {
		return
	}
	title := strings.TrimSpace(pt.Summary.Title)
	if pt.Detail != nil && strings.TrimSpace(pt.Detail.PR.Title) != "" {
		title = strings.TrimSpace(pt.Detail.PR.Title)
	}
	pt.TitleDraft = title
	pt.EditingTitle = true
}

func (a *App) cancelEditingPRTitle(pt *prTab) {
	if pt == nil || pt.TitleSaving {
		return
	}
	pt.EditingTitle = false
}

func (a *App) savePRTitle(pt *prTab) {
	if pt == nil || !pt.EditingTitle || pt.TitleSaving {
		return
	}
	newTitle := strings.TrimSpace(pt.TitleDraft)
	if newTitle == "" {
		a.notifyToast(a.tr("标题不能为空", "Title Cannot Be Empty"), a.tr("请输入有效的 PR 标题", "Enter a non-empty Pull Request title"), "warning")
		return
	}
	curTitle := strings.TrimSpace(pt.Summary.Title)
	if pt.Detail != nil && strings.TrimSpace(pt.Detail.PR.Title) != "" {
		curTitle = strings.TrimSpace(pt.Detail.PR.Title)
	}
	if newTitle == curTitle {
		pt.EditingTitle = false
		return
	}

	pt.TitleSaving = true
	prov := a.prProvider()
	ref := pt.RepoRef
	num := pt.Number

	run := func() (*pr.PullRequest, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return prov.UpdatePR(ctx, ref, num, pr.UpdatePRParams{Title: &newTitle})
	}
	apply := func(updated *pr.PullRequest, err error) {
		pt.TitleSaving = false
		if err != nil {
			a.notifyToast(a.tr("修改 PR 标题失败", "Update PR Title Failed"), err.Error(), "error")
			return
		}
		finalTitle := newTitle
		if updated != nil && strings.TrimSpace(updated.Title) != "" {
			finalTitle = strings.TrimSpace(updated.Title)
		}
		pt.Summary.Title = finalTitle
		if pt.Detail != nil {
			pt.Detail.PR.Title = finalTitle
		}
		cache := a.prRepoCacheFor(pt.RepoRoot)
		for i := range cache.PRs {
			if cache.PRs[i].Number == num {
				cache.PRs[i].Title = finalTitle
				break
			}
		}
		if cache.CurrentBranchPR != nil && cache.CurrentBranchPR.Number == num {
			cache.CurrentBranchPR.Title = finalTitle
		}
		pt.EditingTitle = false
		a.notifyToast(a.tr("已更新 PR 标题", "PR Title Updated"), fmt.Sprintf("#%d · %s", num, finalTitle), "ok")
	}
	if a.isHeadless() {
		updated, err := run()
		apply(updated, err)
		return
	}
	if a.winClosed.Load() {
		return
	}
	go func() {
		updated, err := run()
		a.postUI(func() { apply(updated, err) })
	}()
}

// formatPRThreadForCopy returns clean clipboard-ready text for a review thread
// (stripping hidden HTML metadata comments).
func formatPRThreadForCopy(th pr.ReviewThread) string {
	if len(th.Comments) == 0 {
		return ""
	}
	if len(th.Comments) == 1 {
		return pr.SanitizeMarkdown(th.Comments[0].Body)
	}
	var sb strings.Builder
	if th.Path != "" {
		if line := prThreadAnchorLine(th); line > 0 {
			fmt.Fprintf(&sb, "%s:%d\n\n", th.Path, line)
		} else {
			fmt.Fprintf(&sb, "%s\n\n", th.Path)
		}
	}
	for i, cm := range th.Comments {
		body := pr.SanitizeMarkdown(cm.Body)
		if body == "" {
			continue
		}
		if i > 0 {
			sb.WriteString("\n\n---\n\n")
		}
		fmt.Fprintf(&sb, "@%s:\n%s", prUserLogin(cm.Author), body)
	}
	return strings.TrimSpace(sb.String())
}

// extractPRDiffSnippet finds the diff hunk around filePath:line in pt.Files
// so an attached PR comment carries the surrounding code context into AI chat.
func extractPRDiffSnippet(pt *prTab, filePath string, line int) string {
	if pt == nil || strings.TrimSpace(filePath) == "" {
		return ""
	}
	norm := filepath.ToSlash(strings.TrimSpace(filePath))
	for _, f := range pt.Files {
		if filepath.ToSlash(f.RelPath) != norm {
			continue
		}
		for _, h := range f.Hunks {
			matched := line <= 0
			if !matched {
				for _, l := range h.CtxBefore {
					if l.Num == line {
						matched = true
						break
					}
				}
			}
			if !matched {
				for _, l := range h.RightLines {
					if l.Num == line {
						matched = true
						break
					}
				}
			}
			if !matched {
				for _, l := range h.LeftLines {
					if l.Num == line {
						matched = true
						break
					}
				}
			}
			if !matched {
				for _, l := range h.CtxAfter {
					if l.Num == line {
						matched = true
						break
					}
				}
			}
			if !matched && h.NewStart > 0 && line >= h.NewStart && line <= h.NewStart+max(h.NewCount, 1) {
				matched = true
			}
			if !matched {
				continue
			}
			var sb strings.Builder
			if h.Header != "" {
				sb.WriteString(h.Header)
				sb.WriteByte('\n')
			}
			written := 0
			const maxLines = 40
			appendSlice := func(prefix string, items []git.DiffLine) {
				for _, l := range items {
					if written >= maxLines {
						return
					}
					sb.WriteString(prefix)
					sb.WriteString(l.Text)
					sb.WriteByte('\n')
					written++
				}
			}
			appendSlice(" ", h.CtxBefore)
			appendSlice("-", h.LeftLines)
			appendSlice("+", h.RightLines)
			appendSlice(" ", h.CtxAfter)
			return strings.TrimRight(sb.String(), "\n")
		}
		break
	}
	return ""
}

// attachPRThreadToAI attaches a review thread (plus nearby diff snippet) to the
// right AI sidebar composer without auto-sending, so the user can ask AI to fix
// the code, explain the comment, or draft a reply.
func (a *App) attachPRThreadToAI(c *ui.Context, pt *prTab, th pr.ReviewThread) {
	if pt == nil {
		return
	}
	if a.ai.mgr == nil {
		a.initAI()
	}
	a.openAISidebar(c)

	dispLine := prThreadAnchorLine(th)
	label := fmt.Sprintf("PR #%d 评论", pt.Number)
	if th.Path != "" {
		base := filepath.Base(filepath.ToSlash(th.Path))
		if dispLine > 0 {
			label = fmt.Sprintf("PR #%d · %s:%d", pt.Number, base, dispLine)
		} else {
			label = fmt.Sprintf("PR #%d · %s", pt.Number, base)
		}
	}

	prInfo := pt.Summary
	if pt.Detail != nil && pt.Detail.PR.Number > 0 {
		prInfo = pt.Detail.PR
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Pull Request #%d: %s\n", pt.Number, strings.TrimSpace(prInfo.Title))
	if prInfo.HeadRef != "" || prInfo.BaseRef != "" {
		fmt.Fprintf(&sb, "Branches: %s -> %s\n", prInfo.HeadRef, prInfo.BaseRef)
	}
	if th.Path != "" {
		if dispLine > 0 {
			fmt.Fprintf(&sb, "Location: %s:%d (%s)\n", th.Path, dispLine, normalizePRSide(th.Side))
		} else {
			fmt.Fprintf(&sb, "File: %s\n", th.Path)
		}
	}
	if th.IsPending {
		sb.WriteString("Status: Pending draft\n")
	} else if th.IsResolved {
		sb.WriteString("Status: Resolved\n")
	}
	sb.WriteString("\n### Review Comment Thread\n")
	for i, cm := range th.Comments {
		body := pr.SanitizeMarkdown(cm.Body)
		if body == "" {
			continue
		}
		if i > 0 {
			sb.WriteString("\n---\n")
		}
		fmt.Fprintf(&sb, "@%s:\n%s\n", prUserLogin(cm.Author), body)
	}
	if snip := extractPRDiffSnippet(pt, th.Path, dispLine); snip != "" {
		sb.WriteString("\n### Surrounding Diff\n```diff\n")
		sb.WriteString(snip)
		sb.WriteString("\n```\n")
	}

	startLine := th.StartLine
	if startLine <= 0 {
		startLine = dispLine
	}
	a.addAIAttachment(ai.ContextAttachment{
		Kind:      "pr",
		Label:     label,
		Path:      th.Path,
		StartLine: startLine,
		EndLine:   dispLine,
		Content:   strings.TrimSpace(sb.String()),
	})
	a.notifyToast(a.tr("已将评论带入 AI 对话", "Comment Attached to AI"), label, "ok")
}

// attachPRCommentToAI attaches a general PR timeline comment to the AI sidebar composer.
func (a *App) attachPRCommentToAI(c *ui.Context, pt *prTab, cm pr.Comment) {
	if pt == nil {
		return
	}
	if a.ai.mgr == nil {
		a.initAI()
	}
	a.openAISidebar(c)

	author := prUserLogin(cm.Author)
	label := fmt.Sprintf("PR #%d · @%s", pt.Number, author)
	prInfo := pt.Summary
	if pt.Detail != nil && pt.Detail.PR.Number > 0 {
		prInfo = pt.Detail.PR
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Pull Request #%d: %s\n", pt.Number, strings.TrimSpace(prInfo.Title))
	if prInfo.HeadRef != "" || prInfo.BaseRef != "" {
		fmt.Fprintf(&sb, "Branches: %s -> %s\n", prInfo.HeadRef, prInfo.BaseRef)
	}
	fmt.Fprintf(&sb, "\n### Comment by @%s\n%s\n", author, pr.SanitizeMarkdown(cm.Body))

	a.addAIAttachment(ai.ContextAttachment{
		Kind:    "pr",
		Label:   label,
		Content: strings.TrimSpace(sb.String()),
	})
	a.notifyToast(a.tr("已将评论带入 AI 对话", "Comment Attached to AI"), label, "ok")
}

// attachPRToAI attaches the entire Pull Request (metadata, description, changed files,
// open review threads, check statuses, and prioritized diff excerpt) as a context chip
// in the right AI sidebar composer without auto-sending.
func (a *App) attachPRToAI(c *ui.Context, pt *prTab) {
	if pt == nil {
		return
	}
	if a.ai.mgr == nil {
		a.initAI()
	}
	a.openAISidebar(c)

	prInfo := pt.Summary
	if pt.Detail != nil && pt.Detail.PR.Number > 0 {
		prInfo = pt.Detail.PR
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Pull Request #%d: %s\n", pt.Number, strings.TrimSpace(prInfo.Title))
	fmt.Fprintf(&sb, "State: %s\n", prInfo.State)
	if prInfo.HeadRef != "" || prInfo.BaseRef != "" {
		fmt.Fprintf(&sb, "Branches: %s -> %s\n", prInfo.HeadRef, prInfo.BaseRef)
	}
	if au := prUserLogin(prInfo.Author); au != "" {
		fmt.Fprintf(&sb, "Author: @%s\n", au)
	}
	if len(prInfo.Labels) > 0 {
		names := make([]string, 0, len(prInfo.Labels))
		for _, lb := range prInfo.Labels {
			if lb.Name != "" {
				names = append(names, lb.Name)
			}
		}
		if len(names) > 0 {
			fmt.Fprintf(&sb, "Labels: %s\n", strings.Join(names, ", "))
		}
	}
	if prInfo.URL != "" {
		fmt.Fprintf(&sb, "URL: %s\n", prInfo.URL)
	}
	if body := pr.SanitizeMarkdown(prInfo.Body); body != "" {
		if len(body) > 4000 {
			body = truncatePRUTF8Bytes(body, 4000) + "\n... [truncated]"
		}
		sb.WriteString("\n### Description\n")
		sb.WriteString(body)
		sb.WriteByte('\n')
	}
	if pt.Detail != nil {
		if len(pt.Detail.Files) > 0 {
			sb.WriteString("\n### Changed Files\n")
			for _, f := range pt.Detail.Files {
				fmt.Fprintf(&sb, "- %s (+%d -%d)\n", f.Path, f.Additions, f.Deletions)
			}
		}
		if len(pt.Detail.Checks) > 0 {
			sb.WriteString("\n### Checks\n")
			for _, chk := range pt.Detail.Checks {
				status := chk.Conclusion
				if status == "" {
					status = chk.Status
				}
				fmt.Fprintf(&sb, "- %s: %s\n", chk.Name, status)
			}
		}
		// Include open review threads (capped cleanly so context stays focused).
		openThreads := 0
		for _, th := range pt.Detail.Threads {
			if th.IsResolved || len(th.Comments) == 0 {
				continue
			}
			if openThreads == 0 {
				sb.WriteString("\n### Open Review Comments\n")
			}
			openThreads++
			if openThreads > 12 {
				sb.WriteString("- ... (additional open threads omitted)\n")
				break
			}
			loc := th.Path
			if ln := prThreadAnchorLine(th); ln > 0 {
				loc = fmt.Sprintf("%s:%d", th.Path, ln)
			}
			txt := pr.SanitizeMarkdown(th.Comments[0].Body)
			if len(txt) > 500 {
				txt = truncatePRUTF8Bytes(txt, 500) + "…"
			}
			fmt.Fprintf(&sb, "- [%s] @%s: %s\n", loc, prUserLogin(th.Comments[0].Author), txt)
		}
		// Include prioritized diff excerpt (up to 16 KB).
		const maxPRCtxDiff = 16 * 1024
		var diffBuf strings.Builder
		appendDiffs := func(secondary bool) {
			for _, f := range pt.Detail.Files {
				if f.Patch == "" || diffBuf.Len() >= maxPRCtxDiff {
					continue
				}
				low := strings.ToLower(f.Path)
				isSec := strings.HasSuffix(low, "_test.go") || strings.HasSuffix(low, ".md") || strings.HasSuffix(low, ".lock") || strings.HasSuffix(low, ".sum")
				if isSec != secondary {
					continue
				}
				chunk := "--- a/" + f.Path + "\n+++ b/" + f.Path + "\n" + f.Patch + "\n"
				if diffBuf.Len()+len(chunk) > maxPRCtxDiff {
					rem := maxPRCtxDiff - diffBuf.Len()
					if rem > 128 {
						diffBuf.WriteString(truncatePRUTF8Bytes(chunk, rem))
						diffBuf.WriteString("\n... [truncated]\n")
					}
					break
				}
				diffBuf.WriteString(chunk)
			}
		}
		appendDiffs(false)
		appendDiffs(true)
		if diffBuf.Len() > 0 {
			sb.WriteString("\n### Diff\n```diff\n")
			sb.WriteString(diffBuf.String())
			sb.WriteString("```\n")
		}
	}

	label := fmt.Sprintf("PR #%d", pt.Number)
	a.addAIAttachment(ai.ContextAttachment{
		Kind:    "pr",
		Label:   label,
		Content: strings.TrimSpace(sb.String()),
	})
	a.notifyToast(a.tr("已将 PR 带入 AI 对话", "PR Attached to AI"), fmt.Sprintf("#%d · %s", pt.Number, prInfo.Title), "ok")
}

// attachPRSummaryToAI attaches a PR from the sidebar list (reusing its open tab detail if loaded).
func (a *App) attachPRSummaryToAI(c *ui.Context, repoRoot string, ref pr.RepoRef, item pr.PullRequest) {
	key := a.prTabKey(repoRoot, item.Number)
	for _, t := range a.pr.tabs {
		if t.Key == key {
			a.attachPRToAI(c, t)
			return
		}
	}
	tmp := &prTab{
		Key:      key,
		RepoRoot: repoRoot,
		RepoRef:  ref,
		Number:   item.Number,
		Summary:  item,
	}
	a.attachPRToAI(c, tmp)
}

func truncatePRUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes || maxBytes <= 0 {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func (a *App) hasPRModalOpen() bool {
	return a.pr.createModal.Open || a.pr.reviewModal.Open || a.pr.reviewerModal.Open || a.pr.labelModal.Open
}

func (a *App) closeAllPRModals() {
	a.pr.createModal.Open = false
	a.pr.reviewModal.Open = false
	a.pr.reviewerModal.Open = false
	a.pr.labelModal.Open = false
}
