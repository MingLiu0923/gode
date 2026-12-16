package ui

import (
	"context"
	"time"

	"gode/internal/plugins"
)

// Verification runs while the original editor remains fully usable. Only
// the UI thread may take a final snapshot or release its leases. Reopen
// clean tabs if publication fails after the original instance was retired.
func (a *App) guardPluginUpgrade(current func() bool) (plugins.InstallGuard, func()) {
	type openEditor struct {
		tab            *editorTab
		path, provider string
		readOnly       bool
	}
	var editors []openEditor
	var panels []plugins.ExtensionRef
	var released bool
	restore := func() {
		if !released || !current() {
			return
		}
		released = false
		for _, item := range editors {
			tab := a.tabs[item.path]
			if tab != item.tab || tab.surface != nil || tab.modified() {
				continue
			}
			reg, err := a.resolveEditor(item.path, item.provider)
			if err == nil && reg.ID != "" {
				a.beginFileEditor(tab, reg, item.readOnly)
			}
		}
		for _, ref := range panels {
			if a.plugins.panels[ref.QualifiedID()] == nil {
				a.openSurfacePanel(ref.PluginID, ref.ID)
			}
		}
	}
	guard := func(ctx context.Context, id string) error {
		ready := make(chan error, 1)
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		a.postUI(func() {
			if ctx.Err() != nil || !current() {
				ready <- context.Canceled
				return
			}
			if a.blockMarketplaceChange(id) {
				ready <- plugins.ErrEditorInUse
				return
			}
			for path, t := range a.tabs {
				if t != nil && t.surface != nil && t.surface.plugin.PluginID == id {
					e := t.surface
					if e.recovery != nil || e.request != nil || e.session == nil {
						ready <- plugins.ErrEditorInUse
						return
					}
					editors = append(editors, openEditor{t, path, e.plugin.QualifiedID(), e.readOnly})
				}
			}
			for _, panel := range a.plugins.panels {
				if panel.reg.PluginID != id {
					continue
				}
				if e := panel.tab.surface; e != nil && (e.busy || e.hasNativeDraft() || e.hasPageDraft()) {
					ready <- plugins.ErrEditorInUse
					return
				}
				panels = append(panels, panel.reg.ExtensionRef)
			}
			a.releaseFileEditors(id)
			released = true
			ready <- nil
		})
		select {
		case err := <-ready:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return guard, restore
}
