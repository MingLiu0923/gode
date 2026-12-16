package plugins

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gode/pkg/godeplugin"
)

func TestRegistryIndexesEveryPointWithoutStartingPlugin(t *testing.T) {
	root := t.TempDir()
	dir, manifest := catalogFixture(t, root, "example.properties", "properties")
	c := &manifest.Contributes
	c.Keybindings = []godeplugin.KeybindingContribution{{Target: "properties", Command: "properties.reference", Key: "Ctrl+Alt+K"}}
	c.SidebarViews = []godeplugin.SidebarViewContribution{{ID: "main", Title: "Browse"}}
	c.StatusBar = []godeplugin.StatusBarContribution{{ID: "status"}}
	c.URLHosts = []string{"*.example.org"}
	c.SettingsSchema = []godeplugin.SettingField{{Key: "siteURL", Label: "URL", Type: "url"}}
	c.SettingsActions = []godeplugin.ActionButton{{ID: "properties.reference", Label: "Test"}}
	putCatalogManifest(t, dir, manifest)
	cfg := &stubConfigProvider{enabled: map[string]bool{}}
	m := NewManager(ManagerOptions{UserPluginsDir: t.TempDir(), DevDirs: []string{root}, AssetCacheDir: t.TempDir(), ConfigProvider: cfg,
		ExtensionGrants: func(string, PluginSource, godeplugin.Manifest) ([]string, bool) { return manifest.Permissions, true },
	})
	defer m.Close()
	r := m.Registry()
	if r.Version != m.CatalogVersion() || len(r.Editors.Entries()) != 1 || len(r.Panels.Entries()) != 1 || len(r.Menus.Entries()) != 1 ||
		len(r.Keybindings.Entries()) != 1 || len(r.Subscriptions.Entries()) != 1 || len(r.SettingsSchema.Entries()) != 1 || len(r.SettingsActions.Entries()) != 1 ||
		len(r.URLHosts.Entries()) != 1 || len(r.SidebarViews.Entries()) != 1 || len(r.Commands.Entries()) != 1 || len(r.StatusBar.Entries()) != 1 {
		t.Fatalf("incomplete registry: %v", r.Diagnostics())
	}
	entry, ok := r.Panels.Lookup(manifest.ID, "help")
	if !ok || entry.Source != SourceDev || entry.Version != "0.1.0" || entry.Generation == 0 || entry.Value.Location != "sidebar" || entry.QualifiedID() != "example.properties/help" {
		t.Fatalf("missing panel metadata: %+v", entry)
	}
	if len(m.CommandEntries()) != 1 || len(m.SidebarContributions()) != 1 || len(m.StatusBarEntries()) != 1 {
		t.Fatal("lost v1 bindings")
	}
	if id, ok := m.MatchExternalURL("https://sub.example.org/test"); !ok || id != manifest.ID {
		t.Fatalf("missing URL rule: %q", id)
	}
	if state, _ := m.Instance(manifest.ID); state == nil {
		t.Fatal("plugin not found")
	} else if st, _ := state.State(); st != StateStopped {
		t.Fatal("static metadata started plugin")
	}
	cfg.mu.Lock()
	cfg.enabled[manifest.ID] = false
	cfg.mu.Unlock()
	if _, ok := r.Panels.Lookup(manifest.ID, "help"); ok || len(r.Editors.Entries()) != 0 || len(m.CommandEntries()) != 0 || len(m.Registry().MatchEditors("settings.properties")) != 0 {
		t.Fatal("disabled plugin left active entries")
	}
	if _, ok := m.MatchExternalURL("https://sub.example.org"); ok {
		t.Fatal("disabled plugin intercepted URL")
	}
	cfg.mu.Lock()
	cfg.enabled[manifest.ID] = true
	cfg.mu.Unlock()
	if len(m.Registry().Editors.Entries()) != 1 {
		t.Fatal("enabling plugin required rediscovery")
	}
}

func TestRegistryIsolatedReloadAndDiagnostics(t *testing.T) {
	root := t.TempDir()
	dir, mf := catalogFixture(t, root, "demo.sheet", "spreadsheet")
	bad := writeFakePluginManifest(t, root, "demo.bad")
	if err := os.WriteFile(filepath.Join(bad, ManifestFilename), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	m := NewManager(ManagerOptions{UserPluginsDir: t.TempDir(), DevDirs: []string{root}, AssetCacheDir: t.TempDir()})
	defer m.Close()
	old := m.Registry()
	d := old.Diagnostics()
	if len(d) != 1 || d[0].Dir != bad || d[0].Source != SourceDev || d[0].Message == "" || len(old.Editors.Entries()) != 2 {
		t.Fatalf("invalid manifest not isolated: %v", d)
	}
	a := old.MatchEditors("stock.CSV")
	if len(a) != 1 {
		t.Fatalf("lost CSV: %v", a)
	}
	a[0].Value.Extensions[0] = ".bad"
	a[0].Value.Renderers[0].Requires[0] = "bad/1"
	m.List()[0].Manifest.Contributes.Editors[0].Renderers[0].Kind = "bad"
	first, ok := old.Editors.Lookup(mf.ID, "delimited")
	if !ok || first.Value.Extensions[0] != ".csv" || first.Value.Renderers[0].Kind != "native" || first.Value.Renderers[0].Requires[0] != "ui.grid/1" {
		t.Fatal("extension metadata was mutable")
	}
	mf.Contributes.Editors[0].Extensions = []string{".new"}
	putCatalogManifest(t, dir, mf)
	m.Reload()
	now := m.Registry()
	if now.Version <= old.Version || len(now.MatchEditors("file.csv")) != 0 || len(now.MatchEditors("file.new")) != 1 || len(old.MatchEditors("file.csv")) != 1 {
		t.Fatal("index was not replaced as a unit")
	}
	if now.MatchEditors("file.new")[0].Generation == first.Generation {
		t.Fatal("reused stale provider generation")
	}
	if err := m.DetachForSwap(mf.ID); err != nil {
		t.Fatal(err)
	}
	if len(m.Registry().Editors.Entries()) > 0 {
		t.Fatal("detached editor still registered")
	}
	m.Reload()
	m.Close()
	m.Reload()
	if len(m.Registry().Editors.Entries()) > 0 {
		t.Fatal("closed manager retained editors")
	}
}

func TestEditorSelectionSuffixPriorityAndFallback(t *testing.T) {
	root := t.TempDir()
	for _, id := range []string{"z.test", "a.test"} {
		dir, mf := catalogFixture(t, root, id, "spreadsheet")
		mf.Contributes.Editors[0].Extensions = []string{".gz", ".tar.gz"}
		mf.Contributes.Editors[1].Extensions = []string{".gz"}
		putCatalogManifest(t, dir, mf)
	}
	m := NewManager(ManagerOptions{UserPluginsDir: t.TempDir(), DevDirs: []string{root}, AssetCacheDir: t.TempDir()})
	defer m.Close()
	r := m.Registry()
	name := filepath.Join("folder.tar.gz", "Backup.TAR.GZ")
	var got []string
	for _, v := range r.MatchEditors(name) {
		got = append(got, v.QualifiedID())
	}
	if !slices.Equal(got, []string{"a.test/delimited", "z.test/delimited", "a.test/workbook", "z.test/workbook"}) {
		t.Fatalf("suffix order or deduplication: %v", got)
	}
	for _, other := range []string{"notesgz", "report.tar.gz.bak", "a.csv", filepath.Join("backup.gz", "README")} {
		if len(r.MatchEditors(other)) != 0 {
			t.Fatalf("matched %q", other)
		}
	}
	workspace := map[string]string{".gz": "z.test/workbook", ".tar.gz": "a.test/delimited"}
	user := map[string]string{".tar.gz": "z.test/delimited"}
	for _, tc := range []struct {
		prefs   EditorSelection
		want    string
		invalid bool
	}{
		{EditorSelection{}, "", false},
		{EditorSelection{Explicit: "builtin", Workspace: workspace}, "", false},
		{EditorSelection{Explicit: "a.test/workbook", Workspace: workspace, User: user}, "a.test/workbook", false},
		{EditorSelection{Workspace: workspace, User: user}, "a.test/delimited", false},
		{EditorSelection{Workspace: map[string]string{".gz": "z.test/workbook"}, User: user}, "z.test/workbook", false},
		{EditorSelection{User: user}, "z.test/delimited", false},
		{EditorSelection{Workspace: map[string]string{".tar.gz": "missing/id"}, User: user}, "", true},
		{EditorSelection{Explicit: "a.test/delimited-extra", User: user}, "", true},
	} {
		v, err := r.ResolveEditor(name, tc.prefs)
		if v.QualifiedID() != tc.want || (err != nil) != tc.invalid {
			t.Errorf("%+v: got %s (%v), want %s", tc.prefs, v.QualifiedID(), err, tc.want)
		}
	}
	if v, err := r.ResolveEditor("other.txt", EditorSelection{Explicit: got[0]}); err == nil || v.PluginID != "" || !strings.Contains(err.Error(), got[0]) {
		t.Fatal("explicit provider accepted unrelated file")
	}
}
