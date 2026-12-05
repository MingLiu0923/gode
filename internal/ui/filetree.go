package ui

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"gode/internal/engine"
	"gode/internal/git"
	"gode/internal/keymap"
	"gode/internal/theme"
)

type treeNode struct {
	name     string
	segments []string // >1 when middle directories are compacted (e.g. "consumer / handler")
	relPath  string   // full slash-separated path of the leaf dir or file
	isDir    bool
	entry    *engine.FileEntry
	children []*treeNode
	errors   int
	modified bool   // unsaved in-memory buffer edit
	gitCode  string // "C" conflict, "M" modified/renamed, "A" added/untracked
	ignored  bool   // matched by .gitignore
}

type flatTreeRow struct {
	node  *treeNode
	depth int
	open  bool
}

// treeGitPriority orders folder Git status bubbling: conflict > modified > added.
func treeGitPriority(code string) int {
	switch code {
	case "C":
		return 3
	case "M":
		return 2
	case "A":
		return 1
	default:
		return 0
	}
}

func mapGitStatusToTreeCode(st git.FileStatus) string {
	if st.Conflict || st.Code == "U" && !st.Unstaged {
		return "C"
	}
	switch st.Code {
	case "A", "U", "?":
		return "A"
	case "M", "R", "D":
		return "M"
	default:
		return "M"
	}
}

// buildFileTree converts workspace files, directories, and Git status/ignored maps
// into a Winc-style sorted tree with bubbled folder Git dots and Compact Middle Folders.
func buildFileTree(files []engine.FileEntry, dirs []string, gs git.StatusSnapshot, filter string) []*treeNode {
	filter = strings.ToLower(strings.TrimSpace(filter))
	root := &treeNode{isDir: true}
	dirMap := map[string]*treeNode{"": root}

	// Index Git status by normalized slash path.
	gitByPath := make(map[string]string, len(gs.Conflicts)+len(gs.Staged)+len(gs.Unstaged))
	putGit := func(rel, code string) {
		rel = strings.TrimSuffix(filepath.ToSlash(rel), "/")
		if rel == "" {
			return
		}
		if treeGitPriority(code) > treeGitPriority(gitByPath[rel]) {
			gitByPath[rel] = code
		}
	}
	for _, s := range gs.Conflicts {
		putGit(s.RelPath, "C")
	}
	for _, s := range gs.Staged {
		putGit(s.RelPath, mapGitStatusToTreeCode(s))
	}
	for _, s := range gs.Unstaged {
		putGit(s.RelPath, mapGitStatusToTreeCode(s))
	}

	isIgnoredPath := func(rel string) bool {
		if len(gs.Ignored) == 0 {
			return false
		}
		rel = strings.TrimSuffix(filepath.ToSlash(rel), "/")
		if gs.Ignored[rel] {
			return true
		}
		// Check ancestor ignored directories (e.g. .codegraph/foo)
		for idx := strings.LastIndexByte(rel, '/'); idx > 0; idx = strings.LastIndexByte(rel[:idx], '/') {
			if gs.Ignored[rel[:idx]] {
				return true
			}
		}
		return false
	}

	ensureDir := func(dirPath string) *treeNode {
		dirPath = strings.TrimSuffix(filepath.ToSlash(dirPath), "/")
		if dirPath == "" || dirPath == "." {
			return root
		}
		if n, ok := dirMap[dirPath]; ok {
			return n
		}
		parts := strings.Split(dirPath, "/")
		cur := root
		accum := ""
		for _, part := range parts {
			if part == "" {
				continue
			}
			if accum == "" {
				accum = part
			} else {
				accum += "/" + part
			}
			next, ok := dirMap[accum]
			if !ok {
				next = &treeNode{
					name:     part,
					segments: []string{part},
					relPath:  accum,
					isDir:    true,
					gitCode:  gitByPath[accum],
					ignored:  isIgnoredPath(accum),
				}
				dirMap[accum] = next
				cur.children = append(cur.children, next)
			}
			cur = next
		}
		return cur
	}

	// Include empty and top-level directories when not filtering by filename.
	if filter == "" {
		for _, d := range dirs {
			ensureDir(d)
		}
	}

	for i := range files {
		f := &files[i]
		rel := filepath.ToSlash(f.RelPath)
		if filter != "" && !strings.Contains(strings.ToLower(rel), filter) {
			continue
		}
		dir := filepath.ToSlash(filepath.Dir(rel))
		if dir == "." {
			dir = ""
		}
		parent := ensureDir(dir)
		leaf := &treeNode{
			name:     filepath.Base(rel),
			relPath:  rel,
			isDir:    false,
			entry:    f,
			errors:   f.Errors,
			modified: f.Modified,
			gitCode:  gitByPath[rel],
			ignored:  isIgnoredPath(rel),
		}
		if leaf.gitCode == "" && leaf.modified {
			leaf.gitCode = "M"
		}
		parent.children = append(parent.children, leaf)
	}

	// Sort (directories first, alphabetical) and bubble errors, dirty, and Git status up.
	var sortAndAggregate func(n *treeNode) (int, bool, string)
	sortAndAggregate = func(n *treeNode) (int, bool, string) {
		if !n.isDir {
			return n.errors, n.modified, n.gitCode
		}
		sort.Slice(n.children, func(i, j int) bool {
			if n.children[i].isDir != n.children[j].isDir {
				return n.children[i].isDir
			}
			return strings.ToLower(n.children[i].name) < strings.ToLower(n.children[j].name)
		})
		errs := 0
		mod := false
		bestGit := n.gitCode
		for _, ch := range n.children {
			ce, cm, cg := sortAndAggregate(ch)
			errs += ce
			if cm {
				mod = true
			}
			if treeGitPriority(cg) > treeGitPriority(bestGit) {
				bestGit = cg
			}
		}
		n.errors = errs
		n.modified = mod
		n.gitCode = bestGit
		return errs, mod, bestGit
	}
	sortAndAggregate(root)

	// Winc / GoLand Compact Middle Folders: merge single-child directory chains
	// (e.g. `consumer / handler`) when not filtering.
	if filter == "" {
		var compact func(list []*treeNode) []*treeNode
		compact = func(list []*treeNode) []*treeNode {
			for i, n := range list {
				if !n.isDir {
					continue
				}
				n.children = compact(n.children)
				for len(n.children) == 1 && n.children[0].isDir && n.ignored == n.children[0].ignored {
					child := n.children[0]
					n.segments = append(n.segments, child.segments...)
					n.name = strings.Join(n.segments, " / ")
					n.relPath = child.relPath
					n.children = child.children
					n.errors = child.errors
					n.modified = child.modified
					if treeGitPriority(child.gitCode) > treeGitPriority(n.gitCode) {
						n.gitCode = child.gitCode
					}
				}
				list[i] = n
			}
			return list
		}
		root.children = compact(root.children)
	}

	return root.children
}

// flattenVisibleTree produces the exact ordered visible rows so Auto-Follow can
// compute the target vertical scroll offset accurately.
func flattenVisibleTree(nodes []*treeNode, expanded map[string]bool, filterActive bool) []flatTreeRow {
	var out []flatTreeRow
	var walk func(list []*treeNode, depth int)
	walk = func(list []*treeNode, depth int) {
		for _, n := range list {
			if n.isDir {
				open := filterActive || expanded[n.relPath]
				out = append(out, flatTreeRow{node: n, depth: depth, open: open})
				if open {
					walk(n.children, depth+1)
				}
			} else {
				out = append(out, flatTreeRow{node: n, depth: depth})
			}
		}
	}
	walk(nodes, 0)
	return out
}

// expandAncestors ensures every parent directory of relPath is expanded in the tree.
func (a *App) expandAncestors(relPath string) {
	dir := filepath.ToSlash(filepath.Dir(filepath.ToSlash(relPath)))
	if dir == "." || dir == "" {
		return
	}
	parts := strings.Split(dir, "/")
	accum := ""
	for _, part := range parts {
		if part == "" {
			continue
		}
		if accum == "" {
			accum = part
		} else {
			accum += "/" + part
		}
		a.expandedDirs[accum] = true
	}
}

// revealFileInTree expands all parent folders of relPath and schedules a smooth
// scroll of the sidebar file tree directly to that file ("跳转到别的文件会跟着过去").
func (a *App) revealFileInTree(relPath string) {
	rel := filepath.ToSlash(strings.TrimSpace(relPath))
	if rel == "" || strings.HasPrefix(rel, "..") {
		return
	}
	a.expandAncestors(rel)
	a.treeSelectedDir = filepath.ToSlash(filepath.Dir(rel))
	if a.treeSelectedDir == "." {
		a.treeSelectedDir = ""
	}
	a.pendingTreeReveal = rel
}

// collapseAllTreeDirs collapses every expanded directory in the explorer.
func (a *App) collapseAllTreeDirs() {
	a.expandedDirs = make(map[string]bool)
	a.treeScroll.ScrollTo(0, 0, ui.Smooth)
}

func (a *App) treeTargetDir() string {
	if a.treeSelectedDir != "" {
		return a.treeSelectedDir
	}
	if rel := a.activeRelPath(); rel != "" && !strings.HasPrefix(rel, "..") {
		dir := filepath.ToSlash(filepath.Dir(rel))
		if dir != "." {
			return dir
		}
	}
	return ""
}

func (a *App) beginTreeCreate(mode, parentDir string) {
	a.sidebarTab = 0
	a.showSidebar = true
	if parentDir != "" {
		a.expandAncestors(parentDir + "/_")
		a.expandedDirs[parentDir] = true
	}
	a.treeEditMode = mode // "new_file" or "new_folder"
	a.treeEditTarget = parentDir
	a.treeEditValue = ""
	a.treeEditErr = ""
}

func (a *App) beginTreeRename(relPath string) {
	a.sidebarTab = 0
	a.showSidebar = true
	a.treeEditMode = "rename"
	a.treeEditTarget = filepath.ToSlash(relPath)
	a.treeEditValue = filepath.Base(relPath)
	a.treeEditErr = ""
}

func (a *App) commitTreeEdit() {
	name := strings.TrimSpace(a.treeEditValue)
	if name == "" {
		a.treeEditMode = ""
		a.treeEditErr = ""
		return
	}
	switch a.treeEditMode {
	case "new_file":
		rel := name
		if a.treeEditTarget != "" {
			rel = a.treeEditTarget + "/" + name
		}
		abs, err := a.eng.CreateFile(rel)
		if err != nil {
			a.treeEditErr = err.Error()
			return
		}
		a.treeEditMode = ""
		a.treeEditErr = ""
		a.refreshFiles()
		a.refreshGit()
		a.openFileTab(abs)
		a.statusMsg = "已新建文件 " + rel
	case "new_folder":
		rel := name
		if a.treeEditTarget != "" {
			rel = a.treeEditTarget + "/" + name
		}
		if _, err := a.eng.CreateDir(rel); err != nil {
			a.treeEditErr = err.Error()
			return
		}
		a.treeEditMode = ""
		a.treeEditErr = ""
		a.expandAncestors(rel + "/_")
		a.expandedDirs[rel] = true
		a.treeSelectedDir = rel
		a.refreshFiles()
		a.refreshGit()
		a.statusMsg = "已新建目录 " + rel
	case "rename":
		oldRel := a.treeEditTarget
		parent := filepath.ToSlash(filepath.Dir(oldRel))
		newRel := name
		if parent != "." && parent != "" {
			newRel = parent + "/" + name
		}
		oldAbs := filepath.Clean(filepath.Join(a.eng.RootDir(), filepath.FromSlash(oldRel)))
		newAbs, err := a.eng.RenamePath(oldRel, newRel)
		if err != nil {
			a.treeEditErr = err.Error()
			return
		}
		// Keep open tab maps consistent when renaming an open file.
		if tab, ok := a.tabs[oldAbs]; ok {
			delete(a.tabs, oldAbs)
			a.tabs[newAbs] = tab
			for i, p := range a.openOrder {
				if p == oldAbs {
					a.openOrder[i] = newAbs
				}
			}
			for i, p := range a.tabMRU {
				if p == oldAbs {
					a.tabMRU[i] = newAbs
				}
			}
			if a.activeAbs == oldAbs {
				a.activeAbs = newAbs
			}
		}
		a.treeEditMode = ""
		a.treeEditErr = ""
		a.refreshFiles()
		a.refreshGit()
		a.revealFileInTree(newRel)
		a.statusMsg = fmt.Sprintf("已重命名为 %s", newRel)
	}
}

func (a *App) deleteTreePath(relPath string) {
	cleanAbs := filepath.Clean(filepath.Join(a.eng.RootDir(), filepath.FromSlash(relPath)))
	if err := a.eng.DeletePath(relPath); err != nil {
		a.statusMsg = "删除失败: " + err.Error()
		return
	}
	a.closeTab(cleanAbs)
	delete(a.tabs, cleanAbs)
	a.refreshFiles()
	a.refreshGit()
	a.statusMsg = "已删除 " + relPath
}

func revealInOSFileManager(absPath string) {
	switch runtime.GOOS {
	case "darwin":
		_ = exec.Command("open", "-R", absPath).Start()
	case "linux":
		_ = exec.Command("xdg-open", filepath.Dir(absPath)).Start()
	}
}

func projectMonogram(name string) string {
	clean := strings.TrimSpace(name)
	if clean == "" {
		return "GO"
	}
	runes := []rune(clean)
	if len(runes) >= 2 {
		return strings.ToUpper(string(runes[:2]))
	}
	return strings.ToUpper(string(runes[0]))
}

// sidebarView renders Winc's floating Left Sidebar Island Card with:
// - 38px top bar housing the 3-icon segmented switch (Files / Search / Git)
// - Winc Context Bar (`HA harbor ⌄` + 5 crisp file-tree action icons!)
// - Active sidebar view
func (a *App) sidebarView(c *ui.Context, p theme.Palette) {
	ui.Column(c).Fill().Background(p.CardBg).Radius(theme.RadiusIsland).
		BorderWidth(1).BorderColor(p.Border).Clip().Children(func() {
		// Top bar: inset past macOS traffic lights + pinned sidebar toggle
		ui.Row(c).Height(theme.TopBarHeight).Padding(0, 8, 0, theme.TrafficLightPad).AlignItems(ui.Center).
			DragWindow().Children(func() {
			ui.Box(c).Grow(1)
			ui.Row(c).Height(26).Padding(2).Gap(2).Radius(theme.RadiusTab).Background(p.Hover).AlignItems(ui.Center).Children(func() {
				segBtn := func(idx int, key string, ic theme.IconSpec, tip string) {
					btn := ui.Row(c.Key(key)).Width(28).Height(22).Center().Radius(theme.RadiusRow).Label(tip)
					fg := p.TextMuted
					if a.sidebarTab == idx {
						btn.Background(p.CurrentFile)
						fg = p.Text
					} else if btn.Hovered() {
						btn.Background(p.Hover)
						fg = p.Text
					}
					btn.Children(func() {
						theme.DrawIcon(c, ic, 13, fg)
						if idx == 2 && a.gitStatus.IsRepo {
							if len(a.gitStatus.Conflicts) > 0 {
								ui.Box(c).Absolute().Right(3).Top(3).Width(5).Height(5).Radius(2.5).Background(p.Error)
							} else if len(a.gitStatus.Staged)+len(a.gitStatus.Unstaged) > 0 {
								ui.Box(c).Absolute().Right(3).Top(3).Width(5).Height(5).Radius(2.5).Background(p.Accent)
							}
						}
					})
					if btn.Clicked() {
						a.sidebarTab = idx
					}
				}
				segBtn(0, "sb-seg-files", theme.IconFolder, "文件资源管理器")
				segBtn(1, "sb-seg-search", theme.IconSearch, "项目全文搜索")
				segBtn(2, "sb-seg-git", theme.IconGit, "变更与版本控制")
			})
		})

		// Winc Context Bar: `HA harbor ⌄` on the left, 5 contextual toolbar icons on the right!
		projName := filepath.Base(a.eng.RootDir())
		mono := projectMonogram(projName)
		badgeBg := ui.Hex("#C2C8D4")
		badgeFg := ui.Hex("#1B1E24")
		if !p.Dark {
			badgeBg = ui.Hex("#D8DDE6")
			badgeFg = ui.Hex("#24272E")
		}

		ui.Row(c).Height(34).Padding(0, 8, 0, 10).Gap(4).AlignItems(ui.Center).Children(func() {
			projBtn := ui.Row(c.Key("sb-proj-btn")).Height(26).Padding(0, 6, 0, 2).Gap(7).
				AlignItems(ui.Center).Radius(theme.RadiusRow)
			if projBtn.Hovered() {
				projBtn.Background(p.Hover)
			}
			projBtn.Children(func() {
				ui.Row(c).Width(20).Height(20).Center().Radius(5).Background(badgeBg).Children(func() {
					ui.Text(c, mono).FontSize(9.5).Bold().TextColor(badgeFg)
				})
				ui.Text(c, projName).FontSize(12.5).Bold().TextColor(p.Text)
				theme.DrawIcon(c, theme.IconChevD, 9, p.TextMuted)
			})
			projBtn.ContextMenu(func(m *ui.Menu) {
				followLbl := "开启切换文件自动跟随"
				if a.cfg.AutoFollowTree {
					followLbl = "✓ 切换文件时自动跟随定位"
				}
				if m.Item(followLbl).Chosen() {
					a.cfg.AutoFollowTree = !a.cfg.AutoFollowTree
					a.persistSettings()
				}
				filterLbl := "显示文件名过滤条"
				if a.treeFilterOpen {
					filterLbl = "隐藏文件名过滤条"
				}
				if m.Item(filterLbl).Chosen() {
					a.treeFilterOpen = !a.treeFilterOpen
					if !a.treeFilterOpen {
						a.treeFilter = ""
					}
				}
				m.Separator()
				if m.Item("复制工作区路径").Chosen() {
					c.WriteClipboard(a.eng.RootDir())
					a.statusMsg = "已复制工作区路径"
				}
				if m.Item("在访达中显示工作区").Chosen() {
					revealInOSFileManager(a.eng.RootDir())
				}
			})
			if projBtn.Clicked() {
				a.openProjectPicker()
			}

			ui.Box(c).Grow(1)

			// Winc's exact 5 file-tree toolbar icons on Files view!
			if a.sidebarTab == 0 {
				if wincIconBtn(c, p, "sb-new-file", theme.IconNewFile, 22, a.treeEditMode == "new_file", false, "新建文件") {
					a.beginTreeCreate("new_file", a.treeTargetDir())
				}
				if wincIconBtn(c, p, "sb-new-dir", theme.IconNewFolder, 22, a.treeEditMode == "new_folder", false, "新建目录") {
					a.beginTreeCreate("new_folder", a.treeTargetDir())
				}
				if wincIconBtn(c, p, "sb-refresh", theme.IconClock, 22, false, false, "刷新文件树与 Git 状态") {
					a.refreshFiles()
					a.refreshGit()
					a.statusMsg = "已刷新工作区与 Git 状态"
				}
				if wincIconBtn(c, p, "sb-collapse", theme.IconCollapseAll, 22, false, false, "全部折叠目录") {
					a.collapseAllTreeDirs()
					a.statusMsg = "已折叠全部目录"
				}
				if wincIconBtn(c, p, "sb-locate", theme.IconLocate, 22, false, false, "定位并跟随当前打开的文件") {
					if rel := a.activeRelPath(); rel != "" {
						a.revealFileInTree(rel)
						a.statusMsg = "已定位至 " + rel
					}
				}
			} else {
				if wincIconBtn(c, p, "sb-refresh", theme.IconClock, 22, false, false, "刷新") {
					a.refreshFiles()
					a.refreshGit()
				}
			}
		})

		switch a.sidebarTab {
		case 0:
			a.explorerSidebarBody(c, p)
		case 1:
			a.searchSidebarBody(c, p)
		case 2:
			a.changesSidebarBody(c, p)
		}
	})
}

func (a *App) explorerSidebarBody(c *ui.Context, p theme.Palette) {
	// Optional compact filter bar (hidden by default to match Winc's ultra-clean tree)
	if a.treeFilterOpen {
		ui.Row(c).Padding(2, 8, 4, 8).Gap(4).AlignItems(ui.Center).Children(func() {
			ui.SearchField(c, &a.treeFilter).Grow(1).AutoFocus().Placeholder("筛选文件...")
			if wincIconBtn(c, p, "tree-filter-close", theme.IconClose, 20, false, false, "关闭筛选") {
				a.treeFilter = ""
				a.treeFilterOpen = false
			}
		})
	}

	nodes := buildFileTree(a.files, a.workspaceDirs, a.gitStatus, a.treeFilter)
	filterActive := strings.TrimSpace(a.treeFilter) != ""
	flat := flattenVisibleTree(nodes, a.expandedDirs, filterActive)

	// Programmatic Auto-Follow smooth scroll to the active file!
	const rowPitch float32 = 26.0
	if a.pendingTreeReveal != "" {
		for idx, item := range flat {
			if !item.node.isDir && item.node.relPath == a.pendingTreeReveal {
				targetY := float32(idx)*rowPitch - 140
				if targetY < 0 {
					targetY = 0
				}
				a.treeScroll.ScrollTo(0, targetY, ui.Smooth)
				break
			}
		}
		a.pendingTreeReveal = ""
	}

	// Inline creation bar at root if creating in root directory
	if (a.treeEditMode == "new_file" || a.treeEditMode == "new_folder") && a.treeEditTarget == "" {
		a.inlineTreeInputRow(c, p, 0)
	}

	activeRel := filepath.ToSlash(a.activeRelPath())

	treeScrollEl := ui.Scroll(c).Grow(1).FillWidth().TrackScroll(&a.treeScroll)
	treeScrollEl.ContextMenu(func(m *ui.Menu) {
		if m.Item("新建文件").Chosen() {
			a.beginTreeCreate("new_file", "")
		}
		if m.Item("新建目录").Chosen() {
			a.beginTreeCreate("new_folder", "")
		}
		m.Separator()
		if m.Item("刷新文件树与 Git 状态").Chosen() {
			a.refreshFiles()
			a.refreshGit()
			a.statusMsg = "已刷新工作区与 Git 状态"
		}
		if m.Item("全部折叠目录").Chosen() {
			a.collapseAllTreeDirs()
		}
		m.Separator()
		if m.Item("切换项目 / 打开目录...").Chosen() {
			a.openProjectPicker()
		}
		if m.Item("在访达中显示工作区").Chosen() {
			revealInOSFileManager(a.eng.RootDir())
		}
	})
	treeScrollEl.Children(func() {
		ui.Column(c).Padding(2, 6, 12, 6).Gap(1).Children(func() {
			for _, item := range flat {
				n := item.node
				depth := item.depth

				// Inline rename replaces the target row in-place
				if a.treeEditMode == "rename" && a.treeEditTarget == n.relPath {
					a.inlineTreeInputRow(c, p, depth)
					continue
				}

				if n.isDir {
					a.renderTreeDirRow(c, p, n, depth, item.open)
					// If creating inside this folder, render inline input as its first child!
					if (a.treeEditMode == "new_file" || a.treeEditMode == "new_folder") && a.treeEditTarget == n.relPath {
						a.inlineTreeInputRow(c, p, depth+1)
					}
					continue
				}

				a.renderTreeFileRow(c, p, n, depth, activeRel == n.relPath)
			}
		})
	})

	// Collapsible Winc Outline section at bottom of Explorer Island
	a.outlineSectionView(c, p)
}

func (a *App) inlineTreeInputRow(c *ui.Context, p theme.Palette, depth int) {
	indent := float32(8 + depth*14)
	placeholder := "输入新文件名 (Enter 确认, Esc 取消)"
	ic := theme.IconFile
	if a.treeEditMode == "new_folder" {
		placeholder = "输入新目录名 (Enter 确认, Esc 取消)"
		ic = theme.IconFolder
	} else if a.treeEditMode == "rename" {
		placeholder = "输入新名称..."
	}

	if c.Shortcut(0, ui.KeyEscape) {
		a.treeEditMode = ""
		a.treeEditErr = ""
		return
	}
	if c.Shortcut(0, ui.KeyEnter) {
		a.commitTreeEdit()
		return
	}

	var submitted bool
	ui.Column(c.Key("tree-inline-edit")).Padding(2, 6, 2, indent).Gap(2).Children(func() {
		borderCol := p.Accent
		if a.treeEditErr != "" {
			borderCol = p.Error
		}
		ui.Row(c).Height(25).Padding(0, 6).Gap(6).AlignItems(ui.Center).
			Radius(theme.RadiusRow).Background(p.Hover).BorderWidth(1).BorderColor(borderCol).Children(func() {
			theme.DrawIcon(c, ic, 12.5, p.Accent)
			inp := ui.TextInputBase(c, &a.treeEditValue).Grow(1).AutoFocus().Placeholder(placeholder)
			if inp.Submitted() {
				submitted = true
			}
		})
		if a.treeEditErr != "" {
			ui.Text(c, a.treeEditErr).FontSize(10).TextColor(p.Error).Padding(0, 4)
		}
	})
	if submitted {
		a.commitTreeEdit()
	}
}

func (a *App) renderTreeIndentGuides(c *ui.Context, p theme.Palette, depth int) {
	if depth <= 0 {
		return
	}
	guideCol := p.IndentGuide
	for lvl := 0; lvl < depth; lvl++ {
		x := float32(10 + lvl*14)
		ui.Box(c).Absolute().Left(x).Top(0).Bottom(0).Width(1).Background(guideCol)
	}
}

func (a *App) treeGitColor(p theme.Palette, code string, ignored bool) ui.Color {
	if ignored {
		return p.TextDim
	}
	switch code {
	case "C":
		return p.Error
	case "M":
		return p.GitMod
	case "A":
		return p.GitAdd
	default:
		return p.Text
	}
}

func (a *App) renderTreeDirRow(c *ui.Context, p theme.Palette, n *treeNode, depth int, open bool) {
	indent := float32(6 + depth*14)
	isSelectedDir := a.treeSelectedDir == n.relPath && a.activeRelPath() == ""

	row := ui.Row(c.Key("dir:"+n.relPath)).Height(25).Padding(0, 8, 0, indent).Gap(5).
		AlignItems(ui.Center).Radius(theme.RadiusRow)
	if isSelectedDir {
		row.Background(p.CurrentFile)
	} else if row.Hovered() {
		row.Background(p.Hover)
	}

	row.Children(func() {
		a.renderTreeIndentGuides(c, p, depth)
		chev := theme.IconChevR
		if open {
			chev = theme.IconChevD
		}
		theme.DrawIcon(c, chev, 9, p.TextDim)

		folderCol := p.TextMuted
		if n.ignored {
			folderCol = p.TextDim
		}
		theme.DrawIcon(c, theme.IconFolder, 13.5, folderCol)

		nameCol := a.treeGitColor(p, n.gitCode, n.ignored)
		if len(n.segments) > 1 {
			// Compact middle folders: `consumer / handler` (muted `/`, Winc style!)
			ui.Row(c).Grow(1).MinWidth(0).Gap(3).AlignItems(ui.Center).Clip().Children(func() {
				for si, seg := range n.segments {
					if si > 0 {
						ui.Text(c, "/").FontSize(11.5).TextColor(p.TextDim)
					}
					ui.Text(c, seg).FontSize(12).TextColor(nameCol).SingleLine().Ellipsis("…")
				}
			})
		} else {
			ui.Text(c, n.name).FontSize(12).TextColor(nameCol).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		}

		if n.errors > 0 {
			ui.Textf(c, "%d", n.errors).FontSize(10).Bold().TextColor(p.Error)
		} else if n.gitCode != "" && !n.ignored {
			// Exact Winc 6px colored dot on far right of folders with Git changes!
			ui.Box(c).Width(6).Height(6).Radius(3).Background(a.treeGitColor(p, n.gitCode, false))
		}
	})

	row.ContextMenu(func(m *ui.Menu) {
		absDir := filepath.Join(a.eng.RootDir(), filepath.FromSlash(n.relPath))
		if m.Item("新建文件").Chosen() {
			a.beginTreeCreate("new_file", n.relPath)
		}
		if m.Item("新建子目录").Chosen() {
			a.beginTreeCreate("new_folder", n.relPath)
		}
		m.Separator()
		if m.Item("在此目录全局搜索").Chosen() {
			a.searchMask = n.relPath + "/*"
			a.openSearchDialog("")
		}
		if m.Item("在此目录打开新终端").Chosen() {
			a.showBottom = true
			a.bottomTab = bottomTerminal
			a.spawnTerminalSessionInDir("zsh · "+filepath.Base(n.relPath), absDir)
		}
		if m.Item("运行此包 Go 测试").Chosen() {
			a.runTestsFiltered("./"+n.relPath+"/...", "")
		}
		m.Separator()
		if m.Item("重命名").Chosen() {
			a.beginTreeRename(n.relPath)
		}
		if m.Item("删除目录").Danger().Chosen() {
			a.deleteTreePath(n.relPath)
		}
		m.Separator()
		if m.Item("复制相对路径").Chosen() {
			c.WriteClipboard(n.relPath)
			a.statusMsg = "已复制 " + n.relPath
		}
		if m.Item("复制绝对路径").Chosen() {
			c.WriteClipboard(absDir)
			a.statusMsg = "已复制绝对路径"
		}
		if m.Item("在访达中显示").Chosen() {
			revealInOSFileManager(absDir)
		}
	})

	if row.Clicked() {
		a.expandedDirs[n.relPath] = !open
		a.treeSelectedDir = n.relPath
	}
}

func (a *App) renderTreeFileRow(c *ui.Context, p theme.Palette, n *treeNode, depth int, selected bool) {
	indent := float32(6 + depth*14 + 14)
	row := ui.Row(c.Key("file:"+n.relPath)).Height(25).Padding(0, 8, 0, indent).Gap(6).
		AlignItems(ui.Center).Radius(theme.RadiusRow)
	if selected {
		row.Background(p.CurrentFile)
	} else if row.Hovered() {
		row.Background(p.Hover)
	}

	row.Children(func() {
		a.renderTreeIndentGuides(c, p, depth)
		theme.DrawFileIcon(c, n.name, p)
		nameCol := a.treeGitColor(p, n.gitCode, n.ignored)
		txt := ui.Text(c, n.name).FontSize(12).TextColor(nameCol).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		if selected {
			txt.Bold()
		}
		if n.errors > 0 {
			ui.Textf(c, "%d", n.errors).FontSize(10).Bold().TextColor(p.Error)
		}
		if n.gitCode != "" && !n.ignored {
			letter := n.gitCode
			if letter == "A" {
				letter = "U"
			} else if letter == "C" {
				letter = "!"
			}
			ui.Text(c, letter).FontSize(10).Bold().TextColor(a.treeGitColor(p, n.gitCode, false))
		}
	})

	row.ContextMenu(func(m *ui.Menu) {
		parent := filepath.ToSlash(filepath.Dir(n.relPath))
		if parent == "." {
			parent = ""
		}
		if m.Item("打开文件").Chosen() {
			a.openFileTab(n.entry.AbsPath)
		}
		if m.Item("在右侧分屏打开").Chosen() {
			a.openInSplit(n.entry.AbsPath)
		}
		if m.Item("在所在目录新建文件").Chosen() {
			a.beginTreeCreate("new_file", parent)
		}
		if m.Item("创建副本 (Duplicate)").Chosen() {
			if dupAbs, err := a.eng.DuplicateFile(n.relPath); err != nil {
				a.statusMsg = "创建副本失败: " + err.Error()
			} else {
				a.refreshFiles()
				a.refreshGit()
				a.openFileTab(dupAbs)
				a.statusMsg = "已创建副本 " + filepath.Base(dupAbs)
			}
		}
		m.Separator()
		if m.Item("审阅文件 Diff").Chosen() {
			a.openFileTab(n.entry.AbsPath)
			a.page = 1
			if a.gitStatus.IsRepo {
				a.loadGitDiff(n.relPath, false)
			}
		}
		if filepath.Ext(n.name) == ".go" {
			pkg := "."
			if parent != "" {
				pkg = "./" + parent
			}
			if m.Item("运行所在包 Go 测试").Chosen() {
				a.runTestsFiltered(pkg, "")
			}
		}
		m.Separator()
		if m.Item("重命名").Chosen() {
			a.beginTreeRename(n.relPath)
		}
		if m.Item("删除文件").Danger().Chosen() {
			a.deleteTreePath(n.relPath)
		}
		m.Separator()
		if m.Item("复制相对路径").Chosen() {
			c.WriteClipboard(n.relPath)
			a.statusMsg = "已复制 " + n.relPath
		}
		if m.Item("复制绝对路径").Chosen() {
			c.WriteClipboard(n.entry.AbsPath)
			a.statusMsg = "已复制绝对路径"
		}
		if m.Item("复制文件名").Chosen() {
			c.WriteClipboard(n.name)
			a.statusMsg = "已复制 " + n.name
		}
		if m.Item("在访达中显示").Chosen() {
			revealInOSFileManager(n.entry.AbsPath)
		}
	})

	if row.Clicked() {
		a.openFilePreview(n.entry.AbsPath)
	}
}

func (a *App) outlineSectionView(c *ui.Context, p theme.Palette) {
	tab := a.currentTab()
	syms := a.ensureTabOutline(tab)
	curLine := 0
	if tab != nil {
		curLine = tab.editor.CursorPos().Line + 1
	}

	ui.Column(c).FillWidth().BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
		head := ui.Row(c.Key("outline-head")).Height(28).Padding(0, 10).Gap(5).AlignItems(ui.Center)
		if head.Hovered() {
			head.Background(p.Hover)
		}
		head.Children(func() {
			chev := theme.IconChevR
			if a.outlineOpen {
				chev = theme.IconChevD
			}
			theme.DrawIcon(c, chev, 9, p.TextDim)
			ui.Text(c, "大纲 · Outline").FontSize(11).Bold().TextColor(p.TextMuted).Grow(1)
			if len(syms) > 0 {
				ui.Textf(c, "%d", len(syms)).FontSize(10.5).TextColor(p.TextDim)
			}
		})
		if head.Clicked() {
			a.outlineOpen = !a.outlineOpen
		}

		if !a.outlineOpen {
			return
		}
		ui.Scroll(c).Height(168).FillWidth().Children(func() {
			ui.Column(c).Padding(2, 6, 8, 6).Gap(1).Children(func() {
				if len(syms) == 0 {
					ui.Text(c, "当前文件无可解析符号").FontSize(11).TextColor(p.TextDim).Padding(6, 8)
					return
				}
				for _, sym := range syms {
					s := sym
					active := curLine >= s.StartLine && curLine <= s.EndLine
					row := ui.Row(c.Key(fmt.Sprintf("out:%s:%d", s.Name, s.StartLine))).
						Height(23).Padding(0, 8).Gap(6).AlignItems(ui.Center).Radius(theme.RadiusRow)
					if active {
						row.Background(p.CurrentFile)
					} else if row.Hovered() {
						row.Background(p.Hover)
					}
					row.Children(func() {
						tc := symbolTagColor(s.Kind, p)
						ui.Row(c).Width(15).Height(15).Center().Radius(3).Background(tc.Alpha(0.16)).Children(func() {
							ui.Text(c, s.Tag).FontSize(9.5).Bold().TextColor(tc)
						})
						lbl := ui.Text(c, s.Name).FontSize(11.5).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						if active {
							lbl.Bold().TextColor(p.Text)
						} else {
							lbl.TextColor(p.TextMuted)
						}
						ui.Textf(c, ":%d", s.StartLine).FontSize(10).TextColor(p.TextDim)
					})
					row.ContextMenu(func(m *ui.Menu) {
						if m.Item("跳转到声明").Chosen() && tab != nil {
							a.pushHistory()
							a.navigateTo(tab.doc.AbsPath, s.StartLine, 1)
						}
						if m.Item("查找所有用法").Trailing(a.shortcutHint(keymap.ActionFindUsages)).Chosen() && tab != nil {
							off := tab.doc.Buffer.Offset(editor.Pos{Line: s.StartLine - 1, Col: 0})
							if idx := strings.Index(tab.doc.Buffer.Line(s.StartLine-1), s.Name); idx >= 0 {
								off += idx
							}
							a.findUsages(tab.doc, off)
						}
						if m.Item("跨文件重命名").Trailing(a.shortcutHint(keymap.ActionRenameElement)).Chosen() && tab != nil {
							off := tab.doc.Buffer.Offset(editor.Pos{Line: s.StartLine - 1, Col: 0})
							if idx := strings.Index(tab.doc.Buffer.Line(s.StartLine-1), s.Name); idx >= 0 {
								off += idx
							}
							a.openRenameSymbol(tab.doc, off)
						}
						m.Separator()
						if m.Item("复制符号名称").Chosen() {
							c.WriteClipboard(s.Name)
							a.statusMsg = "已复制 " + s.Name
						}
					})
					if row.Clicked() && tab != nil {
						a.pushHistory()
						a.navigateTo(tab.doc.AbsPath, s.StartLine, 1)
					}
				}
			})
		})
	})
}

func (a *App) searchSidebarBody(c *ui.Context, p theme.Palette) {
	prevQ, prevMask := a.searchQuery, a.searchMask
	ui.Column(c).Padding(8).Gap(6).Fill().Children(func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).FillWidth().Children(func() {
			ui.SearchField(c, &a.searchQuery).Grow(1).Placeholder("全局全文搜索...")
			if searchOptChip(c, p, "sb-scase", "Aa", a.searchCase, "区分大小写") {
				a.searchCase = !a.searchCase
				a.triggerWorkspaceSearch()
			}
			if searchOptChip(c, p, "sb-sregex", ".*", a.searchRegex, "正则") {
				a.searchRegex = !a.searchRegex
				a.triggerWorkspaceSearch()
			}
		})
		ui.Row(c).Gap(6).AlignItems(ui.Center).FillWidth().Children(func() {
			ui.TextInput(c, &a.searchMask).Grow(1).Placeholder("文件过滤 如 *.go")
			if wincPillBtn(c, p, "sb-pop-search", "悬浮预览", false) {
				a.openSearchDialog("")
			}
		})
		if a.searchQuery != prevQ || a.searchMask != prevMask {
			a.triggerWorkspaceSearch()
		}

		status := "输入关键词搜索整个工作区"
		if a.searchErr != "" {
			status = "⚠ " + a.searchErr
		} else if a.searchRunning {
			status = "正在搜索..."
		} else if strings.TrimSpace(a.searchQuery) != "" {
			status = fmt.Sprintf("找到 %d 处匹配", len(a.searchResults))
		}
		ui.Text(c, status).FontSize(10.5).TextColor(p.TextDim)

		ui.Scroll(c).Grow(1).FillWidth().Children(func() {
			ui.Column(c).Gap(3).Children(func() {
				for i, h := range a.searchResults {
					hit := h
					row := ui.Column(c.Key(fmt.Sprintf("sbs:%s:%d:%d", hit.RelPath, hit.Line, i))).
						Padding(5, 7).Gap(2).Radius(theme.RadiusRow)
					if row.Hovered() {
						row.Background(p.Hover)
					}
					row.Children(func() {
						ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
							theme.DrawFileIcon(c, filepath.Base(hit.RelPath), p)
							ui.Text(c, filepath.Base(hit.RelPath)).FontSize(11.5).Bold().TextColor(p.Text).Grow(1)
							ui.Textf(c, ":%d", hit.Line).FontSize(10.5).TextColor(p.TextDim)
						})
						ui.Text(c, hit.Text).FontSize(11).TextColor(p.TextMuted)
					})
					if row.Clicked() {
						a.pushHistory()
						a.navigateTo(hit.AbsPath, hit.Line, hit.Col)
					}
				}
			})
		})
	})
}
