package plugins

import (
	"os"
	"path/filepath"
	"testing"

	gp "gode/pkg/godeplugin"
)

func TestWebResourceSetAndGeneration(t *testing.T) {
	root := t.TempDir()
	dir, mf := catalogFixture(t, root, "fixture.web", "canvas")
	spec := &mf.Contributes.Editors[0].Renderers[0]
	for _, path := range []string{"../a.js", "ui/index.html", "ui/file.exe", "ui/../bad.js", "ui/path.js?x", "ui/.private.js", "ui/%2f.js", "ui//f.css", "ui/x.html"} {
		spec.Resources = []string{path}
		if ValidateManifest(mf) == nil {
			t.Errorf("accepted %s", path)
		}
	}
	spec.Resources = []string{"ui/page.js", "ui/page.js"}
	if ValidateManifest(mf) == nil {
		t.Fatal("duplicate")
	}
	spec.Resources = []string{"ui/page.js"}
	if ValidateManifest(mf) != nil || validateExtensionPackage(mf, dir, "dev") == nil {
		t.Fatal("missing asset")
	}
	asset := filepath.Join(dir, "ui", "page.js")
	if err := os.WriteFile(asset, []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	putCatalogManifest(t, dir, mf)
	mgr := NewManager(ManagerOptions{UserPluginsDir: t.TempDir(), DevDirs: []string{root}, HostCapabilities: DesktopCapabilities(true), ExtensionGrants: func(string, PluginSource, gp.Manifest) ([]string, bool) { return mf.Permissions, true }})
	defer mgr.Close()
	refs := mgr.Registry().MatchEditors("a.drawing")
	if len(refs) != 1 {
		t.Fatal(mgr.Registry().Diagnostics())
	}
	ref := refs[0].ExtensionRef
	refs[0].Value.Renderers[0].Resources[0] = "ui/something.js"
	if mgr.Registry().MatchEditors("a.drawing")[0].Value.Renderers[0].Resources[0] != "ui/page.js" {
		t.Fatal("shared mutable catalog")
	}
	p := mgr.snapshot().plugins[mf.ID]
	bundle, err := p.pageResources(*spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := bundle.Lookup("ui/unlisted.js"); ok {
		t.Fatal("unlisted file")
	}
	if err := os.WriteFile(asset, []byte("second"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = p.pageResources(*spec); err == nil {
		t.Fatal("changed bytes with old approval")
	}
	if v, _, _ := bundle.Lookup("ui/page.js"); v != "first" {
		t.Fatal("mutable page snapshot")
	}
	mgr.Reload()
	if mgr.Registry().MatchEditors("a.drawing")[0].Generation == ref.Generation {
		t.Fatal("old generation survived an asset change")
	}
	if err := os.Remove(asset); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("index.html", asset); err != nil {
		t.Skip("symlinks unavailable")
	}
	if validateExtensionPackage(mf, dir, "dev") == nil {
		t.Fatal("symbolic link accepted")
	}
}

func TestApprovedWebCapabilityReportedWithoutLaunching(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		m, p, _ := surfaceHost(t, enabled, nil, nil)
		if m.WebViewAvailable(p.PluginID) != enabled || m.WebViewAvailable("absent") {
			t.Fatal("inaccurate capability")
		}
		instance, _ := m.Instance(p.PluginID)
		if st, _ := instance.State(); st != StateStopped {
			t.Fatal("settings started an extension")
		}
	}
}

func TestWebDigestPinsEachProviderResourceSet(t *testing.T) {
	dir, mf := catalogFixture(t, t.TempDir(), "fixture.multiple", "canvas")
	if err := os.WriteFile(filepath.Join(dir, "ui", "extra.js"), []byte("unused"), 0600); err != nil {
		t.Fatal(err)
	}
	mf.Contributes.Panels = []gp.PanelContribution{{ID: "guide", Title: "Guide", Location: "tab", Renderers: []gp.RendererSpec{{Kind: "webview", Entry: "ui/index.html", Resources: []string{"ui/extra.js"}}}}}
	_, old, err := webPackage(dir, mf)
	if err != nil {
		t.Fatal(err)
	}
	// File bytes and union of names stay unchanged. The editor must not
	// silently inherit another provider's resource after installation.
	mf.Contributes.Editors[0].Renderers[0].Resources = []string{"ui/extra.js"}
	_, fresh, err := webPackage(dir, mf)
	if err != nil || old == fresh {
		t.Fatal("approval did not bind resource ownership", err)
	}
}
