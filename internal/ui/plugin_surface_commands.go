package ui

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gode/internal/keymap"
	"gode/internal/plugins"
)

func (a *App) runSurfaceCommand(req plugins.SurfaceCommand) {
	mgr := a.plugins.mgr
	if mgr == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		result, err := mgr.RunSurfaceCommand(ctx, req)
		a.postUI(func() {
			if a.plugins.mgr != mgr || req.Session != nil && !req.Session.Alive() {
				return
			}
			if err != nil {
				a.fileEditorNotice(nil, err)
				return
			}
			providers := mgr.Registry()
			if target := result.OpenSurface; target != nil {
				if p, ok := providers.Panels.Lookup(req.Ref.PluginID, target.ProviderID); ok && p.Generation == req.Ref.Generation {
					a.openSurfacePanel(p.PluginID, p.ID)
				} else if req.Location == "files.context" {
					for _, editor := range providers.MatchEditors(req.Filename) {
						if editor.PluginID == req.Ref.PluginID && editor.Generation == req.Ref.Generation && editor.ID == target.ProviderID {
							a.chooseFileEditor(req.Filename, editor.QualifiedID(), false, "")
							break
						}
					}
				}
			}
			if result.Toast != "" {
				a.notifyToastSilentLog(req.Ref.PluginID, result.Toast, "info")
			}
		})
	}()
}

func (e *fileEditor) command(pane int, where string) plugins.SurfaceCommand {
	if e == nil || e.session == nil {
		return plugins.SurfaceCommand{}
	}
	return plugins.SurfaceCommand{Ref: e.session.Ref(), Session: e.session, ViewID: e.views[pane].id, Location: where}
}

func (a *App) surfaceTitleActions(c *ui.Context, e *fileEditor, pane int, where string) {
	if a.plugins.mgr == nil || e.session == nil {
		return
	}
	req := e.command(pane, where)
	actions := a.plugins.mgr.SurfaceActions(req)
	if len(actions) > 2 {
		ui.Button(c.Key("more-surface"), "…").Label(a.tr("面板命令", "Surface actions")).Disabled(e.busy).Menu(func(m *ui.Menu) { a.surfaceActionsMenu(m, req) })
		return
	}
	for _, it := range actions {
		if ui.Button(c.Key(it.Command), it.Title).FontSize(11).Height(24).MaxWidth(128).Disabled(e.busy).Clicked() {
			req.Command = it.Command
			a.runSurfaceCommand(req)
		}
	}
}

func (a *App) surfaceActionsMenu(menu *ui.Menu, req plugins.SurfaceCommand) {
	if a.plugins.mgr == nil {
		return
	}
	for _, it := range a.plugins.mgr.SurfaceActions(req) {
		if menu.Item(it.Title + " · " + req.Ref.PluginID).Chosen() {
			req.Command = it.Command
			a.runSurfaceCommand(req)
		}
	}
}

func (a *App) surfaceFileMenu(menu *ui.Menu, file string) {
	if a.plugins.mgr == nil {
		return
	}
	for _, e := range a.plugins.mgr.Registry().MatchEditors(file) {
		a.surfaceActionsMenu(menu, plugins.SurfaceCommand{Location: "files.context", Ref: e.ExtensionRef, Filename: file})
	}
}

func (a *App) surfaceShortcuts(c *ui.Context, root ui.Element, e *fileEditor, pane int) {
	if a.plugins.mgr == nil || e == nil || e.session == nil || e.busy || a.hasBlockingModal() {
		return
	}
	req := e.command(pane, "keybinding")
	for _, it := range a.plugins.mgr.SurfaceActions(req) {
		mods, key, ok := keymap.ParseStroke(it.Key)
		if ok && root.Shortcut(mods, key) && !c.ShortcutRepeated() {
			req.Command = it.Command
			a.runSurfaceCommand(req)
			return
		}
	}
}

// Capture the window and locale on the UI thread. Only the trusted native
// picker can produce a path. The plugin never gets the path or a write grant.
func (a *App) surfacePicker() plugins.FilePicker {
	if pick := a.plugins.pickForTest; pick != nil {
		return pick
	}
	win := a.win
	if win == nil {
		return nil
	}
	title := a.tr("为插件选择只读文件", "Choose a read-only file for the plugin")
	button := a.tr("只读打开", "Open Read-Only")
	return func(ctx context.Context, extensions []string) (string, error) {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		names, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Title: title, ButtonLabel: button, Filters: []mygo.FileFilter{{Name: strings.Join(extensions, ", "), Extensions: extensions}}})
		if err != nil {
			return "", err
		}
		if len(names) == 0 || ctx.Err() != nil {
			return "", context.Canceled
		}
		if len(names) != 1 {
			return "", errors.New("choose one file")
		}
		return names[0], nil
	}
}
