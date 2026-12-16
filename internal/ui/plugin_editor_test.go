package ui

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"gode/examples/plugins/properties"
	"gode/internal/config"
	"gode/internal/plugins"
	gp "gode/pkg/godeplugin"
)

func TestHelperPropertiesEditor(t *testing.T) {
	if os.Getenv("GODE_TEST_PROPERTIES_EDITOR") != "1" {
		return
	}
	server := gp.NewServer(os.Stdout, gp.BaseHandler{})
	if server.RegisterEditor("properties", properties.Provider{}) != nil || server.Serve(context.Background(), os.Stdin) != nil {
		os.Exit(2)
	}
	os.Exit(0)
}

const demoEditorID = "example.properties/properties"
const demoSource = "\ufeff# note\r\nui.name = Gode\r\nnet.enabled=true\n# @choices a|b\nnet.mode=a\n"

type editorHarness struct {
	*App
	events chan func()
	path   string
	peer   *plugins.Instance
}

func newEditorHarness(t *testing.T) *editorHarness {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	a, ws := newMediaTestApp(t, map[string][]byte{
		"demo.properties": []byte(demoSource), "also.properties": []byte("x=first\n"),
		"source.properties": []byte("a=continued\\\n on next line\n"),
	})
	a.closePlugins()
	f := &editorHarness{App: a, events: make(chan func(), 256), path: filepath.Join(ws, "demo.properties")}
	a.testPostUIHook = func(fn func()) { f.events <- fn }
	base := t.TempDir()
	dir := filepath.Join(base, "example.properties")
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("../../examples/plugins/properties/gode-plugin.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, plugins.ManifestFilename), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "bin", "properties.exe"), []byte("fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	m := plugins.NewManager(plugins.ManagerOptions{UserPluginsDir: t.TempDir(), DevDirs: []string{base}, AssetCacheDir: t.TempDir(), HostCapabilities: plugins.NativeEditorCapabilities(),
		ConfigProvider:  appPluginConfigProvider{st: &a.plugins},
		ExtensionGrants: func(_ string, _ plugins.PluginSource, m gp.Manifest) ([]string, bool) { return m.Permissions, true },
	})
	a.plugins.mgr = m
	t.Cleanup(func() { a.releaseFileEditors(""); a.closePlugins() })
	f.peer, _ = m.Instance("example.properties")
	if f.peer == nil {
		t.Fatalf("example not registered: %+v", m.Registry().Diagnostics())
	}
	f.peer.SetTestCommand(os.Args[0], []string{"-test.run=^TestHelperPropertiesEditor$"}, []string{"GODE_TEST_PROPERTIES_EDITOR=1"})
	return f
}

func (h *editorHarness) wait(t *testing.T, done func() bool) {
	t.Helper()
	timeout := time.NewTimer(12 * time.Second)
	defer timeout.Stop()
	for !done() {
		select {
		case fn := <-h.events:
			fn()
		case <-timeout.C:
			t.Fatalf("editor timeout, status=%s", h.statusMsg)
		}
	}
}

func (h *editorHarness) open(t *testing.T) (*editorTab, *fileEditor) {
	t.Helper()
	h.chooseFileEditor(h.path, demoEditorID, false, "")
	tab := h.tabs[h.path]
	if tab == nil || tab.surface == nil {
		t.Fatalf("no editor: %s", h.statusMsg)
	}
	e := tab.surface
	h.wait(t, func() bool { return !e.busy })
	if tab.surface != e || e.session == nil || !e.session.Alive() {
		t.Fatalf("editor failed: %s", h.statusMsg)
	}
	return tab, e
}

func TestFileEditorSelectionAndHandoff(t *testing.T) {
	h := newEditorHarness(t)
	h.restoreEditorDefaults(&config.WorkspaceSession{EditorDefaults: map[string]string{".properties": demoEditorID}})
	h.openFilePreview(h.path)
	tab := h.tabs[h.path]
	if tab.surface != nil {
		t.Fatal("preview started an editor")
	}
	h.openFileTab(h.path)
	if tab.surface == nil {
		t.Fatal("pinned tab did not apply workspace default")
	}
	h.wait(t, func() bool { return tab.surface == nil || !tab.surface.busy })
	if tab.surface == nil || !h.eng.EditorFileOwned(h.path) {
		t.Fatalf("no lease: %s", h.statusMsg)
	}
	h.chooseFileEditor(h.path, "builtin", false, "workspace")
	if tab.surface != nil || h.eng.EditorFileOwned(h.path) || h.plugins.editorDefaults[".properties"] != "builtin" {
		t.Fatal("source handoff did not release editor")
	}
	tab.doc.Buffer.Edit(editor.Edit{Text: "new=source\n"})
	h.chooseFileEditor(h.path, demoEditorID, false, "")
	if tab.surface != nil || !tab.doc.Buffer.Modified() {
		t.Fatal("overwrote unsaved source")
	}
	path := filepath.Join(filepath.Dir(h.path), "source.properties")
	h.chooseFileEditor(path, demoEditorID, false, "")
	h.wait(t, func() bool { return h.tabs[path] != nil && h.tabs[path].surface == nil })
	if h.eng.EditorFileOwned(path) || h.tabs[path].doc.Buffer.String() != "a=continued\\\n on next line\n" {
		t.Fatal("unsupported file did not fall back to source")
	}
}

func TestFileEditorSplitSaveUndoAndRecovery(t *testing.T) {
	h := newEditorHarness(t)
	tab, e := h.open(t)
	h.openInSplit(h.path)
	h.wait(t, func() bool { return !e.busy })
	left, right := &e.views[0], &e.views[1]
	if left.tree.Root == nil || right.tree.Root == nil || left.id == right.id {
		t.Fatal("missing independent views")
	}
	left.controls.fields["field-0"].text = "工作区"
	if !tab.modified() {
		t.Fatal("draft didn't mark tab dirty")
	}
	h.requestCloseTab(h.path)
	if !h.dirtyCloseOpen {
		t.Fatal("draft lost on close")
	}
	h.dirtyCloseOpen = false
	h.saveAllTabs()
	h.wait(t, func() bool { return !e.busy })
	want := bytes.Replace([]byte(demoSource), []byte("Gode"), []byte("工作区"), 1)
	data, err := os.ReadFile(h.path)
	if err != nil || !bytes.Equal(data, want) || tab.modified() || right.controls.fields["field-0"].text != "工作区" {
		t.Fatalf("save before blur: %q err=%v dirty=%t status=%s", data, err, tab.modified(), h.statusMsg)
	}
	h.fileEditorHistory(tab, 1, "undo")
	h.wait(t, func() bool { return !e.busy })
	backup, err := e.file.Recovery()
	if !tab.modified() || err != nil || backup == nil || string(backup.Data) != demoSource || left.controls.fields["field-0"].text != "Gode" {
		t.Fatalf("shared history/backup: %v %v %s", backup, err, h.statusMsg)
	}
	h.fileEditorHistory(tab, 0, "redo")
	h.wait(t, func() bool { return !e.busy })
	if b, err := e.file.Recovery(); tab.modified() || err != nil || b != nil {
		t.Fatalf("redo to saved state did not clear recovery: %v %v", b, err)
	}
	h.closeSplitTab(h.path)
	h.wait(t, func() bool { return !e.busy })
	if e.views[1].tree.Root != nil || e.views[0].tree.Root == nil {
		t.Fatal("detached wrong view")
	}
	h.requestCloseTab(h.path)
	if h.tabs[h.path] != nil || h.eng.EditorFileOwned(h.path) {
		t.Fatal("clean close left writer behind")
	}
}

func TestFileEditorConflictAndSaveCopy(t *testing.T) {
	h := newEditorHarness(t)
	tab, e := h.open(t)
	e.views[0].controls.fields["field-0"].text = "new"
	const other = "external=true\n"
	if err := os.WriteFile(h.path, []byte(other), 0600); err != nil {
		t.Fatal(err)
	}
	h.saveFileEditor(tab, "", true)
	h.wait(t, func() bool { return !e.busy })
	if data, _ := os.ReadFile(h.path); string(data) != other || !e.conflict || !tab.modified() || h.tabs[h.path] != tab {
		t.Fatalf("external overwrite or failed close: %q %s", data, h.statusMsg)
	}
	dst := filepath.Join(filepath.Dir(h.path), "copy.properties")
	h.saveFileEditor(tab, dst, false)
	h.wait(t, func() bool { return !e.busy })
	if data, _ := os.ReadFile(dst); !bytes.Equal(data, bytes.Replace([]byte(demoSource), []byte("Gode"), []byte("new"), 1)) || !tab.modified() {
		t.Fatalf("save copy: %q %s", data, h.statusMsg)
	}
	if !h.blockFileEditorChange("example.properties") {
		t.Fatal("unload would orphan a dirty tab")
	}
	h.discardFileEditor(tab, true)
	if h.tabs[h.path] != nil {
		t.Fatal("explicit discard failed")
	}
}

func TestFileEditorRecoverAfterProcessLoss(t *testing.T) {
	h := newEditorHarness(t)
	tab, e := h.open(t)
	h.fileEditorEvent(tab, 0, "field-1", "change", []byte(`{"value":false}`))
	h.wait(t, func() bool { return !e.busy })
	if !tab.modified() {
		t.Fatal("change lost")
	}
	if err := h.peer.Stop(); err != nil {
		t.Fatal(err)
	}
	h.saveFileEditor(tab, "", false)
	if !tab.modified() || e.session.Alive() {
		t.Fatal("restart lost dirty state")
	}
	h.releaseFileEditors("")
	h.chooseFileEditor(h.path, demoEditorID, false, "")
	newEditor := tab.surface
	h.wait(t, func() bool { return !newEditor.busy })
	if newEditor.recovery == nil || newEditor.session != nil {
		t.Fatal("silently overwrote backup")
	}
	h.restoreFileEditor(tab)
	h.wait(t, func() bool { return !newEditor.busy })
	if !tab.modified() || newEditor.session == nil || newEditor.views[0].controls.fields["field-1"].on {
		t.Fatalf("failed to restore: %s", h.statusMsg)
	}
	h.saveFileEditor(tab, "", true)
	h.wait(t, func() bool { return !newEditor.busy })
	if data, _ := os.ReadFile(h.path); !bytes.Contains(data, []byte("enabled=false")) || h.tabs[h.path] != nil {
		t.Fatalf("save and close: %q %s", data, h.statusMsg)
	}
}

func TestFileEditorNativeShortcuts(t *testing.T) {
	h := newEditorHarness(t)
	tab, e := h.open(t)
	tt := ui.NewTester(h.view, 1440, 876)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("ui.name") || !tt.Focused("ui.name") {
		t.Fatalf("no form focus: %v", tt.Texts())
	}
	tt.Command("selectAll")
	tt.Type("桌面")
	if !tab.modified() {
		t.Fatal("typed draft not dirty")
	}
	tt.Key(ui.Cmd, ui.KeyS)
	h.wait(t, func() bool { return !e.busy })
	tt.Frame()
	if disk, _ := os.ReadFile(h.path); !bytes.Contains(disk, []byte("name = 桌面")) || tab.modified() {
		t.Fatalf("save shortcut: %q, %s", disk, h.statusMsg)
	}
	tt.Key(ui.Cmd, ui.KeyZ)
	h.wait(t, func() bool { return !e.busy })
	tt.Frame()
	if !tab.modified() || e.views[0].controls.fields["field-0"].text != "Gode" || !e.state.CanRedo {
		t.Fatalf("undo shortcut: %+v, %s", e.state, h.statusMsg)
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyZ)
	h.wait(t, func() bool { return !e.busy })
	tt.Frame()
	if tab.modified() || e.views[0].controls.fields["field-0"].text != "桌面" {
		t.Fatalf("redo shortcut: %+v", e.state)
	}
	tt.Key(ui.Cmd, ui.KeyBackslash)
	h.wait(t, func() bool { return !e.busy })
	tt.Frame()
	if e.views[1].tree.Root == nil {
		t.Fatalf("split shortcut: %s", h.statusMsg)
	}
	e.views[1].controls.Focus("field-0")
	tt.Frame()
	tt.Command("selectAll")
	tt.Type("分栏")
	tt.Key(ui.Cmd, ui.KeyS)
	h.wait(t, func() bool { return !e.busy })
	tt.Frame()
	if disk, _ := os.ReadFile(h.path); !bytes.Contains(disk, []byte("name = 分栏")) || tab.modified() || e.views[0].controls.fields["field-0"].text != "分栏" {
		t.Fatalf("split save: %q %s", disk, h.statusMsg)
	}
}

func TestFileEditorReadOnlyAndBlockedSwitch(t *testing.T) {
	h := newEditorHarness(t)
	h.chooseFileEditor(h.path, demoEditorID, true, "")
	tab := h.tabs[h.path]
	e := tab.surface
	h.wait(t, func() bool { return !e.busy })
	if !e.readOnly || e.session == nil || h.eng.EditorFileOwned(h.path) {
		t.Fatal("read only session acquired a writer")
	}
	tt := ui.NewTester(h.view, 1200, 780)
	tt.Frame()
	if !tt.HasText("ui.name") || tt.HasText("Reset") {
		t.Fatalf("wrong read-only form: %v", tt.Texts())
	}
	h.saveFileEditor(tab, "", false)
	if tab.modified() || e.busy {
		t.Fatal("attempted a read-only save")
	}
	h.chooseFileEditor(h.path, "builtin", false, "")
	if tab.surface != nil {
		t.Fatal("could not switch to source")
	}
	tab, e = h.open(t)
	e.views[0].controls.fields["field-0"].text = "draft"
	h.chooseFileEditor(h.path, "builtin", false, "")
	if tab.surface != e || !tab.modified() {
		t.Fatal("source switch lost draft")
	}
	old := h.eng
	h.switchWorkspace(t.TempDir())
	if h.eng != old || !h.dirtyCloseOpen {
		t.Fatal("workspace switch lost a draft")
	}
	h.dirtyCloseOpen = false
	if !h.preventFileEditorExit() || !h.dirtyCloseOpen || h.dirtyCloseAbs != h.path {
		t.Fatal("window exit skipped a dirty tab")
	}
}

func TestFileEditorUnassociatedRecoveryAndConflict(t *testing.T) {
	h := newEditorHarness(t)
	tab, e := h.open(t)
	h.fileEditorEvent(tab, 0, "field-1", "change", []byte(`{"value":false}`))
	h.wait(t, func() bool { return !e.busy })
	h.releaseFileEditors("")
	h.closeTab(h.path)
	if err := os.WriteFile(h.path, []byte("external=true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	h.openFileTab(h.path)
	tab = h.tabs[h.path]
	h.wait(t, func() bool { return tab.editorRecovery != nil })
	if !tab.editorRecovery.Conflict || tab.surface != nil {
		t.Fatal("silent restore despite changed baseline")
	}
	h.reviewEditorRecovery(tab)
	h.wait(t, func() bool { return !tab.surface.busy })
	e = tab.surface
	h.restoreFileEditor(tab)
	if e.session != nil || e.busy || e.recovery == nil {
		t.Fatal("unsafe restore")
	}
	path := filepath.Join(filepath.Dir(h.path), "recovered.properties")
	h.exportFileEditorRecovery(tab, path)
	h.wait(t, func() bool { return !e.busy })
	if b, _ := os.ReadFile(path); !bytes.Contains(b, []byte("enabled=false")) {
		t.Fatalf("missing backup export: %s", h.statusMsg)
	}
	if b, _ := os.ReadFile(h.path); string(b) != "external=true\n" {
		t.Fatal("recovery overwrote the original")
	}
	h.discardFileEditor(tab, false)
	if rec, err := h.eng.EditorRecovery(tab.doc); rec != nil || err != nil {
		t.Fatalf("discarded backup: %v %v", rec, err)
	}
}

func TestFileEditorGuardHiddenTextAndPendingStartup(t *testing.T) {
	h := newEditorHarness(t)
	h.chooseFileEditor(h.path, demoEditorID, false, "")
	tab := h.tabs[h.path]
	e := tab.surface
	h.saveFileEditor(tab, "", true)
	h.fileEditorHistory(tab, 0, "undo")
	if e.request != nil {
		t.Fatal("shortcut queued against a still-unopened session")
	}
	h.wait(t, func() bool { return !e.busy })
	before := tab.doc.Buffer.String()
	h.applyMarkdownCodeToActiveEditor("x=bad")
	if tab.doc.Buffer.String() != before || tab.modified() {
		t.Fatal("AI modified the hidden text model")
	}
	h.fileEditorEvent(tab, 0, "field-1", "change", []byte(`{"value":false}`))
	h.wait(t, func() bool { return !e.busy })
	if !tab.modified() || h.tabs[h.path] != tab {
		t.Fatal("startup shortcut fired on a later edit")
	}
	h.saveFileEditor(tab, "", false)
	h.wait(t, func() bool { return !e.busy })
	if tab.modified() {
		t.Fatalf("save blocked by hidden edits: %s", h.statusMsg)
	}
	h.chooseFileEditor(h.path, demoEditorID, true, "")
	h.wait(t, func() bool { return tab.surface != nil && !tab.surface.busy })
	h.applyMarkdownCodeToActiveEditor("x=bad")
	if tab.doc.Buffer.Modified() {
		t.Fatal("read-only plugin let AI modify hidden source")
	}
}

func TestFileEditorBackupExportAfterBinaryReplacement(t *testing.T) {
	h := newEditorHarness(t)
	tab, e := h.open(t)
	h.fileEditorEvent(tab, 0, "field-1", "change", []byte(`{"value":false}`))
	h.wait(t, func() bool { return !e.busy })
	h.releaseFileEditors("")
	h.closeTab(h.path)
	binary := []byte{0, 1, 2, 0, 255}
	if err := os.WriteFile(h.path, binary, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(h.path, 0400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(h.path, 0600) })
	h.restoreEditorDefaults(&config.WorkspaceSession{EditorDefaults: map[string]string{".properties": demoEditorID}})
	h.openFileTab(h.path)
	tab = h.tabs[h.path]
	h.wait(t, func() bool { return tab.editorRecovery != nil || tab.surface != nil && tab.surface.recovery != nil })
	if tab.surface == nil {
		h.reviewEditorRecovery(tab)
	}
	h.wait(t, func() bool { return tab.surface != nil && !tab.surface.busy })
	e = tab.surface
	if _, err := h.canRestoreEditor(tab, e.recovery); err == nil {
		t.Fatal("allowed restoring incompatible replacement")
	}
	dst := filepath.Join(filepath.Dir(h.path), "recovered.properties")
	h.exportFileEditorRecovery(tab, dst)
	h.wait(t, func() bool { return !e.busy })
	if data, _ := os.ReadFile(dst); !bytes.Contains(data, []byte("enabled=false")) {
		t.Fatalf("could not recover through host: %q (%s)", data, h.statusMsg)
	}
	h.discardFileEditor(tab, false)
	if rec, err := h.eng.EditorRecovery(tab.doc); err != nil || rec != nil {
		t.Fatalf("backup discard: %v %v", rec, err)
	}
	if data, _ := os.ReadFile(h.path); !bytes.Equal(data, binary) {
		t.Fatal("recovery touched the replacement")
	}
}

func TestFileEditorActiveSplitControlsAndMenuUndo(t *testing.T) {
	h := newEditorHarness(t)
	_, e := h.open(t)
	second := filepath.Join(filepath.Dir(h.path), "also.properties")
	h.chooseFileEditor(second, demoEditorID, false, "")
	right := h.tabs[second].surface
	h.wait(t, func() bool { return !right.busy })
	h.openFileTab(h.path)
	h.openInSplit(second)
	h.wait(t, func() bool { return !right.busy })
	tt := ui.NewTester(h.view, 970, 660)
	tt.Frame()
	right.views[1].controls.Focus("field-0")
	tt.Frame()
	if !tt.Focused("x") {
		t.Fatalf("split didn't focus: %v", tt.Texts())
	}
	r, ok := tt.Find("x")
	if !ok || r.X < 430 || r.X > 760 {
		t.Fatalf("narrow split collapsed or overlapped: %+v", r)
	}
	tt.Command("selectAll")
	tt.Type("next")
	tt.Key(ui.Cmd, ui.KeyS)
	h.wait(t, func() bool { return !right.busy })
	tt.Frame()
	if data, _ := os.ReadFile(second); string(data) != "x=next\n" || e.state.Revision != 0 {
		t.Fatalf("save targeted the wrong pane: %q %s", data, h.statusMsg)
	}
	tt.Command("undo")
	h.wait(t, func() bool { return !right.busy })
	tt.Frame()
	if !right.state.CanRedo || right.views[1].controls.fields["field-0"].text != "first" || e.state.Revision != 0 {
		t.Fatalf("edit menu bypassed shared history: %+v", right.state)
	}
	tt.Command("redo")
	h.wait(t, func() bool { return !right.busy })
	tt.Frame()
	if h.tabs[second].modified() || right.views[1].controls.fields["field-0"].text != "next" {
		t.Fatalf("edit menu redo left a draft: %+v", right.state)
	}
}

func TestFileEditorWatcherAndRestoreVersion(t *testing.T) {
	h := newEditorHarness(t)
	tab, e := h.open(t)
	h.fileEditorEvent(tab, 0, "field-1", "change", []byte(`{"value":false}`))
	h.wait(t, func() bool { return !e.busy })
	rec, err := e.file.Recovery()
	if err != nil || rec == nil {
		t.Fatal("missing backup")
	}
	rec.Version = "9.9.9"
	if _, err := h.canRestoreEditor(tab, rec); err == nil {
		t.Fatal("would let a different version read a backup")
	}
	if err := os.WriteFile(h.path, []byte("disk=true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	h.checkFileEditors()
	h.wait(t, func() bool { return !e.checking })
	if !e.conflict || !tab.modified() {
		t.Fatal("watcher missed an external edit")
	}
}

func chooseEditorFromMenu(t *testing.T, h *editorHarness, tt *ui.Tester, file string, workspace bool) {
	t.Helper()
	tt.Frame()
	if err := tt.RightClick(file); err != nil {
		t.Fatal(err)
	}
	openSubmenu := func(label string) {
		t.Helper()
		tt.Frame()
		rect, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing menu item %q, visible: %v", label, tt.Texts())
		}
		tt.Move(rect.X+rect.W/2, rect.Y+rect.H/2)
		tt.Advance(500 * time.Millisecond)
		tt.Frame()
	}
	openSubmenu(h.tr("打开方式", "Open With"))
	label := "Properties · example.properties"
	if workspace {
		openSubmenu(h.tr("工作区默认", "Workspace Default") + " · .properties")
		label = h.tr("始终使用 ", "Always use ") + label
	}
	if err := tt.Click(label); err != nil {
		t.Fatalf("open with: %v (visible %v)", err, tt.Texts())
	}
	tt.Frame()
}

func TestFileEditorContextMenuAndDefaultPersistence(t *testing.T) {
	h := newEditorHarness(t)
	h.cfgPath = config.DefaultPath()
	tt := ui.NewTester(h.view, 1460, 880)
	chooseEditorFromMenu(t, h, tt, "demo.properties", true)
	tab := h.tabs[h.path]
	if tab == nil || tab.surface == nil {
		t.Fatalf("menu failed to open: %s", h.statusMsg)
	}
	h.wait(t, func() bool { return !tab.surface.busy })
	tt.Frame()
	if !tt.HasText("ui.name") {
		t.Fatalf("wrong editor %v", tt.Texts())
	}
	sess := config.LoadSession(h.eng.RootDir())
	if sess == nil || sess.EditorDefaults[".properties"] != demoEditorID {
		t.Fatalf("workspace preference not persisted: %+v", sess)
	}
	otherPath := filepath.Join(filepath.Dir(h.path), "also.properties")
	// Changing an association must not seize a preexisting source tab.
	if current := h.tabs[otherPath]; current != nil {
		if current.surface != nil {
			t.Fatal("changing defaults replaced an open editor")
		}
		h.closeTab(otherPath)
	}
	h.openFileTab(otherPath)
	other := h.currentTab()
	if other.surface == nil {
		t.Fatal("default not applied to other files")
	}
	h.wait(t, func() bool { return !other.surface.busy })
}

// Exercise the actual archive, permission review, on-disk installation,
// subprocess handshake, file tree, native keyboard input and close. No dev
// grants, executable override or plugin-specific application code are used.
func TestPropertiesPluginArchive(t *testing.T) {
	archive := os.Getenv("GODE_TEST_PROPERTIES_ZIP")
	if archive == "" {
		t.Skip("set GODE_TEST_PROPERTIES_ZIP to a locally built Properties plugin")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	a, root := newMediaTestApp(t, map[string][]byte{"demo.properties": []byte(demoSource), "a.txt": []byte("start\n")})
	t.Cleanup(a.closePlugins)
	a.cfg.Plugins.Registries = nil
	h := &editorHarness{App: a, path: filepath.Join(root, "demo.properties"), events: make(chan func(), 128)}
	a.testPostUIHook = func(fn func()) { h.events <- fn }
	// Require explicit review of the exact local package.
	a.openSettings("plugins")
	a.plugins.market.SubTab = "registries"
	a.plugins.market.DirectArchive = archive
	a.installDirectURLAsync(archive, "", nil)
	h.wait(t, func() bool { return !a.plugins.market.Installing })
	prompt := a.plugins.permConfirm
	if !prompt.Open || prompt.PluginID != "example.properties" || len(prompt.Permissions) != 2 {
		t.Fatalf("missing package permission prompt: %+v %s", prompt, a.plugins.market.InstallErr)
	}
	prompt.OnConfirm()
	h.wait(t, func() bool { return !a.plugins.market.Installing })
	a.settingsOpen = false
	a.plugins.permConfirm.Open = false
	p, ok := a.plugins.mgr.Instance(prompt.PluginID)
	if !ok {
		t.Fatalf("archive not installed: %s %+v", a.plugins.market.InstallErr, a.plugins.mgr.Registry().Diagnostics())
	}
	if state, _ := p.State(); state != plugins.StateStopped {
		t.Fatal("eager start on install")
	}
	tt := ui.NewTester(h.view, 1360, 820)
	chooseEditorFromMenu(t, h, tt, "demo.properties", false)
	tab := h.tabs[h.path]
	if tab == nil || tab.surface == nil {
		t.Fatalf("failed to select plugin: %s", h.statusMsg)
	}
	e := tab.surface
	h.wait(t, func() bool { return !e.busy })
	tt.Frame()
	tt.Frame()
	if e.session == nil || !tt.Focused("ui.name") {
		t.Fatalf("archive did not render: %s %v", h.statusMsg, tt.Texts())
	}
	tt.Command("selectAll")
	tt.Type("已安装")
	tt.Key(ui.Cmd, ui.KeyW)
	if !h.dirtyCloseOpen || h.tabs[h.path] != tab {
		t.Fatal("dirty close bypassed prompt")
	}
	tt.Frame()
	if err := tt.Click(h.tr("保存并关闭", "Save & Close")); err != nil {
		t.Fatalf("save and close: %v %v", err, tt.Texts())
	}
	h.wait(t, func() bool { return !e.busy })
	got, err := os.ReadFile(h.path)
	if err != nil || !bytes.Equal(got, bytes.Replace([]byte(demoSource), []byte("Gode"), []byte("已安装"), 1)) || h.tabs[h.path] != nil {
		t.Fatalf("real archive save: %q err=%v status=%s", got, err, h.statusMsg)
	}
	if err := a.plugins.installer.Uninstall(prompt.PluginID); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.plugins.mgr.Instance(prompt.PluginID); ok {
		t.Fatal("uninstall left editor behind")
	}
}

func TestFileEditorCommandAfterInputBinding(t *testing.T) {
	// Model two events delivered in one frame. MyGo copies the queued
	// text to its binding after window shortcuts, during control build.
	for _, tc := range []struct {
		name string
		mods ui.Modifiers
		key  ui.Key
	}{
		{"save", ui.Cmd, ui.KeyS}, {"save all", ui.Cmd | ui.Shift, ui.KeyS}, {"close", ui.Cmd, ui.KeyW},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newEditorHarness(t)
			tab, e := h.open(t)
			queued := false
			tt := ui.NewTester(func(c *ui.Context) {
				h.handleShortcuts(c, tab)
				if queued {
					queued = false
					e.views[0].controls.fields["field-0"].text = "last input"
				}
				if active, pane := h.visibleFileEditor(c, tab); active != nil {
					h.fileEditorShortcuts(c, active, pane)
				}
			}, 1080, 700)
			queued = true
			tt.Key(tc.mods, tc.key)
			h.wait(t, func() bool { return !e.busy })
			if tc.key == ui.KeyW {
				if !h.dirtyCloseOpen || h.tabs[h.path] != tab {
					t.Fatal("closed before input binding")
				}
				return
			}
			if b, _ := os.ReadFile(h.path); !bytes.Contains(b, []byte("name = last input")) || tab.modified() {
				t.Fatalf("shortcut saw previous frame: %q", b)
			}
		})
	}
}

func TestFileEditorPendingInputBlocksNativeQuit(t *testing.T) {
	h := newEditorHarness(t)
	tab, e := h.open(t)
	e.views[0].controls.fields["field-0"].inputQueued = true
	if !tab.modified() || !h.preventFileEditorExit() || !h.dirtyCloseOpen {
		t.Fatal("native quit ignored queued input")
	}
}
