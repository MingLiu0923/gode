package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"gode/internal/buildinfo"
	"gode/internal/config"
	"gode/internal/dap"
	"gode/internal/engine"
	"gode/internal/git"
	"gode/internal/keymap"
	"gode/internal/theme"
)

type engineDiagnostic = engine.DiagnosticInfo

type editorTab struct {
	doc              *engine.Document
	editor           *editor.State
	diff             *editor.DiffState
	lastVersion      uint64
	outline          []engine.SymbolEntry
	outlineVersion   uint64
	outlineLoaded    bool
	headLoaded       bool
	compOpen         bool
	compSeenThisTick bool
	compSelLabel     string
	compSelDetail    string
	compVer          uint64
	lspInlays        []editor.Inlay
	lspInlaysVer     uint64
	lspInlaysLoading bool
	sigHelp          *engine.SignatureHelpInfo
	sigHelpOff       int
	sigHelpVer       uint64
	blocksVer        uint64
	blocksDark       bool
	blocksEnabled    bool
}

type navEntry struct {
	absPath string
	line    int
	col     int
}

// App drives the Winc-Island MyGo native GUI backed by a live engine.Engine.
type App struct {
	eng               *engine.Engine
	mcpLabel          string
	onWorkspaceSwitch func(*engine.Engine)

	cfgPath  string
	cfg      config.Settings
	bindings []keymap.Binding

	win           *mygo.Window
	files         []engine.FileEntry
	workspaceDirs []string
	openOrder      []string // ordered clean absPaths shown in the top tab strip
	tabMRU         []string // MRU order for ⌃Tab switcher
	recentFiles    []string // GoLand ⌘E persistent recent files (includes closed files, max 30)
	activeAbs      string   // active tab's clean absPath
	provisionalAbs string   // Winc-style preview tab slot (italic; replaced on next single-click)
	splitOpen      bool     // Winc side-by-side Split Editor open
	splitWidth     float32  // left pane width when split is open
	splitAbs       string   // file shown in right split pane
	splitEditor    *editor.State
	tabs           map[string]*editorTab
	expandedDirs  map[string]bool
	treeFilter    string
	treeFilterOpen bool
	treeScroll    ui.ScrollState
	treeSelectedDir string
	pendingTreeReveal string
	treeEditMode  string // "", "new_file", "new_folder", "rename"
	treeEditTarget string
	treeEditValue string
	treeEditErr   string

	// Winc Island layout state
	showSidebar  bool
	sidebarTab   int // 0=Files, 1=Search, 2=Changes
	sidebarWidth float32
	outlineOpen  bool
	showBottom   bool
	panelMax     bool
	bottomHeight float32
	rightPanelW  float32
	bottomTab    int
	page         int // 0 = Editor, 1 = Changes (Diff)
	diffLayout   int // 0 = Split, 1 = Unified

	// Overlays & modals
	quickOpen         bool
	quickQuery        string
	quickSelIdx       int
	cmdPaletteOpen    bool
	cmdPaletteQuery   string
	cmdPaletteIdx     int
	symbolPickerOpen  bool
	symbolPickerQuery string
	symbolPickerIdx   int
	findBarOpen       bool
	findReplaceOpen   bool
	findQuery         string
	findReplaceText   string
	findCase          bool
	findRegex         bool
	findMatchIdx      int
	renameOpen        bool
	renameDoc         *engine.Document
	renameOffset      int
	renameOldName     string
	renameNewName     string
	renameLoading     bool
	renameErr         string
	quickFixOpen      bool
	quickFixItems     []engine.CodeActionInfo
	quickFixSelIdx    int
	quickFixLoading   bool
	quickFixErr       string
	projectPickerOpen bool
	dirtyCloseOpen    bool
	dirtyCloseAbs     string
	gotoLineOpen      bool
	gotoLineInput     string
	aiReviewOpen      bool
	wsSymbolsOpen     bool
	wsSymbolsQuery    string
	wsSymbolsItems    []engine.SymbolEntry
	wsSymbolsIdx      int
	wsSymbolsLoading  bool
	wsSymbolsErr      string
	bookmarks         []bookmarkEntry
	bookmarksOpen     bool
	attachPIDInput    string
	mediaCache        map[string]*mediaAsset
	svgSourceMode     bool
	mdPreviewMode     int // 0=Source, 1=Preview, 2=Split
	gutterRunMenuOpen bool
	gutterRunTarget   gutterRunnable
	runConfigs        config.RunConfigStore
	runConfigOpen     bool
	runConfigSelIdx   int
	recentFilesOpen   bool
	recentFilesQuery  string
	recentFilesIdx    int
	peekDefOpen       bool
	peekDefLoading    bool
	peekDefTitle      string
	peekDefPath       string
	peekDefRelPath    string
	peekDefLine       int
	peekDefLines      []string
	peekDefErr        string
	searchDialogOpen  bool
	searchReplaceOpen bool
	searchQuery       string
	searchReplaceText string
	searchMask        string
	searchCase        bool
	searchRegex       bool
	searchResults     []engine.SearchMatch
	searchSelIdx      int
	searchRunning     bool
	searchErr         string
	searchSeq         uint64
	searchCancel      context.CancelFunc
	usagesOpen        bool
	usagesLoading     bool
	usagesSymbol      string
	usagesItems       []engine.UsageItem
	usagesSelIdx      int
	usagesFilter      string
	usagesErr         string
	tabSwitcherOpen   bool
	tabSwitchIdx      int
	settingsOpen      bool
	settingsPage      string
	settingsFilter    string
	discoveredKeymaps []string
	ideaXMLPathInput  string
	ideaImportNote    string
	ideaImportErr     string
	editingActionID   string
	editingStrokeText string

	// In-app update check & SHA256-verified self-updater state
	updateChecking      bool
	updateChecked       bool
	updateResult        buildinfo.UpdateResult
	updateErr           string
	updateDownloading   bool
	updateDLProgress    float32
	updateDLText        string
	updateNeedsRelaunch bool
	updateActionErr     string

	navChoices []engine.NavChoice
	navBack           []navEntry
	navForward        []navEntry
	statusMsg         string
	pendingClipboard  string

	// Multi-session embedded Ghostty terminals & Debug eval input
	termSessions        []*termSession
	activeTermID        int
	nextTermSeq         int
	evalInput           string
	evalOutput          string
	evalHistory         []evalHistoryItem
	selectedGoroutineID int
	selectedFrameID     int
	expandedVars        map[int]bool
	varChildren         map[int][]dap.Variable
	smartStepOpen       bool
	smartStepTargets    []dap.StepInTarget

	// Phase 4: Dedicated Tests tree, Profiler (pprof), and Passenger MCP Guard state
	testFilter         string
	testRace           bool
	testCoverage       bool
	testShowCovOverlay bool
	testRunning        bool
	testCancel         context.CancelFunc
	testStreamLine     string
	selectedTestKey    string
	profileKind     string
	selectedProfIdx int
	permTickID      string

	// Phase 3: Full Git engine, Branch Tree, Branch/Worktree Picker, Bezier Diff, Blame & IDEA 3-Way Merge
	gitRepo           *git.Repo
	gitStatus         git.StatusSnapshot
	gitLocalBranches  []git.BranchInfo
	gitRemoteBranches []git.BranchInfo
	gitTags           []string
	gitWorktrees      []git.WorktreeInfo
	gitCommits        []git.Commit
	gitSelectedSHA    string
	gitSelectedFiles  []git.CommitFile
	gitBranchFilter   string
	gitLogQuery       string
	gitCommitMsg      string
	gitAmend          bool
	branchTreeOpen    bool
	btCollapsed       map[string]bool
	branchPickerOpen  bool
	branchPickerQuery string
	newBranchOpen     bool
	newBranchIsWT     bool
	newBranchName     string
	newBranchBase     string
	newBranchCheckout bool
	newBranchWTPath   string
	gitDiffRelPath    string
	gitDiffStaged     bool
	gitDiffResult     *git.FileDiffResult
	gitDiffFocusHunk  int
	gitBlameByFile    map[string][]git.BlameLine
	gitBlameLoading   map[string]bool
	conflictsModalOpen bool
	cfSelectedRel     string
	ideaMergeOpen     bool
	ideaMergeRelPath  string
	ideaMergeFile     *git.MergeFile
	ideaMergeInitial  []git.MergeHunk
	ideaMergeUndo     [][]git.MergeHunk
	ideaMergeErr      string
	ideaMergeFocusIdx int

	syncMu     sync.Mutex
	syncTimers map[string]*time.Timer
}

// NewApp constructs a configured App ready for either live execution via Run or
// headless deterministic UI testing via ui.NewTester.
func NewApp(eng *engine.Engine, mcpLabel, cfgPath string) *App {
	cfg := config.Load(cfgPath)
	diffLayout := 0
	if cfg.DiffStyle == "unified" {
		diffLayout = 1
	}
	a := &App{
		eng:          eng,
		mcpLabel:     mcpLabel,
		cfgPath:      cfgPath,
		cfg:          cfg,
		bindings:     keymap.Resolve(cfg.KeymapPreset, cfg.KeymapOverrides),
		tabs:         make(map[string]*editorTab),
		expandedDirs: make(map[string]bool),
		showSidebar:  true,
		sidebarWidth: theme.SidebarDefaultW,
		splitWidth:   540,
		outlineOpen:  false,
		showBottom:   false,
		bottomHeight: theme.PanelDefaultH,
		rightPanelW:  theme.PanelRightDockW,
		bottomTab:    bottomTerminal,
		diffLayout:   diffLayout,
		settingsPage: "general",
		searchMask:   "*.go",
		gitRepo:      git.NewRepo(eng.RootDir()),
		gitBranchFilter: "ALL",
		branchTreeOpen: true,
		btCollapsed:  make(map[string]bool),
		gitBlameByFile: make(map[string][]git.BlameLine),
		gitBlameLoading: make(map[string]bool),
		expandedVars:    make(map[int]bool),
		varChildren:     make(map[int][]dap.Variable),
		testFilter:      "all",
		profileKind:  "cpu",
		syncTimers:   make(map[string]*time.Timer),
	}
	eng.SetGUIAttached(true)
	eng.SetMCPPolicy(cfg.MCPMode, false)
	config.RecordRecentWorkspace(&a.cfg, eng.RootDir())
	_ = config.Save(cfgPath, a.cfg)
	a.refreshFiles()
	a.refreshGit()
	if cfgPath == config.DefaultPath() {
		a.runConfigs = config.LoadRunConfigs(eng.RootDir())
	}
	if !a.restoreSession() {
		if initial := pickInitialFile(a.files); initial != "" {
			a.openFileTab(initial)
		}
	}
	return a
}

func (a *App) restoreSession() bool {
	// Skip persistent session restore when running under temporary test config paths.
	if a.cfgPath != config.DefaultPath() {
		return false
	}
	sess := config.LoadSession(a.eng.RootDir())
	if sess == nil || len(sess.OpenFiles) == 0 {
		return false
	}
	if sess.SidebarWidth >= 180 && sess.SidebarWidth <= 480 {
		a.sidebarWidth = sess.SidebarWidth
	}
	if sess.ShowSidebar != nil {
		a.showSidebar = *sess.ShowSidebar
	}
	if sess.ShowBottom != nil {
		a.showBottom = *sess.ShowBottom
	}
	a.bottomTab = sess.BottomTab

	openedAny := false
	for _, rel := range sess.OpenFiles {
		abs := filepath.Clean(filepath.Join(a.eng.RootDir(), filepath.FromSlash(rel)))
		if _, err := os.Stat(abs); err != nil {
			continue
		}
		if tab, err := a.ensureTab(abs); err == nil {
			if !slices.Contains(a.openOrder, tab.doc.AbsPath) {
				a.openOrder = append(a.openOrder, tab.doc.AbsPath)
			}
			if cur, ok := sess.Cursors[rel]; ok && (cur.Line > 0 || cur.Col > 0) {
				tab.editor.GoTo(editor.Pos{Line: cur.Line, Col: cur.Col})
			}
			openedAny = true
		}
	}
	if !openedAny {
		return false
	}
	if sess.ActiveFile != "" {
		abs := filepath.Clean(filepath.Join(a.eng.RootDir(), filepath.FromSlash(sess.ActiveFile)))
		if slices.Contains(a.openOrder, abs) {
			a.activeAbs = abs
		}
	}
	for _, rel := range sess.RecentFiles {
		abs := filepath.Clean(filepath.Join(a.eng.RootDir(), filepath.FromSlash(rel)))
		if _, err := os.Stat(abs); err == nil && !slices.Contains(a.recentFiles, abs) {
			a.recentFiles = append(a.recentFiles, abs)
		}
	}
	if a.activeAbs == "" && len(a.openOrder) > 0 {
		a.activeAbs = a.openOrder[0]
	}
	return true
}

func (a *App) saveSession() {
	if a.cfgPath != config.DefaultPath() {
		return
	}
	showSB := a.showSidebar
	showBot := a.showBottom
	sess := config.WorkspaceSession{
		Cursors:      make(map[string]config.CursorPos, len(a.openOrder)),
		SidebarWidth: a.sidebarWidth,
		ShowSidebar:  &showSB,
		ShowBottom:   &showBot,
		BottomTab:    a.bottomTab,
	}
	for _, abs := range a.openOrder {
		if tab, ok := a.tabs[abs]; ok && tab.doc != nil && !strings.HasPrefix(tab.doc.RelPath, "..") {
			rel := filepath.ToSlash(tab.doc.RelPath)
			sess.OpenFiles = append(sess.OpenFiles, rel)
			pos := tab.editor.CursorPos()
			sess.Cursors[rel] = config.CursorPos{Line: pos.Line, Col: pos.Col}
			if abs == a.activeAbs {
				sess.ActiveFile = rel
			}
		}
	}
	for _, abs := range a.recentFiles {
		if rel, err := filepath.Rel(a.eng.RootDir(), abs); err == nil && !strings.HasPrefix(rel, "..") {
			sess.RecentFiles = append(sess.RecentFiles, filepath.ToSlash(rel))
		}
	}
	_ = config.SaveSession(a.eng.RootDir(), sess)
}

func (a *App) bindEngineHooks(eng *engine.Engine) {
	eng.SetHooks(
		func() {
			if a.win != nil {
				a.win.Update(func() {
					a.refreshFiles()
					if dbg, _ := a.eng.DebugState(context.Background()); dbg != nil && dbg.State == "paused" {
						a.showBottom = true
						a.bottomTab = bottomDebug
					}
				})
			}
		},
		func(absPath string, line, col int) {
			if a.win == nil {
				return
			}
			a.win.Update(func() {
				if a.cfg.FollowAgent {
					a.navigateTo(absPath, line, col)
				}
			})
		},
	)
	eng.SetWorkspaceChangeHook(func(ch engine.WorkspaceChange) {
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			if ch.TreeChanged {
				a.refreshFiles()
			}
			if ch.GitChanged {
				a.refreshGit()
				if a.page == 1 && a.gitDiffRelPath != "" && a.gitStatus.IsRepo {
					a.loadGitDiff(a.gitDiffRelPath, a.gitDiffStaged)
				}
			}
			if len(ch.ReloadedFiles) > 0 {
				a.statusMsg = fmt.Sprintf("已自动热重载磁盘变更: %s", ch.ReloadedFiles[0])
			}
		})
	})
}

// RunOptions configures optional initial target file/line and workspace switch hook.
type RunOptions struct {
	InitialFile       string
	InitialLine       int
	InitialCol        int
	OnWorkspaceSwitch func(*engine.Engine)
}

// Run launches the MyGo desktop application and blocks until exit.
// Optional onSwitch is invoked whenever the user switches to another workspace folder.
func Run(eng *engine.Engine, mcpLabel string, onSwitch ...func(*engine.Engine)) error {
	var opts RunOptions
	if len(onSwitch) > 0 {
		opts.OnWorkspaceSwitch = onSwitch[0]
	}
	return RunWithOptions(eng, mcpLabel, opts)
}

// RunWithOptions launches the MyGo desktop application with full startup options.
func RunWithOptions(eng *engine.Engine, mcpLabel string, opts RunOptions) error {
	a := NewApp(eng, mcpLabel, config.DefaultPath())
	a.onWorkspaceSwitch = opts.OnWorkspaceSwitch
	if opts.InitialFile != "" {
		a.navigateTo(opts.InitialFile, max(1, opts.InitialLine), max(1, opts.InitialCol))
	}
	a.bindEngineHooks(eng)
	eng.StartWatcher(1200 * time.Millisecond)

	mygo.App.WhenReady(func() {
		mygo.App.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
			{Role: mygo.RoleAppMenu},
			{Role: mygo.RoleEditMenu},
			{Role: mygo.RoleWindowMenu},
		}))
		title := fmt.Sprintf("Gode — %s", filepath.Base(eng.RootDir()))
		a.win = mygo.NewWindow(mygo.WindowOptions{
			Title:          title,
			Width:          1420,
			Height:         900,
			TitleBarStyle:  mygo.TitleBarHiddenInset,
			TitleBarHeight: int(theme.TopBarHeight + theme.IslandMargin),
			Content:        ui.View(a.view),
		})
		a.win.OnClosed(func() {
			a.saveSession()
			a.closeAllTerminals()
		})
		time.AfterFunc(2500*time.Millisecond, func() {
			if a.win != nil {
				a.win.Update(func() {
					a.checkForUpdatesAsync(false)
				})
			}
		})
	})

	return mygo.App.Run()
}

func pickInitialFile(files []engine.FileEntry) string {
	for _, f := range files {
		if filepath.Ext(f.RelPath) == ".go" {
			return f.AbsPath
		}
	}
	if len(files) > 0 {
		return files[0].AbsPath
	}
	return ""
}

func (a *App) refreshFiles() {
	files, err := a.eng.ListFiles(context.Background(), "")
	if err == nil {
		a.files = files
	}
	a.workspaceDirs = a.eng.ListWorkspaceDirs()
}

func (a *App) activeRelPath() string {
	if tab := a.currentTab(); tab != nil {
		return tab.doc.RelPath
	}
	return ""
}

func (a *App) openFileTab(path string) {
	tab, err := a.ensureTab(path)
	if err != nil {
		a.statusMsg = err.Error()
		return
	}
	a.activeAbs = tab.doc.AbsPath
	if a.provisionalAbs == tab.doc.AbsPath {
		a.provisionalAbs = ""
	}
	if !slices.Contains(a.openOrder, tab.doc.AbsPath) {
		a.openOrder = append(a.openOrder, tab.doc.AbsPath)
	}
	a.recordTabVisit(tab.doc.AbsPath)
	if a.cfg.AutoFollowTree {
		a.revealFileInTree(tab.doc.RelPath)
	} else {
		a.expandAncestors(tab.doc.RelPath)
	}
}

// openFilePreview opens path in Winc's single reusable Provisional (preview) tab
// slot when single-clicked in the file tree, preventing tab explosion while browsing.
func (a *App) openFilePreview(path string) {
	tab, err := a.ensureTab(path)
	if err != nil {
		a.statusMsg = err.Error()
		return
	}
	abs := tab.doc.AbsPath
	// If already open, activate it (and pin if clicking the current preview tab again).
	if slices.Contains(a.openOrder, abs) {
		if a.provisionalAbs == abs && a.activeAbs == abs {
			a.provisionalAbs = ""
		}
		a.activeAbs = abs
		a.recordTabVisit(abs)
		return
	}
	// Replace existing unmodified provisional tab in-place if present.
	if a.provisionalAbs != "" {
		if prev, ok := a.tabs[a.provisionalAbs]; ok && !prev.doc.Buffer.Modified() {
			if idx := slices.Index(a.openOrder, a.provisionalAbs); idx >= 0 {
				a.openOrder[idx] = abs
				a.provisionalAbs = abs
				a.activeAbs = abs
				a.recordTabVisit(abs)
				return
			}
		}
	}
	a.openOrder = append(a.openOrder, abs)
	a.provisionalAbs = abs
	a.activeAbs = abs
	a.recordTabVisit(abs)
}

// openInSplit opens path in the right Split Editor pane with an independent
// editor.State sharing the same live Buffer.
func (a *App) openInSplit(path string) {
	tab, err := a.ensureTab(path)
	if err != nil {
		a.statusMsg = err.Error()
		return
	}
	if a.splitAbs != tab.doc.AbsPath || a.splitEditor == nil {
		st := &editor.State{
			Buffer:     tab.doc.Buffer,
			DiffBase:   tab.editor.DiffBase,
			WrapGuides: []int{100},
		}
		a.bindEditorCallbacksForState(tab, st)
		a.splitEditor = st
		a.splitAbs = tab.doc.AbsPath
	}
	a.splitOpen = true
	a.page = 0
}

func (a *App) toggleSplitPane() {
	if a.splitOpen {
		a.splitOpen = false
		return
	}
	// Pick a smart default right-pane file: sibling _test.go / impl file if present, else active file.
	if a.activeAbs != "" {
		target := a.activeAbs
		if strings.HasSuffix(target, "_test.go") {
			if impl := strings.TrimSuffix(target, "_test.go") + ".go"; slices.Contains(a.openOrder, impl) {
				target = impl
			}
		} else if strings.HasSuffix(target, ".go") {
			testCand := strings.TrimSuffix(target, ".go") + "_test.go"
			for _, f := range a.files {
				if f.AbsPath == testCand {
					target = testCand
					break
				}
			}
		}
		a.openInSplit(target)
	}
}

func (a *App) closeTab(absPath string) {
	if a.provisionalAbs == absPath {
		a.provisionalAbs = ""
	}
	if a.splitAbs == absPath {
		a.splitOpen = false
		a.splitAbs = ""
		a.splitEditor = nil
	}
	idx := slices.Index(a.openOrder, absPath)
	if idx < 0 {
		return
	}
	a.openOrder = slices.Delete(a.openOrder, idx, idx+1)
	if a.activeAbs == absPath {
		if len(a.openOrder) == 0 {
			a.activeAbs = ""
		} else if idx >= len(a.openOrder) {
			a.activeAbs = a.openOrder[len(a.openOrder)-1]
		} else {
			a.activeAbs = a.openOrder[idx]
		}
	}
}

func (a *App) ensureTab(path string) (*editorTab, error) {
	doc, err := a.eng.GetOrOpenDocument(path)
	if err != nil {
		return nil, err
	}
	if tab, ok := a.tabs[doc.AbsPath]; ok {
		return tab, nil
	}

	st := &editor.State{
		Buffer:     doc.Buffer,
		DiffBase:   doc.Original,
		WrapGuides: []int{100},
	}
	diff := &editor.DiffState{
		Old:           doc.Original,
		New:           doc.Buffer,
		Editable:      true,
		HunkActions:   true,
		LineSelection: true,
	}
	tab := &editorTab{
		doc:         doc,
		editor:      st,
		diff:        diff,
		lastVersion: doc.Buffer.Version(),
	}
	a.bindEditorCallbacks(tab)
	a.tabs[doc.AbsPath] = tab
	a.loadHeadDiffBase(tab)
	return tab, nil
}

// loadHeadDiffBase asynchronously loads the Git HEAD content of tab's file into
// editor.DiffBase so gutter added/modified/deleted bars persist after ⌘S just like Winc/GoLand.
func (a *App) loadHeadDiffBase(tab *editorTab) {
	if tab == nil || tab.headLoaded || !a.gitStatus.IsRepo || a.gitRepo == nil {
		return
	}
	tab.headLoaded = true
	rel := filepath.ToSlash(tab.doc.RelPath)
	if strings.HasPrefix(rel, "..") {
		return
	}
	repo := a.gitRepo
	if a.win == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if headText, err := repo.ShowHEADFile(ctx, rel); err == nil {
			tab.editor.DiffBase = editor.NewBuffer(headText)
		}
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		headText, err := repo.ShowHEADFile(ctx, rel)
		if err != nil || a.win == nil {
			return
		}
		a.win.Update(func() {
			tab.editor.DiffBase = editor.NewBuffer(headText)
		})
	}()
}

func (a *App) bindEditorCallbacks(tab *editorTab) {
	a.bindEditorCallbacksForState(tab, tab.editor)
}

func (a *App) bindEditorCallbacksForState(tab *editorTab, st *editor.State) {
	doc := tab.doc

	st.OnCompletion = func(r editor.CompletionRequest) {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			items, err := a.eng.Complete(ctx, doc, r.Offset)
			if err != nil || len(items) == 0 || a.win == nil {
				return
			}
			a.win.Update(func() {
				if doc.Buffer.Version() == r.Version {
					st.ShowCompletions(r.Offset-len(r.Prefix), items)
				}
			})
		}()
	}

	st.OnHover = func(r editor.HoverRequest) {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			txt, start, end, err := a.eng.HoverAtOffset(ctx, doc, r.Offset)
			if err != nil || txt == "" || a.win == nil {
				return
			}
			a.win.Update(func() {
				if doc.Buffer.Version() == r.Version {
					st.ShowHover(start, end, txt, nil)
				}
			})
		}()
	}

	st.OnDefinition = func(offset int) {
		if a.cfg.SmartJumpImpl {
			a.smartJump(doc, offset)
		} else {
			a.jumpRawDefinition(doc, offset)
		}
	}

	st.RenderCompletions = func(c *ui.Context, panel ui.Element, m *editor.CompletionMenu) {
		items := m.Items()
		if sel := m.Selected(); sel >= 0 && sel < len(items) {
			tab.compOpen = true
			tab.compSeenThisTick = true
			tab.compSelLabel = items[sel].Label
			tab.compSelDetail = items[sel].Detail
			tab.compVer = doc.Buffer.Version()
		}
		editor.DefaultCompletions(c, panel, m)
	}

	st.ContextMenu = func(m *ui.Menu) {
		m.Separator()
		if m.Item("快速修复 / 自动导包").Trailing(a.shortcutHint(keymap.ActionShowIntentionActions)).Chosen() {
			sel := st.Selection()
			a.openQuickFixRange(doc, sel.Anchor, sel.Head)
		}
		if m.Item("跨文件重命名符号").Trailing(a.shortcutHint(keymap.ActionRenameElement)).Chosen() {
			a.openRenameSymbol(doc, st.Cursor())
		}
		m.Separator()
		if m.Item("智能跳转到实现 / 定义").Trailing(a.shortcutHint(keymap.ActionGotoDeclaration)).Chosen() {
			a.smartJump(doc, st.Cursor())
		}
		if m.Item("快速定义预览 (Quick Definition)").Trailing("⌘Y").Chosen() {
			a.openQuickDefinitionPeek(doc, st.Cursor())
		}
		if m.Item("跳转到类型定义").Trailing("⇧⌘B").Chosen() {
			a.jumpTypeDefinition(doc, st.Cursor())
		}
		if m.Item("查看接口 / 声明").Chosen() {
			a.jumpRawDefinition(doc, st.Cursor())
		}
		if m.Item("列出全部接口实现").Trailing(a.shortcutHint(keymap.ActionGotoImplementation)).Chosen() {
			a.jumpImplementations(doc, st.Cursor())
		}
		if m.Item("查找所有用法 (Find Usages)").Trailing(a.shortcutHint(keymap.ActionFindUsages)).Chosen() {
			a.findUsages(doc, st.Cursor())
		}
		m.Separator()
		if m.Item("整理导入并格式化").Trailing(a.shortcutHint(keymap.ActionReformatCode)).Chosen() {
			go a.formatTab(tab)
		}
		if m.Item("文件内查找与替换").Trailing(a.shortcutHint(keymap.ActionFind)).Chosen() {
			a.openFindBar(true)
		}
		pos := st.CursorPos()
		if m.Item("折叠当前代码块").Trailing("⌘-").Chosen() {
			st.Fold(pos.Line)
		}
		if m.Item("展开当前代码块").Trailing("⌘=").Chosen() {
			st.Unfold(pos.Line)
		}
		if m.Item("折叠全部 Import").Trailing("⇧⌘-").Chosen() {
			st.FoldImports()
		}
		if m.Item("选中下一个相同词 (多光标)").Trailing("⌃G").Chosen() {
			st.Run(editor.SelectNext)
		}
		m.Separator()
		if m.Item("切换当前行断点").Trailing(a.shortcutHint(keymap.ActionToggleBreakpoint)).Chosen() {
			_, _ = a.eng.ToggleBreakpoint(context.Background(), doc.AbsPath, pos.Line+1, "", "user")
		}
		if m.Item("添加 / 移除书签").Trailing("F3").Chosen() {
			a.toggleBookmark()
		}
		if doc.LanguageID == "go" {
			if isPackageMainFile(tab) {
				pkg := "."
				if dir := filepath.ToSlash(filepath.Dir(filepath.ToSlash(doc.RelPath))); dir != "." && dir != "" {
					pkg = "./" + dir
				}
				if m.Item("运行 main 程序 (go run)").Chosen() {
					a.runMainInTerminal(pkg)
				}
				if m.Item("使用 Delve 调试 main 程序").Chosen() {
					a.launchDebugPackage("debug", pkg)
				}
			} else {
				if m.Item("运行当前包测试").Chosen() {
					a.runTestsFiltered(a.currentPkgPattern(), "")
				}
				if m.Item("使用 Delve 调试当前包").Chosen() {
					a.launchDebugCurrentPkg("test")
				}
			}
		}
		m.Separator()
		if m.Item("审阅当前文件 Diff").Trailing(a.shortcutHint(keymap.ActionToggleDiff)).Chosen() {
			a.page = 1
			if a.gitStatus.IsRepo {
				a.loadGitDiff(filepath.ToSlash(doc.RelPath), false)
			}
		}
		if m.Item("行内 Git Blame 提示").Checked(a.cfg.InlineBlame).Chosen() {
			a.cfg.InlineBlame = !a.cfg.InlineBlame
			a.persistSettings()
		}
		if m.Item("在文件树中定位此文件").Chosen() {
			a.showSidebar = true
			a.sidebarTab = 0
			a.revealFileInTree(doc.RelPath)
		}
		if m.Item("复制 文件:行号 引用").Chosen() {
			ref := fmt.Sprintf("%s:%d", filepath.ToSlash(doc.RelPath), pos.Line+1)
			a.copyTextFallback(ref)
		}
	}

	st.OnGutterClick = func(line int) {
		added, err := a.eng.ToggleBreakpoint(context.Background(), doc.AbsPath, line+1, "", "user")
		if err != nil {
			a.statusMsg = err.Error()
			return
		}
		if added {
			a.statusMsg = fmt.Sprintf("设置断点 %s:%d", doc.RelPath, line+1)
		} else {
			a.statusMsg = fmt.Sprintf("移除断点 %s:%d", doc.RelPath, line+1)
		}
	}
}

func (a *App) smartJump(doc *engine.Document, offset int) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		res, err := a.eng.SmartDefinitionAtOffset(ctx, doc, offset)
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			if err != nil {
				a.statusMsg = "Jump failed: " + err.Error()
				return
			}
			if res.IsSelfDeclaration {
				// GoLand ergonomics: Cmd+B / Cmd+Click at a symbol's own declaration shows Find Usages!
				a.findUsages(doc, offset)
				return
			}
			if res.Direct != nil {
				a.navChoices = nil
				a.pushHistory()
				prefix := "跳转到 "
				if res.ResolvedToImpl {
					prefix = "直达实现 "
				}
				a.statusMsg = fmt.Sprintf("%s%s:%d", prefix, res.Direct.RelPath, res.Direct.Line)
				a.navigateTo(res.Direct.Path, res.Direct.Line, res.Direct.Col)
				return
			}
			if len(res.Choices) > 0 {
				a.navChoices = res.Choices
				a.statusMsg = fmt.Sprintf("发现 %d 个实现，请在下方选择", len(res.Choices))
				return
			}
			a.statusMsg = "未找到定义或实现"
		})
	}()
}

func (a *App) jumpImplementations(doc *engine.Document, offset int) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		locs, err := a.eng.ImplementationsAtOffset(ctx, doc, offset)
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			if err != nil {
				a.statusMsg = "Implementation: " + err.Error()
				return
			}
			if len(locs) == 0 {
				a.statusMsg = "未找到接口实现"
				return
			}
			if len(locs) == 1 {
				a.navChoices = nil
				a.pushHistory()
				a.statusMsg = fmt.Sprintf("直达实现 %s:%d", locs[0].RelPath, locs[0].Line)
				a.navigateTo(locs[0].Path, locs[0].Line, locs[0].Col)
				return
			}
			choices := make([]engine.NavChoice, 0, len(locs))
			for _, loc := range locs {
				choices = append(choices, engine.NavChoice{Location: loc, Kind: "impl"})
			}
			a.navChoices = choices
			a.statusMsg = fmt.Sprintf("发现 %d 个实现", len(choices))
		})
	}()
}

func (a *App) jumpRawDefinition(doc *engine.Document, offset int) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		locs, err := a.eng.DefinitionAtOffset(ctx, doc, offset)
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			if err != nil {
				a.statusMsg = "Definition: " + err.Error()
				return
			}
			if len(locs) == 0 {
				a.statusMsg = "未找到符号声明"
				return
			}
			a.navChoices = nil
			a.pushHistory()
			a.statusMsg = fmt.Sprintf("跳转到 %s:%d", locs[0].RelPath, locs[0].Line)
			a.navigateTo(locs[0].Path, locs[0].Line, locs[0].Col)
		})
	}()
}

func (a *App) pushHistory() {
	tab := a.currentTab()
	if tab == nil {
		return
	}
	pos := tab.editor.CursorPos()
	entry := navEntry{absPath: tab.doc.AbsPath, line: pos.Line + 1, col: pos.Col + 1}
	if n := len(a.navBack); n > 0 && a.navBack[n-1] == entry {
		return
	}
	a.navBack = append(a.navBack, entry)
	if len(a.navBack) > 50 {
		a.navBack = a.navBack[len(a.navBack)-50:]
	}
	a.navForward = nil
}

func (a *App) goBack() {
	if len(a.navBack) == 0 {
		return
	}
	if tab := a.currentTab(); tab != nil {
		pos := tab.editor.CursorPos()
		a.navForward = append(a.navForward, navEntry{absPath: tab.doc.AbsPath, line: pos.Line + 1, col: pos.Col + 1})
	}
	last := a.navBack[len(a.navBack)-1]
	a.navBack = a.navBack[:len(a.navBack)-1]
	a.navigateTo(last.absPath, last.line, last.col)
}

func (a *App) goForward() {
	if len(a.navForward) == 0 {
		return
	}
	if tab := a.currentTab(); tab != nil {
		pos := tab.editor.CursorPos()
		a.navBack = append(a.navBack, navEntry{absPath: tab.doc.AbsPath, line: pos.Line + 1, col: pos.Col + 1})
	}
	next := a.navForward[len(a.navForward)-1]
	a.navForward = a.navForward[:len(a.navForward)-1]
	a.navigateTo(next.absPath, next.line, next.col)
}

func (a *App) navigateTo(absPath string, line, col int) {
	tab, err := a.ensureTab(absPath)
	if err != nil {
		a.statusMsg = err.Error()
		return
	}
	a.openFileTab(tab.doc.AbsPath)
	a.page = 0
	if line < 1 {
		line = 1
	}
	if col < 1 {
		col = 1
	}
	tab.editor.GoTo(editor.Pos{Line: line - 1, Col: col - 1})
}

func (a *App) scheduleLSPSync(doc *engine.Document) {
	a.syncMu.Lock()
	defer a.syncMu.Unlock()
	if t, ok := a.syncTimers[doc.AbsPath]; ok {
		t.Stop()
	}
	a.syncTimers[doc.AbsPath] = time.AfterFunc(180*time.Millisecond, func() {
		a.eng.SyncDocument(doc)
	})
}

func (a *App) currentTab() *editorTab {
	if a.activeAbs == "" {
		return nil
	}
	tab, ok := a.tabs[a.activeAbs]
	if ok {
		return tab
	}
	tab, err := a.ensureTab(a.activeAbs)
	if err != nil {
		return nil
	}
	return tab
}

func (a *App) activePalette(c *ui.Context) theme.Palette {
	sysDark := c.Theme().Dark
	return theme.Resolve(a.cfg.Theme, sysDark)
}

// handleShortcuts dynamically dispatches active user/IDEA/Winc shortcuts.
func (a *App) handleShortcuts(c *ui.Context, tab *editorTab) *editorTab {
	triggered := func(id keymap.ActionID) bool {
		for _, b := range a.bindings {
			if b.ID == id {
				if mods, key, ok := keymap.ParseStroke(b.Stroke); ok && c.Shortcut(mods, key) {
					return true
				}
			}
		}
		return false
	}

	// Always allow ⌘P in addition to IDEA's ⇧⌘O for Quick Open ergonomics.
	if triggered(keymap.ActionSearchEverywhere) || c.Shortcut(ui.Cmd, ui.KeyP) {
		if a.quickOpen {
			a.quickOpen = false
		} else {
			a.openQuickOpen()
		}
	}
	// Command Palette: ⇧⌘P (Winc/VSCode) or ⇧⌘A (GoLand/IDEA Find Action)
	if c.Shortcut(ui.Cmd|ui.Shift, ui.KeyP) || c.Shortcut(ui.Cmd|ui.Shift, ui.KeyA) {
		if a.cmdPaletteOpen {
			a.cmdPaletteOpen = false
		} else {
			a.openCommandPalette()
		}
	}
	// Go-to-Symbol in File: ⌘F12 (GoLand File Structure) or ⌘R
	if c.Shortcut(ui.Cmd, ui.KeyF12) || c.Shortcut(ui.Cmd, ui.KeyR) {
		if a.symbolPickerOpen {
			a.symbolPickerOpen = false
		} else {
			a.openSymbolPicker()
		}
	}
	// GoLand Recent Files (⌘E, includes closed files)
	if c.Shortcut(ui.Cmd, ui.KeyE) {
		if a.recentFilesOpen {
			a.recentFilesOpen = false
		} else {
			a.recentFilesOpen = true
			a.recentFilesQuery = ""
			a.recentFilesIdx = 0
		}
	}
	// GoLand Quick Definition Peek (⌘Y or ⌥Space)
	if (c.Shortcut(ui.Cmd, ui.KeyY) || c.Shortcut(ui.Alt, ui.KeySpace)) && tab != nil {
		if a.peekDefOpen {
			a.peekDefOpen = false
		} else {
			a.openQuickDefinitionPeek(tab.doc, tab.editor.Cursor())
		}
	}
	// GoLand Workspace Symbols: ⌘⌥O
	if c.Shortcut(ui.Cmd|ui.Alt, ui.KeyO) {
		if a.wsSymbolsOpen {
			a.wsSymbolsOpen = false
		} else {
			a.openWorkspaceSymbols()
		}
	}
	// Bookmarks: F3 toggle on current line, ⌘F3 open Bookmarks picker
	if c.Shortcut(0, ui.KeyF3) && tab != nil {
		a.toggleBookmark()
	}
	if c.Shortcut(ui.Cmd, ui.KeyF3) {
		a.bookmarksOpen = !a.bookmarksOpen
	}
	// In-File Find (⌘F) & Replace (⌥⌘F)
	if triggered(keymap.ActionFind) {
		a.openFindBar(false)
	}
	if c.Shortcut(ui.Cmd|ui.Alt, ui.KeyF) {
		a.openFindBar(true)
	}
	if triggered(keymap.ActionShowSettings) {
		if a.settingsOpen {
			a.settingsOpen = false
		} else {
			a.openSettings(a.settingsPage)
		}
	}
	if triggered(keymap.ActionToggleSidebar) {
		a.showSidebar = !a.showSidebar
	}
	if triggered(keymap.ActionToggleBottomPanel) {
		a.showBottom = !a.showBottom
	}
	if triggered(keymap.ActionTabSwitcher) && len(a.openOrder) > 1 {
		a.tabSwitcherOpen = !a.tabSwitcherOpen
		a.tabSwitchIdx = 1 % len(a.openOrder)
	}
	if triggered(keymap.ActionFindInPath) {
		a.openSearchDialog("")
	}
	// Replace in Files (⇧⌘R)
	if c.Shortcut(ui.Cmd|ui.Shift, ui.KeyR) {
		a.searchReplaceOpen = true
		a.openSearchDialog("")
	}
	if triggered(keymap.ActionGitLog) {
		a.showBottom = true
		a.bottomTab = bottomGitLog
		a.refreshGit()
	}
	if triggered(keymap.ActionCheckinProject) {
		a.showSidebar = true
		a.sidebarTab = 2
		a.refreshGit()
	}
	// Move active tab left / right (⇧⌘[ / ⇧⌘])
	if c.Shortcut(ui.Cmd|ui.Shift, ui.KeyBracketLeft) && tab != nil {
		a.moveTab(tab.doc.AbsPath, -1)
	}
	if c.Shortcut(ui.Cmd|ui.Shift, ui.KeyBracketRight) && tab != nil {
		a.moveTab(tab.doc.AbsPath, 1)
	}
	// Split Editor toggle (⌘\) & Go to Line (⌘L)
	if c.Shortcut(ui.Cmd, ui.KeyBackslash) {
		a.toggleSplitPane()
	}
	if c.Shortcut(ui.Cmd, ui.KeyL) && tab != nil {
		a.gotoLineOpen = true
		pos := tab.editor.CursorPos()
		a.gotoLineInput = fmt.Sprintf("%d", pos.Line+1)
	}
	if c.Shortcut(ui.Cmd, ui.KeyW) && tab != nil {
		a.requestCloseTab(tab.doc.AbsPath)
		tab = a.currentTab()
	}
	if tab != nil {
		if c.Shortcut(ui.Cmd, ui.KeyS) {
			saveTab := tab
			if a.splitOpen && a.splitEditor != nil && a.splitEditor.Focused() {
				if stTab, ok := a.tabs[a.splitAbs]; ok && stTab != nil {
					saveTab = stTab
				}
			}
			if a.cfg.FmtOnSave && saveTab.doc.LanguageID == "go" && a.win != nil {
				go a.formatAndSaveTab(saveTab)
			} else {
				if err := a.eng.SaveFile(context.Background(), saveTab.doc.AbsPath); err != nil {
					a.statusMsg = "保存失败: " + err.Error()
				} else {
					a.statusMsg = "已保存 " + saveTab.doc.RelPath
					a.refreshFiles()
				}
			}
		}
		if triggered(keymap.ActionReformatCode) {
			go a.formatTab(tab)
		}
		if triggered(keymap.ActionToggleDiff) {
			a.page = 1 - a.page
			if a.page == 1 && a.gitStatus.IsRepo {
				a.loadGitDiff(filepath.ToSlash(tab.doc.RelPath), false)
			}
		}
		if triggered(keymap.ActionBack) {
			a.goBack()
		}
		if triggered(keymap.ActionForward) {
			a.goForward()
		}
		if triggered(keymap.ActionGotoDeclaration) {
			a.smartJump(tab.doc, tab.editor.Cursor())
		}
		if triggered(keymap.ActionGotoImplementation) {
			a.jumpImplementations(tab.doc, tab.editor.Cursor())
		}
		if triggered(keymap.ActionFindUsages) {
			a.findUsages(tab.doc, tab.editor.Cursor())
		}
		if triggered(keymap.ActionRenameElement) {
			a.openRenameSymbol(tab.doc, tab.editor.Cursor())
		}
		if triggered(keymap.ActionShowIntentionActions) {
			sel := tab.editor.Selection()
			a.openQuickFixRange(tab.doc, sel.Anchor, sel.Head)
		}
		// GoLand Type Definition (⇧⌘B)
		if c.Shortcut(ui.Cmd|ui.Shift, ui.KeyB) {
			a.jumpTypeDefinition(tab.doc, tab.editor.Cursor())
		}
		// Native MyGo Code Folding (⌘- Fold, ⌘= Unfold, ⇧⌘- Fold Imports)
		if c.Shortcut(ui.Cmd, ui.KeyMinus) {
			tab.editor.Fold(tab.editor.CursorPos().Line)
		}
		if c.Shortcut(ui.Cmd, ui.KeyEqual) {
			tab.editor.Unfold(tab.editor.CursorPos().Line)
		}
		if c.Shortcut(ui.Cmd|ui.Shift, ui.KeyMinus) {
			tab.editor.FoldImports()
		}
		// Native MyGo Multi-Cursor (⌃G SelectNext, ⌃⌘G SelectAllMatches, ⌥⌘↑/↓ AddCursor)
		if c.Shortcut(ui.Ctrl, ui.KeyG) {
			tab.editor.Run(editor.SelectNext)
		}
		if c.Shortcut(ui.Ctrl|ui.Cmd, ui.KeyG) {
			tab.editor.Run(editor.SelectAllMatches)
		}
		if c.Shortcut(ui.Alt|ui.Cmd, ui.KeyUp) {
			tab.editor.Run(editor.AddCursorAbove)
		}
		if c.Shortcut(ui.Alt|ui.Cmd, ui.KeyDown) {
			tab.editor.Run(editor.AddCursorBelow)
		}
		if triggered(keymap.ActionToggleBreakpoint) {
			pos := tab.editor.CursorPos()
			_, _ = a.eng.ToggleBreakpoint(context.Background(), tab.doc.AbsPath, pos.Line+1, "", "user")
		}
		// GoLand Next / Previous Error (F2 / ⇧F2; skips F2 if VSCode preset bound F2 to Rename)
		if !a.renameOpen && c.Shortcut(0, ui.KeyF2) {
			a.jumpDiagnostic(tab, +1)
		}
		if c.Shortcut(ui.Shift, ui.KeyF2) {
			a.jumpDiagnostic(tab, -1)
		}
	}
	if triggered(keymap.ActionResume) {
		a.controlDebug("continue")
	}
	if triggered(keymap.ActionStepOver) {
		a.controlDebug("step_over")
	}
	if triggered(keymap.ActionStepInto) {
		a.controlDebug("step_in")
	}
	if triggered(keymap.ActionSmartStepInto) {
		a.triggerSmartStepInto()
	}
	if a.gutterRunMenuOpen && c.Shortcut(0, ui.KeyEscape) {
		a.gutterRunMenuOpen = false
	}
	if len(a.navChoices) > 0 && c.Shortcut(0, ui.KeyEscape) {
		a.navChoices = nil
	}
	return tab
}

func (a *App) jumpDiagnostic(tab *editorTab, dir int) {
	if tab == nil || tab.doc == nil {
		return
	}
	diags := a.eng.EditorDiagnostics(tab.doc)
	if len(diags) == 0 {
		a.statusMsg = "当前文件无编译错误或警告"
		return
	}
	curOff := tab.editor.Cursor()
	targetIdx := -1
	if dir >= 0 {
		for i, d := range diags {
			if d.Start > curOff {
				targetIdx = i
				break
			}
		}
		if targetIdx < 0 {
			targetIdx = 0
		}
	} else {
		for i := len(diags) - 1; i >= 0; i-- {
			if diags[i].Start < curOff {
				targetIdx = i
				break
			}
		}
		if targetIdx < 0 {
			targetIdx = len(diags) - 1
		}
	}
	d := diags[targetIdx]
	pos := tab.doc.Buffer.Pos(d.Start)
	tab.editor.GoTo(pos)
	msg := strings.TrimSpace(strings.SplitN(d.Message, "\n", 2)[0])
	a.statusMsg = fmt.Sprintf("[%d/%d] L%d: %s", targetIdx+1, len(diags), pos.Line+1, msg)
}

func (a *App) jumpTypeDefinition(doc *engine.Document, offset int) {
	if doc == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		locs, err := a.eng.TypeDefinitionAtOffset(ctx, doc, offset)
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			if err != nil || len(locs) == 0 {
				a.statusMsg = "未找到该符号的类型定义"
				return
			}
			a.pushHistory()
			a.navigateTo(locs[0].Path, locs[0].Line, locs[0].Col)
			a.statusMsg = fmt.Sprintf("跳转到类型定义 %s:%d", locs[0].RelPath, locs[0].Line)
		})
	}()
}

func (a *App) copyTextFallback(text string) {
	a.pendingClipboard = text
	a.statusMsg = "已复制 " + text
}

func (a *App) view(c *ui.Context) {
	if a.pendingClipboard != "" {
		c.WriteClipboard(a.pendingClipboard)
		a.pendingClipboard = ""
	}
	p := a.activePalette(c)
	c.SetTheme(p.BuildUITheme())
	c.SetMenuPresentation(ui.PopoverMenus)

	tab := a.currentTab()
	if !a.settingsOpen {
		tab = a.handleShortcuts(c, tab)
	}

	// Root window container on recessed Winc FrameBg
	ui.Box(c).Fill().Background(p.FrameBg).Children(func() {
		ui.Column(c).Fill().Children(func() {
			// Main Island Stage (6px margin on top/left/right, 0 bottom since statusbar sits directly on FrameBg)
			ui.Box(c).Grow(1).FillWidth().Padding(theme.IslandMargin, theme.IslandMargin, 0, theme.IslandMargin).Children(func() {
				if a.showSidebar {
					ui.Split(c, &a.sidebarWidth, func() {
						ui.Box(c).Fill().Padding(0, theme.IslandGap/2, 0, 0).Children(func() {
							a.sidebarView(c, p)
						})
					}, func() {
						ui.Box(c).Fill().Padding(0, 0, 0, theme.IslandGap/2).Children(func() {
							a.workspaceColumn(c, p, tab)
						})
					}).Fill()
				} else {
					a.workspaceColumn(c, p, tab)
				}
			})

			// Winc recessed 26px status bar
			a.statusBarView(c, p, tab)
		})

		// Pinned top-left Sidebar Toggle button (aligned right beside macOS traffic lights, stays fixed when sidebar collapses!)
		bar := c.TitleBar()
		toggleLeft := max(bar.Left, 76) + 6
		toggleTop := theme.IslandMargin + (theme.TopBarHeight-26)/2
		ui.Box(c).Absolute().Left(toggleLeft).Top(toggleTop).Children(func() {
			if wincIconBtn(c, p, "pinned-sb-toggle", theme.IconSidebar, 26, false, false, "展开/收起侧边栏") {
				a.showSidebar = !a.showSidebar
			}
		})
	})

	if a.quickOpen {
		a.quickOpenModal(c, p)
	}
	if a.cmdPaletteOpen {
		a.commandPaletteModal(c, p)
	}
	if a.symbolPickerOpen {
		a.symbolPickerModal(c, p)
	}
	if a.renameOpen {
		a.renameModal(c, p)
	}
	if a.quickFixOpen {
		a.quickFixModal(c, p)
	}
	if a.projectPickerOpen {
		a.projectPickerModal(c, p)
	}
	if a.searchDialogOpen {
		a.searchDialogModal(c, p)
	}
	if a.usagesOpen {
		a.usagesModal(c, p)
	}
	if a.branchPickerOpen {
		a.branchPickerModal(c, p)
	}
	if a.newBranchOpen {
		a.newBranchModal(c, p)
	}
	if a.conflictsModalOpen {
		a.conflictsDialogModal(c, p)
	}
	if a.ideaMergeOpen {
		a.ideaMergeModal(c, p)
	}
	if a.tabSwitcherOpen {
		a.tabSwitcherModal(c, p)
	}
	if a.settingsOpen {
		a.settingsModal(c, p)
	}
	if a.dirtyCloseOpen {
		a.dirtyCloseModal(c, p)
	}
	if a.gotoLineOpen {
		a.gotoLineModal(c, p)
	}
	if a.smartStepOpen {
		a.smartStepModal(c, p)
	}
	if a.aiReviewOpen {
		a.aiReviewModal(c, p)
	}
	if a.wsSymbolsOpen {
		a.workspaceSymbolsModal(c, p)
	}
	if a.bookmarksOpen {
		a.bookmarksModal(c, p)
	}
	if a.runConfigOpen {
		a.runConfigModal(c, p)
	}
	if a.recentFilesOpen {
		a.recentFilesModal(c, p)
	}
	if a.peekDefOpen {
		a.quickDefPeekModal(c, p)
	}
	if a.eng.PendingPermission() != nil {
		a.mcpPermissionModal(c, p)
	}
}

func (a *App) workspaceColumn(c *ui.Context, p theme.Palette, tab *editorTab) {
	if a.showBottom && a.panelMax {
		a.bottomDrawerView(c, p)
		return
	}
	if !a.showBottom {
		a.editorIslandCard(c, p, tab)
		return
	}
	if a.cfg.PanelDockRight {
		ui.Split(c, &a.rightPanelW, func() {
			ui.Box(c).Fill().Padding(0, theme.IslandGap/2, 0, 0).Children(func() {
				a.editorIslandCard(c, p, tab)
			})
		}, func() {
			ui.Box(c).Fill().Padding(0, 0, 0, theme.IslandGap/2).Children(func() {
				a.bottomDrawerView(c, p)
			})
		}).Fill()
		return
	}
	ui.SplitVertical(c, &a.bottomHeight, func() {
		ui.Box(c).Fill().Padding(0, 0, theme.IslandGap/2, 0).Children(func() {
			a.editorIslandCard(c, p, tab)
		})
	}, func() {
		ui.Box(c).Fill().Padding(theme.IslandGap/2, 0, 0, 0).Children(func() {
			a.bottomDrawerView(c, p)
		})
	}).Fill()
}

func (a *App) formatTab(tab *editorTab) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := a.eng.FormatFile(ctx, tab.doc.AbsPath)
	if a.win == nil {
		return
	}
	a.win.Update(func() {
		if err != nil {
			a.statusMsg = "格式化失败: " + err.Error()
		} else {
			a.statusMsg = "已整理导入并格式化 " + tab.doc.RelPath
		}
	})
}

func (a *App) formatAndSaveTab(tab *editorTab) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, fmtErr := a.eng.FormatFile(ctx, tab.doc.AbsPath)
	saveErr := a.eng.SaveFile(ctx, tab.doc.AbsPath)
	if a.win == nil {
		return
	}
	a.win.Update(func() {
		if saveErr != nil {
			a.statusMsg = "保存失败: " + saveErr.Error()
			return
		}
		a.refreshFiles()
		a.refreshGit()
		if fmtErr == nil {
			a.statusMsg = "已整理导入并保存 " + tab.doc.RelPath
		} else {
			a.statusMsg = "已保存 " + tab.doc.RelPath
		}
	})
}
