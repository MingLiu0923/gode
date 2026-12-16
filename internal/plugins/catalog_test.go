package plugins

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"gode/pkg/godeplugin"
)

func putCatalogManifest(t *testing.T, dir string, m godeplugin.Manifest) {
	t.Helper()
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ManifestFilename), data, 0600); err != nil {
		t.Fatal(err)
	}
}

func catalogFixture(t *testing.T, root, id, sample string) (string, godeplugin.Manifest) {
	t.Helper()
	data, err := os.ReadFile("../../docs/plugin-extension/" + sample + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var m godeplugin.Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, id)
	if err := os.MkdirAll(filepath.Join(dir, "ui"), 0700); err != nil {
		t.Fatal(err)
	}
	m.ID = id
	m.Runtime.Entry = map[string]string{"any": "stub"}
	for _, file := range []string{"stub", "ui/index.html"} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte("fixture"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	putCatalogManifest(t, dir, m)
	return dir, m
}

func TestReloadReplacesChangedContributionsWithoutVersionBump(t *testing.T) {
	root := t.TempDir()
	dir := writeFakePluginManifest(t, root, "demo.tools")
	m := NewManager(ManagerOptions{UserPluginsDir: root, AssetCacheDir: t.TempDir()})
	defer m.Close()
	old, _ := m.Instance("demo.tools")
	mf, err := LoadManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	mf.Contributes.Commands[0].Title = "Renamed"
	mf.Permissions[0] = "workflow:run"
	putCatalogManifest(t, dir, mf)
	m.Reload()
	if got := m.CommandEntries(); len(got) != 1 || got[0].Command.Title != "Renamed" {
		t.Fatalf("stale command: %v", got)
	}
	fresh, _ := m.Instance("demo.tools")
	if fresh == old || slices.Contains(m.EffectivePermissions(fresh), "mcp:register") {
		t.Fatal("instance kept the previous permissions")
	}
	m.Reload()
	if same, _ := m.Instance("demo.tools"); same != fresh {
		t.Fatal("reload discarded an unchanged instance")
	}
}

func TestCatalogListIsIsolated(t *testing.T) {
	root := t.TempDir()
	dir := writeFakePluginManifest(t, root, "demo.tools")
	mf, err := LoadManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	mf.Contributes.SettingsSchema = []godeplugin.SettingField{{Key: "theme", Options: []string{"light"}, ShowWhen: map[string]string{"show": "yes"}}}
	putCatalogManifest(t, dir, mf)
	m := NewManager(ManagerOptions{UserPluginsDir: root, AssetCacheDir: t.TempDir()})
	defer m.Close()
	s := m.List()[0].Manifest
	s.Contributes.Commands[0].Title = "broken"
	s.Contributes.SettingsSchema[0].Options[0] = "broken"
	s.Contributes.SettingsSchema[0].ShowWhen["show"] = "broken"
	s.Runtime.Entry["any"] = "broken"
	s.Permissions[0] = "broken"
	got := m.List()[0].Manifest
	if got.Contributes.Commands[0].Title != "Fake Cmd" || got.Contributes.SettingsSchema[0].Options[0] != "light" || got.Contributes.SettingsSchema[0].ShowWhen["show"] != "yes" || got.Runtime.Entry["any"] != "" || got.Permissions[0] != "mcp:register" {
		t.Fatal("caller mutated the live registry via a snapshot")
	}
}

func TestCatalogReadWhileReloading(t *testing.T) {
	root := t.TempDir()
	writeFakePluginManifest(t, root, "demo.tools")
	m := NewManager(ManagerOptions{UserPluginsDir: root, AssetCacheDir: t.TempDir()})
	defer m.Close()
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 30 {
				items := m.List()
				if len(items) != 1 || !strings.HasPrefix(items[0].Manifest.ID, "demo.") {
					t.Error("partial registry")
					return
				}
				if len(m.SidebarContributions()) != 1 || len(m.CommandEntries()) != 1 || len(m.StatusBarEntries()) != 1 {
					t.Error("missing v1 contribution")
					return
				}
			}
		})
	}
	for range 15 {
		m.Reload()
	}
	wg.Wait()
}

func TestCacheAndNotificationsCannotOutliveRegistration(t *testing.T) {
	root := t.TempDir()
	dir := writeFakePluginManifest(t, root, "demo.tools")
	cfg := &stubConfigProvider{enabled: map[string]bool{}}
	notifications := 0
	m := NewManager(ManagerOptions{UserPluginsDir: root, AssetCacheDir: t.TempDir(), ConfigProvider: cfg,
		OnNotify:       func(string, godeplugin.HostNotifyParams) { notifications++ },
		OnPersistState: func(string, godeplugin.HostPersistStateParams) { notifications++ },
	})
	defer m.Close()
	old, _ := m.Instance("demo.tools")
	old.SetTestCommand(os.Args[0], []string{"-test.run=^TestHelperFakePluginProcess$"}, []string{"GODE_FAKE_PLUGIN_MODE=normal"})
	const uri = "gode-asset://demo.tools/media/1"
	if _, err := m.ResolveAsset(t.Context(), "", uri); err != nil {
		t.Fatal(err)
	}
	checkBlocked := func() {
		t.Helper()
		if _, err := m.ResolveAsset(t.Context(), "", uri); err == nil {
			t.Error("cached asset outlived plugin authority")
		}
	}
	cfg.mu.Lock()
	cfg.enabled["demo.tools"] = false
	cfg.mu.Unlock()
	checkBlocked()
	cfg.mu.Lock()
	cfg.enabled["demo.tools"] = true
	cfg.mu.Unlock()
	mf, err := LoadManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	mf.Version = "2.0.0"
	putCatalogManifest(t, dir, mf)
	m.Reload()
	old.onNotify("demo.tools", godeplugin.HostNotifyParams{Message: "stale"})
	old.onPersistState("demo.tools", godeplugin.HostPersistStateParams{Config: map[string]string{"x": "stale"}})
	if notifications != 0 {
		t.Fatal("old instance sent notifications after reload")
	}
	if err := m.DetachForSwap("demo.tools"); err != nil {
		t.Fatal(err)
	}
	checkBlocked()
	m.Close()
	checkBlocked()
}

func TestRegistryRespectsSourcePriority(t *testing.T) {
	user, dev, builtin := t.TempDir(), t.TempDir(), t.TempDir()
	installedDir := writeFakePluginManifest(t, user, "sample.tools")
	writeFakePluginManifest(t, dev, "sample.tools")
	writeFakePluginManifest(t, builtin, "sample.tools")
	m := NewManager(ManagerOptions{UserPluginsDir: user, AssetCacheDir: t.TempDir(), DevDirs: []string{dev}, BundledDirs: []string{builtin}})
	defer m.Close()
	check := func(src PluginSource) {
		t.Helper()
		entries := m.Registry().Commands.Entries()
		if len(entries) != 1 || entries[0].Source != src {
			t.Fatalf("found %v, wanted %s", entries, src)
		}
	}
	check(SourceInstalled)
	if err := os.Remove(filepath.Join(installedDir, ManifestFilename)); err != nil {
		t.Fatal(err)
	}
	m.Reload()
	check(SourceDev)
	m.SetDevDirs(nil)
	check(SourceBundled)
}

func TestCloseDuringDiscoveryDoesNotRepublish(t *testing.T) {
	root := t.TempDir()
	started, proceed := make(chan struct{}), make(chan struct{})
	m := NewManager(ManagerOptions{UserPluginsDir: t.TempDir(), DevDirs: []string{root}, AssetCacheDir: t.TempDir(),
		ExtensionGrants: func(string, PluginSource, godeplugin.Manifest) ([]string, bool) {
			close(started)
			<-proceed
			return nil, false
		},
	})
	catalogFixture(t, root, "demo.props", "properties")
	done := make(chan struct{})
	go func() { m.Reload(); close(done) }()
	select {
	case <-started:
	case <-done:
		t.Fatal("discovery did not validate package trust")
	}
	m.Close()
	close(proceed)
	<-done
	if len(m.List()) != 0 || len(m.Registry().Editors.Entries()) != 0 {
		t.Fatal("concurrent discovery revived a closed manager")
	}
}

type reloadingConfig struct {
	stubConfigProvider
	onCheck func()
}

func (c *reloadingConfig) PluginEnabled(id string) bool {
	c.mu.Lock()
	fn := c.onCheck
	c.onCheck = nil
	c.mu.Unlock()
	if fn != nil {
		fn()
	}
	return true
}

func TestToolCallNeverMovesToReplacementWithSameID(t *testing.T) {
	root := t.TempDir()
	dir := writeFakePluginManifest(t, root, "demo.tools")
	cfg := &reloadingConfig{}
	m := NewManager(ManagerOptions{UserPluginsDir: root, AssetCacheDir: t.TempDir(), ConfigProvider: cfg})
	defer m.Close()
	discover := func() {
		inst, ok := m.Instance("demo.tools")
		if !ok {
			t.Fatal("missing instance")
		}
		inst.SetTestCommand(os.Args[0], []string{"-test.run=^TestHelperFakePluginProcess$"}, []string{"GODE_FAKE_PLUGIN_MODE=normal"})
		if tools := m.ListAllMCPTools(t.Context()); len(tools) != 1 {
			t.Fatalf("tools=%v", tools)
		}
	}
	discover()
	// Trigger a real replacement between routing a call and authorization.
	cfg.mu.Lock()
	cfg.onCheck = func() {
		mf, err := LoadManifest(dir)
		if err != nil {
			t.Fatal(err)
		}
		mf.Version = "2.0.0"
		putCatalogManifest(t, dir, mf)
		m.Reload()
		discover()
	}
	cfg.mu.Unlock()
	if _, err := m.CallPluginMCPTool(t.Context(), "fake_echo", json.RawMessage("{}")); err == nil {
		t.Fatal("old call went to a new instance")
	}
	if _, err := m.CallPluginMCPTool(t.Context(), "fake_echo", json.RawMessage("{}")); err != nil {
		t.Fatal(err)
	}
}
