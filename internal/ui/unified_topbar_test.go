package ui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gode/internal/keymap"
	"gode/internal/theme"
)

func TestUnifiedTopBarClearsTrafficLightsAndExpandsTabsOnCollapse(t *testing.T) {
	a, tt := newRailTestApp(t)
	a.sidebarWidth = 260
	a.showSidebar = true

	root := a.eng.RootDir()
	mainGo := filepath.Join(root, "main.go")
	appGo := filepath.Join(root, "app.go")
	if err := os.WriteFile(mainGo, []byte("package main\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(appGo, []byte("package main\nvar x = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.openFileTab(mainGo)
	a.openFileTab(appGo)

	// Simulate windowed macOS traffic lights (X = 14..70, Y = 15..29 inside 44px bar).
	tt.SetTitleBar(ui.TitleBar{Height: theme.TopBarHeight + theme.IslandMargin, Left: 72})
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()

	topBarH := theme.TopBarHeight + theme.IslandMargin

	// 1. Top bar controls clear macOS traffic lights on the left.
	toggleLabel := a.withShortcutHint(a.tr("展开/收起侧边栏", "Toggle Sidebar"), keymap.ActionToggleSidebar)
	toggleBox, ok := tt.Find(toggleLabel)
	if !ok {
		t.Fatalf("missing sidebar toggle %q in unified top bar; texts=%v", toggleLabel, tt.Texts())
	}
	if toggleBox.X < 72 {
		t.Fatalf("sidebar toggle overlaps macOS traffic lights: %+v", toggleBox)
	}
	if toggleBox.Y+toggleBox.H > topBarH {
		t.Fatalf("sidebar toggle outside unified top bar (H=%v): %+v", topBarH, toggleBox)
	}

	// 2. Activity Rail and Sidebar Island both start cleanly below the 44px unified top bar,
	// so no rounded island border ever crosses the macOS green traffic light.
	railFiles, ok := tt.Find("文件资源管理器")
	if !ok || railFiles.Y < topBarH-1 {
		t.Fatalf("activity rail must sit below unified top bar (Y>=%v), got %+v", topBarH, railFiles)
	}
	sidebarTitle, ok := tt.Find("文件")
	if !ok || sidebarTitle.Y < topBarH-1 {
		t.Fatalf("sidebar header must sit below unified top bar (Y>=%v), got %+v", topBarH, sidebarTitle)
	}

	// 3. Expanded sidebar aligns first tab with Editor Island's left edge (60 + sidebarWidth).
	expandedTab, ok := tt.Find("main.go")
	if !ok {
		t.Fatalf("missing main.go tab in unified top bar; texts=%v", tt.Texts())
	}
	if expandedTab.Y+expandedTab.H > topBarH {
		t.Fatalf("file tab must live inside unified top bar (H=%v), got %+v", topBarH, expandedTab)
	}
	if expandedTab.X < 60+a.sidebarWidth-4 {
		t.Fatalf("expected expanded tab X aligned near Editor Island (%v), got %+v", 60+a.sidebarWidth, expandedTab)
	}

	// 4. Collapsing the sidebar keeps Activity Rail persistent AND shifts tabs leftward
	// to reclaim the freed horizontal width.
	a.showSidebar = false
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()

	railCollapsed, ok := tt.Find("文件资源管理器")
	if !ok || railCollapsed.X > theme.IslandMargin+theme.ActivityRailWidth {
		t.Fatalf("activity rail must remain visible when sidebar is collapsed: %+v", railCollapsed)
	}
	collapsedTab, ok := tt.Find("main.go")
	if !ok {
		t.Fatal("missing main.go tab after collapsing sidebar")
	}
	if collapsedTab.X >= expandedTab.X-60 {
		t.Fatalf("expected tabs to expand leftward on sidebar collapse: expanded=%+v collapsed=%+v", expandedTab, collapsedTab)
	}

	// 5. Fullscreen (no traffic lights) removes the macOS left inset cleanly.
	tt.SetTitleBar(ui.TitleBar{})
	tt.Frame()
	fsToggle, ok := tt.Find(toggleLabel)
	if !ok || fsToggle.X > 24 {
		t.Fatalf("expected fullscreen toggle near left edge (X<=24), got %+v", fsToggle)
	}

	// 6. Clicking a file tab in the unified top bar exits maximized Git Log.
	a.showGitLog = true
	a.gitLogMax = true
	tt.Frame()
	if err := tt.Click("main.go"); err != nil {
		t.Fatalf("click main.go tab from maximized git log: %v", err)
	}
	tt.Frame()
	if a.gitLogMax {
		t.Fatal("clicking a tab in the unified top bar must exit maximized Git Log")
	}
}

func findSidebarItemRect(t *testing.T, tt *ui.Tester, name string) ui.Rect {
	t.Helper()
	minY := theme.TopBarHeight + theme.IslandMargin
	for _, info := range tt.AccessAll() {
		if info.Name == name && info.Bounds.Y >= minY && info.Bounds.W > 0 && info.Bounds.H > 0 {
			return info.Bounds
		}
	}
	t.Fatalf("sidebar item %q not found below unified top bar (Y>=%v)", name, minY)
	return ui.Rect{}
}

func clickSidebarItem(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	r := findSidebarItemRect(t, tt, name)
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
}

func clickSidebarItemWith(t *testing.T, tt *ui.Tester, mods ui.Modifiers, name string) {
	t.Helper()
	r := findSidebarItemRect(t, tt, name)
	tt.ClickAtWith(mods, r.X+r.W/2, r.Y+r.H/2)
}

func rightClickSidebarItem(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	r := findSidebarItemRect(t, tt, name)
	tt.RightClickAt(r.X+r.W/2, r.Y+r.H/2)
}
