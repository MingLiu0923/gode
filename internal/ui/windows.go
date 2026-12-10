package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gode/internal/config"
	"gode/internal/engine"
	"gode/internal/theme"
)

var (
	winRegMu      sync.Mutex
	windowApps    = map[*mygo.Window]*App{}
	primaryApp    *App
	menuInstalled bool
)

func registerWindowApp(win *mygo.Window, app *App) {
	winRegMu.Lock()
	windowApps[win] = app
	if primaryApp == nil {
		primaryApp = app
	}
	winRegMu.Unlock()
	ensureGoplsMemLoopRunning()
}

func unregisterWindowApp(win *mygo.Window) {
	winRegMu.Lock()
	app := windowApps[win]
	delete(windowApps, win)
	remaining := len(windowApps)
	if primaryApp == app {
		primaryApp = nil
		for _, other := range windowApps {
			primaryApp = other
			break
		}
	}
	winRegMu.Unlock()
	if remaining == 0 {
		stopGoplsMemLoop()
	} else {
		triggerGoplsMemorySample(true)
	}
}

func snapshotWindowApps() []*App {
	winRegMu.Lock()
	defer winRegMu.Unlock()
	if len(windowApps) == 0 {
		return nil
	}
	out := make([]*App, 0, len(windowApps))
	for _, app := range windowApps {
		if app != nil {
			out = append(out, app)
		}
	}
	return out
}

func appForMenuWindow(win *mygo.Window) *App {
	winRegMu.Lock()
	defer winRegMu.Unlock()
	if win != nil {
		if app, ok := windowApps[win]; ok {
			return app
		}
	}
	return primaryApp
}

func installAppMenuBar() {
	winRegMu.Lock()
	if menuInstalled {
		winRegMu.Unlock()
		return
	}
	menuInstalled = true
	winRegMu.Unlock()

	mygo.App.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
		{Role: mygo.RoleAppMenu},
		{
			Label: "文件",
			Submenu: []*mygo.MenuItem{
				{
					ID:          "file.open-folder",
					Label:       "打开文件夹...",
					Accelerator: "CmdOrCtrl+O",
					Click: func(_ *mygo.MenuItem, win *mygo.Window) {
						if app := appForMenuWindow(win); app != nil {
							app.pickFolderAndSwitch()
						}
					},
				},
				{
					ID:    "file.add-folder-workspace",
					Label: "添加文件夹到工作区...",
					Click: func(_ *mygo.MenuItem, win *mygo.Window) {
						if app := appForMenuWindow(win); app != nil {
							app.pickFolderAndAddToWorkspace()
						}
					},
				},
				{
					ID:          "file.new-window-folder",
					Label:       "在新窗口中打开文件夹...",
					Accelerator: "CmdOrCtrl+Shift+N",
					Click: func(_ *mygo.MenuItem, win *mygo.Window) {
						if app := appForMenuWindow(win); app != nil {
							app.pickFolderAndOpenNewWindow()
						}
					},
				},
				{
					ID:    "file.switch-project",
					Label: "切换最近项目...",
					Click: func(_ *mygo.MenuItem, win *mygo.Window) {
						if app := appForMenuWindow(win); app != nil && app.win != nil {
							app.win.Update(func() {
								app.openProjectPicker()
							})
						}
					},
				},
				mygo.Separator(),
				{
					ID:          "file.quick-open",
					Label:       "快速打开文件...",
					Accelerator: "CmdOrCtrl+P",
					Click: func(_ *mygo.MenuItem, win *mygo.Window) {
						if app := appForMenuWindow(win); app != nil && app.win != nil {
							app.win.Update(func() {
								app.openQuickOpen()
							})
						}
					},
				},
				mygo.Separator(),
				{
					ID:    "file.install-cli",
					Label: "安装 'gode' 命令行工具...",
					Click: func(_ *mygo.MenuItem, win *mygo.Window) {
						if app := appForMenuWindow(win); app != nil && app.win != nil {
							app.win.Update(func() {
								app.triggerInstallCLI()
							})
						}
					},
				},
				{
					ID:          "file.settings",
					Label:       "设置与语言服务器...",
					Accelerator: "CmdOrCtrl+,",
					Click: func(_ *mygo.MenuItem, win *mygo.Window) {
						if app := appForMenuWindow(win); app != nil && app.win != nil {
							app.win.Update(func() {
								app.openSettings("general")
							})
						}
					},
				},
			},
		},
		{Role: mygo.RoleEditMenu},
		{Role: mygo.RoleWindowMenu},
	}))
}

func syncNativeThemeSource(cfg config.Settings) {
	switch cfg.ThemeMode {
	case "light":
		mygo.Theme.SetSource(mygo.ThemeLight)
	case "dark":
		mygo.Theme.SetSource(mygo.ThemeDark)
	default:
		mygo.Theme.SetSource(mygo.ThemeSystem)
	}
}

func windowBackgroundColorForConfig(cfg config.Settings) string {
	lightPal := theme.Resolve(theme.ID(cfg.EffectiveTheme(false)), false)
	darkPal := theme.Resolve(theme.ID(cfg.EffectiveTheme(true)), true)
	hexOf := func(c ui.Color) string {
		return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
	}
	return fmt.Sprintf("light-dark(%s, %s)", hexOf(lightPal.FrameBg), hexOf(darkPal.FrameBg))
}

// OpenWorkspaceWindow creates and attaches a full independent Gode IDE window
// inside the running MyGo application, enabling simultaneous multi-project editing.
func OpenWorkspaceWindow(eng *engine.Engine, mcpLabel string, opts RunOptions) {
	a := newApp(eng, mcpLabel, config.DefaultPath(), true)
	a.onWorkspaceSwitch = opts.OnWorkspaceSwitch
	a.onOpenNewWindow = opts.OnOpenNewWindow
	a.onWindowClosed = opts.OnWindowClosed
	a.onInstallCLI = opts.OnInstallCLI
	if opts.DiffLeft != "" && opts.DiffRight != "" {
		a.openCompareDiffTab(opts.DiffLeft, opts.DiffRight)
	} else if opts.InitialFile != "" {
		a.navigateTo(opts.InitialFile, max(1, opts.InitialLine), max(1, opts.InitialCol))
	}
	a.bindEngineHooks(eng)
	eng.StartWatcher(1200 * time.Millisecond)

	winW, winH := 1420, 900
	if a.cfg.RememberWindowBounds {
		if sess := config.LoadSession(eng.RootDir()); sess != nil {
			if sess.WindowWidth >= 900 && sess.WindowWidth <= 3840 {
				winW = int(sess.WindowWidth)
			}
			if sess.WindowHeight >= 600 && sess.WindowHeight <= 2160 {
				winH = int(sess.WindowHeight)
			}
		}
	}

	syncNativeThemeSource(a.cfg)
	title := fmt.Sprintf("Gode — %s", filepath.Base(eng.RootDir()))
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:                title,
		Width:                winW,
		Height:               winH,
		TitleBarStyle:        mygo.TitleBarHidden,
		TrafficLightPosition: &mygo.Point{X: 14, Y: 19},
		TitleBarHeight:       int(theme.TopBarHeight + theme.IslandMargin),
		BackgroundColor:      windowBackgroundColorForConfig(a.cfg),
		Content:              ui.View(a.view),
	})
	a.win = win
	registerWindowApp(win, a)

	win.OnFocus(func() {
		a.onWindowFocus()
		a.refreshGitOnWindowFocus()
	})

	win.OnBlur(func() {
		a.onWindowBlur()
		a.maybeAutoSaveOnFocusLeave("")
	})

	win.OnClosed(func() {
		a.stopAllTimers()
		a.saveSession()
		a.closeAllTerminals()
		if a.ai.mgr != nil {
			a.ai.mgr.Close()
		}
		unregisterWindowApp(win)
		a.winMu.Lock()
		a.win = nil
		a.winMu.Unlock()
		a.cleanupPerAppCaches()
		if a.onWindowClosed != nil {
			a.onWindowClosed()
		}
	})

	// Populate file tree and Git state off the UI thread so every window opens immediately.
	initEng := a.eng
	go func() {
		files, err := initEng.ListFiles(context.Background(), "")
		dirs := initEng.ListWorkspaceDirs()
		a.postUI(func() {
			if a.eng != initEng {
				return
			}
			if err == nil {
				a.files = files
			}
			a.workspaceDirs = dirs
			if len(a.openOrder) == 0 {
				if initial := pickInitialFile(a.files); initial != "" {
					a.openFileTab(initial)
				}
			}
		})
	}()
	a.refreshGit()
	a.scheduleGitAutoFetch()
	a.syncMu.Lock()
	a.startupUpdateTimer = time.AfterFunc(2500*time.Millisecond, func() {
		a.postUI(func() {
			a.checkForUpdatesAsync(false)
		})
	})
	a.syncMu.Unlock()
}
