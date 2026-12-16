package ui

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestDirtyEditorAliasBlocksRootRemoval(t *testing.T) {
	h := newEditorHarness(t)
	dir := t.TempDir()
	real := filepath.Join(dir, "actual.properties")
	parent := filepath.Dir(h.path)
	if err := os.WriteFile(real, []byte("kind=one\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.eng.AddWorkspaceRoot(dir); err != nil {
		t.Fatal(err)
	}
	h.syncPluginConfigSnapshot()
	h.path = filepath.Join(parent, "linked.properties")
	if err := os.Symlink(real, h.path); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	tab, e := h.open(t)
	h.fileEditorEvent(tab, 0, "field-0", "change", []byte(`{"value":"two"}`))
	h.wait(t, func() bool { return !e.busy })
	if !tab.modified() {
		t.Fatal("not dirty")
	}
	h.projectPickerOpen = true
	h.removeFolderFromWorkspace(dir)
	if len(h.eng.WorkspaceRoots()) != 2 || h.projectPickerOpen || !h.dirtyCloseOpen || h.dirtyCloseAbs != h.path || !e.session.Alive() || e.file.Check() != nil {
		t.Fatal("detached a resource with unconfirmed edits")
	}
	h.dirtyCloseOpen = false
	copyPath := filepath.Join(parent, "backup.properties")
	h.saveFileEditor(tab, copyPath, false)
	h.wait(t, func() bool { return !e.busy })
	if data, err := os.ReadFile(copyPath); err != nil || string(data) != "kind=two\n" {
		t.Fatal("save copy after cancellation", err, h.statusMsg)
	}
	h.saveFileEditor(tab, "", false)
	h.wait(t, func() bool { return !e.busy })
	h.removeFolderFromWorkspace(dir)
	if len(h.eng.WorkspaceRoots()) != 1 || h.tabs[h.path] != nil || e.session.Alive() {
		t.Fatal("clean alias survived detachment")
	}
}

func TestWorkspaceSwitchRestoresPluginEditorDefaultsAndRoots(t *testing.T) {
	a, left, right := workspacePair(t)
	other := t.TempDir()
	pluginConfig := appPluginConfigProvider{st: &a.plugins}
	a.plugins.editorDefaults = map[string]string{".properties": demoEditorID}
	a.chooseGitRoot(left)
	a.openFileTab(filepath.Join(right, "dashboard.txt"))
	a.switchWorkspace(other)
	t.Cleanup(func() { a.eng.Close() })
	if len(a.plugins.editorDefaults) != 0 || !slices.Equal(pluginConfig.WorkspaceRoots(), []string{other}) {
		t.Fatal("previous project settings or roots leaked across the switch")
	}
	a.plugins.editorDefaults = map[string]string{".properties": "builtin"}
	a.switchWorkspace(left)
	if a.plugins.editorDefaults[".properties"] != demoEditorID || !slices.Equal(pluginConfig.WorkspaceRoots(), []string{left, right}) {
		t.Fatal("multi-root session lost its editor preference or plugin workspace scope")
	}
	if a.pinnedGitRoot != left || a.activeProjectRoot() != right {
		t.Fatal("restoring editor preferences changed the selected project or Git pin")
	}
	a.switchWorkspace(other)
	if a.plugins.editorDefaults[".properties"] != "builtin" || !slices.Equal(pluginConfig.WorkspaceRoots(), []string{other}) {
		t.Fatal("single-root session lost its editor preference or retained a detached project")
	}
}
