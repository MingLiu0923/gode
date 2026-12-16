package ui

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"gode/internal/plugins"
)

func TestEditorCannotWriteAfterPermissionDowngradeInAnotherWindow(t *testing.T) {
	h := newEditorHarness(t)
	h.closePlugins()
	base := t.TempDir()
	makeMgr := func() *plugins.Manager {
		return plugins.NewManager(plugins.ManagerOptions{UserPluginsDir: base, AssetCacheDir: t.TempDir(), HostCapabilities: plugins.NativeEditorCapabilities(), ConfigProvider: appPluginConfigProvider{st: &h.plugins}})
	}
	first := makeMgr()
	defer first.Close()
	ins := plugins.NewInstaller(base, first)
	src := os.Getenv("GODE_TEST_PROPERTIES_DEV")
	helper := src == ""
	if helper {
		src = "../../examples/plugins/properties"
	}
	mf, err := plugins.LoadManifest(src)
	if err != nil {
		t.Fatal(err)
	}
	exe := mf.Runtime.Entry["any"]
	program := []byte("fixture")
	if !helper {
		program, err = os.ReadFile(filepath.Join(src, exe))
		if err != nil {
			t.Fatal(err)
		}
	}
	install := func() {
		var buf bytes.Buffer
		z := zip.NewWriter(&buf)
		body, _ := json.Marshal(mf)
		for name, data := range map[string][]byte{plugins.ManifestFilename: body, exe: program} {
			f, err := z.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = f.Write(data); err != nil {
				t.Fatal(err)
			}
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "form.zip")
		if err := os.WriteFile(path, buf.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := ins.InstallFromURL(t.Context(), path, fmt.Sprintf("%x", sha256.Sum256(buf.Bytes())), "", mf.Permissions, nil); err != nil {
			t.Fatal(err)
		}
	}
	install()
	h.plugins.mgr = makeMgr()
	h.plugins.installer = plugins.NewInstaller(base, h.plugins.mgr)
	mf.Version = "0.1.1"
	mf.Permissions = []string{"document:read"}
	mf.Contributes.Editors[0].Access = "read"
	install()
	if len(ins.LoadInstalled().Plugins[0].GrantedPermissions) != 1 {
		t.Fatal("upgrade did not remove grant")
	}
	r := first.Registry().MatchEditors(h.path)[0]
	mode, _, err := first.EditorAccess(r.ExtensionRef, h.path, false)
	if err != nil || mode != "read" {
		t.Fatal("first manager should have read-only access")
	}
	if helper {
		peer, ok := h.plugins.mgr.Instance(mf.ID)
		if !ok {
			t.Fatal("missing second instance")
		}
		peer.SetTestCommand(os.Args[0], []string{"-test.run=^TestHelperPropertiesEditor$"}, []string{"GODE_TEST_PROPERTIES_EDITOR=1"})
	}
	h.chooseFileEditor(h.path, demoEditorID, false, "")
	tab := h.tabs[h.path]
	if tab == nil || tab.surface == nil {
		t.Fatal("second window did not open the file")
	}
	h.wait(t, func() bool { return tab.surface == nil || !tab.surface.busy })
	if tab.surface == nil || !tab.surface.readOnly || tab.surface.plugin.Version != mf.Version {
		t.Fatal("second window did not open with the new read-only registration", h.statusMsg)
	}
	e := tab.surface
	h.fileEditorEvent(tab, 0, "field-0", "change", []byte(`{"value":"second-window-write"}`))
	h.wait(t, func() bool { return !e.busy })
	h.saveFileEditor(tab, "", false)
	h.wait(t, func() bool { return !e.busy })
	raw, err := os.ReadFile(h.path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != demoSource {
		t.Fatalf("write authorized using obsolete grant, source changed on disk")
	}
}
