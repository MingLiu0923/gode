package plugins

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gode/pkg/godeplugin"
)

// Surface activation must stop at initialize, without sending the file,
// executing a command or opening a view.
type catalogPeer struct{ godeplugin.BaseHandler }

func (catalogPeer) Open(context.Context, godeplugin.OpenRequest, godeplugin.Snapshot) (godeplugin.Session, godeplugin.State, error) {
	panic("activation must not open a document")
}

func (catalogPeer) Initialize(_ context.Context, p godeplugin.InitParams) (godeplugin.InitResult, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return godeplugin.InitResult{}, err
	}
	err = os.WriteFile("handshake.json", b, 0600)
	return godeplugin.InitResult{ProtocolVersion: 1, Capabilities: strings.Fields(os.Getenv("GODE_TEST_CATALOG_CAPS"))}, err
}

func (catalogPeer) ConfigChanged(_ context.Context, p godeplugin.ConfigChangedParams) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return os.WriteFile("config.json", b, 0600)
}

func TestHelperCatalogPeer(t *testing.T) {
	if os.Getenv("GODE_TEST_CATALOG_PEER") == "" {
		return
	}
	server := godeplugin.NewServer(os.Stdout, catalogPeer{})
	if slices.Contains(strings.Fields(os.Getenv("GODE_TEST_CATALOG_CAPS")), godeplugin.CapabilityGrid) {
		if err := server.RegisterGridEditor("delimited", catalogPeer{}); err != nil {
			os.Exit(2)
		}
	}
	if err := server.Serve(context.Background(), os.Stdin); err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}

func useCatalogPeer(t *testing.T, m *Manager, id, caps string) *Instance {
	t.Helper()
	p, ok := m.Instance(id)
	if !ok {
		t.Fatalf("not found: %s: %+v", id, m.Registry().Diagnostics())
	}
	p.SetTestCommand(os.Args[0], []string{"-test.run=^TestHelperCatalogPeer$"}, []string{"GODE_TEST_CATALOG_PEER=1", "GODE_TEST_CATALOG_CAPS=" + caps})
	return p
}

func TestExtensionPermissionBoundaries(t *testing.T) {
	root := t.TempDir()
	dir, mf := catalogFixture(t, root, "demo.editor", "spreadsheet")
	ins := NewInstaller(root, nil)
	rec := InstalledRecord{ID: mf.ID, Version: mf.Version, GrantedPermissions: []string{"document:read", "secrets:read-write", "workspace:read"}}
	cfg := &stubConfigProvider{enabled: map[string]bool{}, secRefs: map[string]map[string]string{mf.ID: {"apiToken": "$GODE_TEST_CATALOG_SECRET"}}}
	t.Setenv("GODE_TEST_CATALOG_SECRET", "fixture")
	m := NewManager(ManagerOptions{UserPluginsDir: root, AssetCacheDir: t.TempDir(), ConfigProvider: cfg, HostCapabilities: []string{"editor/1", "ui.native/1", "ui.grid/1", "surface/1"}})
	defer m.Close()
	checkDenied := func() {
		t.Helper()
		inst := useCatalogPeer(t, m, mf.ID, "editor/1")
		if len(m.EffectivePermissions(inst)) != 0 || inst.EnsureStarted(t.Context()) == nil {
			t.Fatal("unapproved plugin got access")
		}
		if _, err := os.Stat(filepath.Join(dir, "handshake.json")); !os.IsNotExist(err) {
			t.Fatal("process launched before trust decision")
		}
	}
	reload := func() {
		t.Helper()
		if err := ins.saveInstalled(InstalledManifest{Plugins: []InstalledRecord{rec}}); err != nil {
			t.Fatal(err)
		}
		m.Reload()
	}
	checkDenied()
	reload()
	checkDenied()
	rec.ExtensionsApproved = true
	rec.Version = "other"
	reload()
	checkDenied()
	rec.Version = mf.Version
	reload()
	inst := useCatalogPeer(t, m, mf.ID, "editor/1 ui.native/1 ui.grid/1 surface/1")
	if got := m.EffectivePermissions(inst); !slices.Equal(got, []string{"document:read"}) {
		t.Fatalf("unrequested permissions: %v", got)
	}
	if err := inst.EnsureStarted(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := m.PushConfig(t.Context(), mf.ID); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"handshake.json", "config.json"} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		var msg godeplugin.InitParams
		if err = json.Unmarshal(b, &msg); err != nil {
			t.Fatal(err)
		}
		if len(msg.WorkspaceRoots) != 0 || len(msg.Secrets) != 0 {
			t.Fatalf("%s exposed private context", name)
		}
	}
	rec.GrantedPermissions = []string{"document:write"}
	reload()
	if len(m.EffectivePermissions(inst)) != 0 || inst.EnsureStarted(t.Context()) == nil {
		t.Fatal("removed instance can inherit replacement's privileges")
	}
}

func TestCatalogDoesNotReuseIdentityAcrossWorkspaces(t *testing.T) {
	root := t.TempDir()
	catalogFixture(t, root, "demo.editor", "properties")
	opts := ManagerOptions{UserPluginsDir: t.TempDir(), DevDirs: []string{root}, AssetCacheDir: t.TempDir()}
	first, second := NewManager(opts), NewManager(opts)
	defer first.Close()
	defer second.Close()
	if first.Registry().Editors.Entries()[0].ExtensionRef == second.Registry().Editors.Entries()[0].ExtensionRef {
		t.Fatal("another manager can accept a foreign provider reference")
	}
}

func TestActivateEditorRechecksRendererOrderAndGrants(t *testing.T) {
	const caps = "surface/1 editor/1 ui.grid/1 ui.native/1 ui.webview/1"
	for _, tc := range []struct {
		name, host, peer, grants, mode, renderer string
		readOnly, started                        bool
	}{
		{"no host support", "", caps, "document:read", "", "", false, false},
		{"no read permission", caps, caps, "document:write", "", "", false, false},
		{"obsolete version", "surface/1 editor/1 ui.native/1 ui.grid/2", caps, "document:read", "", "", false, false},
		{"ordered host and peer", caps, caps, "document:read document:write ui:webview", "edit", "native", false, true},
		{"grant read only", caps, caps, "document:read", "read", "native", false, true},
		{"resource read only", caps, caps, "document:read document:write", "read", "native", true, true},
		{"peer falls back", caps, "surface/1 editor/1 ui.webview/1", "document:read ui:webview", "read", "webview", false, true},
		{"page not granted", caps, "surface/1 editor/1 ui.webview/1", "document:read", "", "", false, true},
		{"legacy handshake", caps, "", "document:read", "", "", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dir, mf := catalogFixture(t, root, "test.sheet", "spreadsheet")
			mf.Contributes.Editors[0].Renderers = append(mf.Contributes.Editors[0].Renderers, godeplugin.RendererSpec{Kind: "webview", Entry: "ui/index.html"})
			mf.Permissions = append(mf.Permissions, "ui:webview")
			putCatalogManifest(t, dir, mf)
			m := NewManager(ManagerOptions{
				UserPluginsDir: t.TempDir(), DevDirs: []string{root}, AssetCacheDir: t.TempDir(),
				HostCapabilities: strings.Fields(tc.host),
				ExtensionGrants: func(string, PluginSource, godeplugin.Manifest) ([]string, bool) {
					return strings.Fields(tc.grants), true
				},
			})
			defer m.Close()
			inst := useCatalogPeer(t, m, mf.ID, tc.peer)
			chosen, err := m.Registry().ResolveEditor("draft.csv", EditorSelection{Explicit: "test.sheet/delimited"})
			if err != nil {
				t.Fatal(err)
			}
			// A caller cannot widen the real manifest's declaration via its snapshot.
			chosen.Value.Renderers[0].Requires = nil
			active, err := m.ActivateProvider(t.Context(), chosen.ExtensionRef, tc.readOnly)
			if (err != nil) != (tc.mode == "") || active.Mode != tc.mode || active.Renderer.Kind != tc.renderer {
				t.Fatalf("got %+v (%v), want mode %q and renderer %q", active, err, tc.mode, tc.renderer)
			}
			if state, _ := inst.State(); (state == StateRunning) != tc.started {
				t.Fatalf("unexpected process state %s", state)
			}
		})
	}
}

func TestActivatePanelRejectsStaleOrUnrelatedReferences(t *testing.T) {
	root := t.TempDir()
	dir, mf := catalogFixture(t, root, "test.tools", "properties")
	m := NewManager(ManagerOptions{UserPluginsDir: t.TempDir(), DevDirs: []string{root}, AssetCacheDir: t.TempDir(),
		HostCapabilities: []string{"surface/1", "panel/1", "ui.native/1"},
		ExtensionGrants:  func(string, PluginSource, godeplugin.Manifest) ([]string, bool) { return nil, true },
	})
	defer m.Close()
	p := useCatalogPeer(t, m, mf.ID, "surface/1 panel/1 ui.native/1")
	r := m.Registry()
	v, ok := r.Panels.Lookup(mf.ID, "help")
	if !ok {
		t.Fatal("missing panel")
	}
	if _, err := m.ActivateProvider(t.Context(), r.Commands.Entries()[0].ExtensionRef, false); err == nil {
		t.Fatal("activated a command as a file provider")
	}
	if state, _ := p.State(); state != StateStopped {
		t.Fatal("bad reference started the process")
	}
	res, err := m.ActivateProvider(t.Context(), v.ExtensionRef, false)
	if err != nil || res.Mode != "panel" || res.Renderer.Kind != "native" {
		t.Fatalf("panel: %+v, %v", res, err)
	}
	mf.Contributes.Panels[0].Title = "Renamed"
	putCatalogManifest(t, dir, mf)
	m.Reload()
	fresh := useCatalogPeer(t, m, mf.ID, "surface/1 panel/1 ui.native/1")
	if _, err := m.ActivateProvider(t.Context(), v.ExtensionRef, false); err == nil {
		t.Fatal("accepted stale panel selection")
	}
	if state, _ := fresh.State(); state != StateStopped {
		t.Fatal("foreign reference started a new process")
	}
}

func TestUntrustedMixedExtensionCannotClaimURLsOrCommands(t *testing.T) {
	root := t.TempDir()
	dir, mf := catalogFixture(t, root, "demo.mixed", "properties")
	mf.Contributes.URLHosts = []string{"*.example.org"}
	mf.Contributes.SidebarViews = []godeplugin.SidebarViewContribution{{ID: "demo", Title: "Example"}}
	putCatalogManifest(t, dir, mf)
	m := NewManager(ManagerOptions{UserPluginsDir: t.TempDir(), DevDirs: []string{root}, AssetCacheDir: t.TempDir()})
	defer m.Close()
	if id, ok := m.MatchExternalURL("https://www.example.org/issues"); ok {
		t.Errorf("unapproved %s intercepted an external link", id)
	}
	if len(m.CommandEntries()) != 0 || len(m.SidebarContributions()) != 0 {
		t.Error("untrusted package exposed activatable v1 shortcuts")
	}
	if got := m.Registry().Editors.Entries(); len(got) != 1 {
		t.Fatalf("declarations should stay inspectable: %v", got)
	}
}

func TestV1PermissionsDoNotImplyDocumentAuthority(t *testing.T) {
	root := t.TempDir()
	dir := writeFakePluginManifest(t, root, "demo.legacy")
	mf, err := LoadManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	mf.Permissions = append(mf.Permissions, "document:read", "document:write", "ui:webview")
	putCatalogManifest(t, dir, mf)
	m := NewManager(ManagerOptions{UserPluginsDir: root, AssetCacheDir: t.TempDir()})
	defer m.Close()
	for _, record := range []bool{false, true} {
		if record {
			if err := NewInstaller(root, nil).saveInstalled(InstalledManifest{Plugins: []InstalledRecord{{ID: mf.ID, Version: mf.Version, GrantedPermissions: mf.Permissions}}}); err != nil {
				t.Fatal(err)
			}
			m.Reload()
		}
		p, ok := m.Instance(mf.ID)
		if !ok {
			t.Fatal("legacy plugin lost")
		}
		perms := m.EffectivePermissions(p)
		if !slices.Equal(perms, []string{"mcp:register", "network:https://*.atlassian.net"}) {
			t.Errorf("record=%t: unexpected grants %v", record, perms)
		}
	}
}

func TestActivationScopesOptionalContributions(t *testing.T) {
	root := t.TempDir()
	dir, mf := catalogFixture(t, root, "test.props", "properties")
	mf.Contributes.Menus = append(mf.Contributes.Menus, godeplugin.MenuContribution{Location: "panel.title", Target: "help", Command: "properties.reference"})
	mf.Contributes.Keybindings = []godeplugin.KeybindingContribution{{Target: "properties", Command: "properties.reference", Key: "Alt+F9"}}
	mf.Contributes.Subscriptions = append(mf.Contributes.Subscriptions,
		godeplugin.SubscriptionContribution{Topic: "theme.changed", Scope: "window"},
		godeplugin.SubscriptionContribution{Topic: "workspace.filesChanged", Scope: "workspace"})
	mf.Permissions = append(mf.Permissions, "workspace:read")
	putCatalogManifest(t, dir, mf)
	const all = "surface/1 editor/1 panel/1 ui.native/1 menus/1 keybindings/1 events/1"
	m := NewManager(ManagerOptions{UserPluginsDir: t.TempDir(), DevDirs: []string{root}, AssetCacheDir: t.TempDir(),
		HostCapabilities: strings.Fields(all),
		ExtensionGrants: func(string, PluginSource, godeplugin.Manifest) ([]string, bool) {
			return []string{"document:read"}, true
		},
	})
	defer m.Close()
	peer := useCatalogPeer(t, m, mf.ID, all)
	registry := m.Registry()
	editor := registry.Editors.Entries()[0]
	panel := registry.Panels.Entries()[0]
	open := func(ref ExtensionRef) ProviderActivation {
		t.Helper()
		got, err := m.ActivateProvider(t.Context(), ref, false)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	e := open(editor.ExtensionRef)
	if len(e.Menus) != 1 || e.Menus[0].Target != "properties" || len(e.Keybindings) != 1 || len(e.Subscriptions) != 2 {
		t.Fatalf("wrong negotiated editor hooks: %+v", e)
	}
	p := open(panel.ExtensionRef)
	if len(p.Menus) != 1 || p.Menus[0].Target != "help" || len(p.Keybindings) != 0 || len(p.Subscriptions) != 1 || p.Subscriptions[0].Scope != "window" {
		t.Fatalf("panel received another provider's hooks: %+v", p)
	}
	if err := peer.Stop(); err != nil {
		t.Fatal(err)
	}
	useCatalogPeer(t, m, mf.ID, "surface/1 editor/1 ui.native/1")
	e = open(editor.ExtensionRef)
	if len(e.Menus)+len(e.Keybindings)+len(e.Subscriptions) != 0 {
		t.Fatal("old process capabilities survived a restart")
	}
}
