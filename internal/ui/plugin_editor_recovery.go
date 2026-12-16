package ui

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"gode/internal/engine"
	"gode/internal/plugins"
	gp "gode/pkg/godeplugin"
)

// Readers of the file can outlive a watcher event. Revalidate the physical
// identity and digest off the UI thread, at most one check per open model.
// Save always performs its own final check even if a watcher missed the edit.
func (a *App) checkFileEditors() {
	for _, t := range a.tabs {
		if t == nil || t.surface == nil {
			continue
		}
		e := t.surface
		if e.checking || e.file == nil || e.conflict {
			continue
		}
		e.checking = true
		f := e.file
		go func() {
			timer := time.NewTimer(200 * time.Millisecond)
			defer timer.Stop()
			select {
			case <-e.ctx.Done():
				return
			case <-timer.C:
			}
			err := f.Check()
			a.postUI(func() {
				if t.surface != e {
					return
				}
				e.checking = false
				if err != nil {
					e.conflict = true
					if e.session != nil {
						e.session.ExternalChange()
					}
				}
			})
		}()
	}
}

// Never deserialize recovery bytes in a different provider or version.
// Re-read the backup under a fresh lease; a banner is not file authority.
func (a *App) reviewEditorRecovery(t *editorTab) {
	rec := t.editorRecovery
	if rec == nil || t.surface != nil || t.modified() {
		return
	}
	eng := a.eng
	doc := t.doc
	ctx, cancel := context.WithCancel(context.Background())
	e := &fileEditor{ctx: ctx, cancel: cancel, busy: true}
	t.surface = e
	a.pinFileEditor(t)
	go func() {
		f, err := eng.AcquireEditorFile(doc, rec.Kind, false)
		var current *engine.EditorRecovery
		if err == nil {
			current, err = f.Recovery()
		} else {
			// The original may have become read-only or binary since the
			// last successful backup. Host-only export still works.
			current, err = eng.EditorRecovery(doc)
		}
		stop := context.AfterFunc(ctx, func() {
			if f != nil {
				f.Close()
			}
		})
		a.postUI(func() {
			if !stop() {
				return
			}
			if a.eng != eng || a.tabs[doc.AbsPath] != t || t.surface != e {
				if f != nil {
					f.Close()
				}
				cancel()
				return
			}
			e.file, e.busy = f, false
			if err != nil || current == nil {
				a.releaseFileEditor(t, "error")
				if err == nil {
					t.editorRecovery = nil
				} else {
					a.fileEditorNotice(t, err)
				}
				return
			}
			e.recovery = current
			e.plugin, _ = a.resolveEditor(doc.AbsPath, current.Provider)
			t.editorRecovery = nil
		})
	}()
}

func (a *App) canRestoreEditor(t *editorTab, rec *engine.EditorRecovery) (plugins.Registration[gp.EditorContribution], error) {
	invalid := errors.New(a.tr("原文件或提供者已变化，可以另存恢复副本。", "The file or provider changed. Export the recovery copy instead."))
	if rec == nil || rec.Conflict || t.surface == nil || t.surface.conflict || t.surface.file == nil || t.surface.readOnly {
		return plugins.Registration[gp.EditorContribution]{}, invalid
	}
	p, err := a.resolveEditor(t.doc.AbsPath, rec.Provider)
	if err != nil {
		return p, err
	}
	if p.ID == "" || p.Version != rec.Version || p.Value.Source != rec.Kind || p.QualifiedID() != rec.Provider {
		return p, invalid
	}
	mode, _, err := a.plugins.mgr.EditorAccess(p.ExtensionRef, t.doc.AbsPath, false)
	if err != nil {
		return p, err
	}
	if mode != "edit" {
		return p, invalid
	}
	return p, nil
}

func (a *App) restoreFileEditor(t *editorTab) {
	e := t.surface
	if e == nil || e.busy || e.recovery == nil || e.file == nil {
		return
	}
	p, err := a.canRestoreEditor(t, e.recovery)
	if err != nil {
		a.fileEditorNotice(t, err)
		return
	}
	mgr, rec, f := a.plugins.mgr, e.recovery, e.file
	name := filepath.Base(t.doc.AbsPath)
	e.busy = true
	go func() {
		var s *plugins.EditorSession
		var tree gp.ViewResult
		err := f.Check()
		if err == nil {
			s, tree, err = openFileEditorSession(e.ctx, mgr, p.ExtensionRef, name, rec.Data, false)
		}
		stop := context.AfterFunc(e.ctx, func() { closeFileSession(s, "error") })
		a.postUI(func() {
			if !stop() {
				return
			}
			if t.surface != e || a.plugins.mgr != mgr {
				go closeFileSession(s, "error")
				return
			}
			e.busy = false
			if err == nil && !s.Alive() {
				err = a.fileEditorUnavailable()
			}
			if err != nil {
				go closeFileSession(s, "error")
				a.fileEditorNotice(t, err)
				return
			}
			if e.session != nil {
				go closeFileSession(e.session, "reload")
			}
			e.plugin = p
			e.attach(s, tree, true)
			e.backupTime = rec.SavedAt
			a.ensureSplitFileEditor(t)
		})
	}()
}

// A disconnected editor keeps the last tree and drafts visible until
// recovery is explicitly selected. A missing backup must not hide them.
func (a *App) inspectFileEditorBackup(t *editorTab) {
	e := t.surface
	if e == nil || e.busy || e.file == nil {
		return
	}
	e.busy = true
	f := e.file
	go func() {
		rec, err := f.Recovery()
		a.postUI(func() {
			if t.surface != e {
				return
			}
			e.busy = false
			if err != nil {
				a.fileEditorNotice(t, err)
				return
			}
			if rec == nil {
				a.fileEditorNotice(t, errors.New(a.tr("没有可恢复的副本，请复制仍然可见的输入。", "No recovery copy. Copy any visible edits.")))
				return
			}
			e.recovery = rec
		})
	}()
}

func (a *App) exportFileEditorRecovery(t *editorTab, path string) {
	e := t.surface
	if e == nil || e.busy || e.recovery == nil {
		return
	}
	e.busy = true
	eng, doc, rec := a.eng, t.doc, e.recovery
	go func() {
		err := eng.ExportEditorRecovery(doc, rec, path)
		a.postUI(func() {
			if t.surface != e {
				return
			}
			e.busy = false
			if err != nil {
				a.fileEditorNotice(t, err)
				return
			}
			a.statusMsg = a.tr("已另存恢复副本 ", "Exported recovery copy to ") + path
		})
	}()
}
