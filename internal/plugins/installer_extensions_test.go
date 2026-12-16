package plugins

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gode/internal/config"
	"gode/pkg/godeplugin"
)

const installEditorManifest = `{
  "id":"demo.editor", "name":"Editor", "version":"1.0.0",
  "engines":{"protocol":1,"gode":">=0.7.0"},
  "runtime":{"kind":"stdio-rpc","entry":{"any":"bin/editor"}},
  "permissions":["document:read","document:write"],
  "contributes":{"editors":[{
    "id":"main","title":"Editor","extensions":[".sample"],"source":"text","access":"edit",
    "renderers":[{"kind":"native"}]
  }]}
}`

func installerArchive(t *testing.T, manifest string) (string, string) {
	t.Helper()
	data, digest := buildTestZip(t, map[string][]byte{
		ManifestFilename: []byte(manifest),
		"bin/editor":     []byte("test program"),
	})
	path := filepath.Join(t.TempDir(), "package.zip")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path, digest
}

func TestInstallerExtensionsURLRequiresExplicitApproval(t *testing.T) {
	base := t.TempDir()
	writeFakePluginManifest(t, base, "demo.editor")
	mgr := NewManager(ManagerOptions{UserPluginsDir: base, AssetCacheDir: t.TempDir(), ConfigProvider: &stubConfigProvider{}})
	defer mgr.Close()
	old, ok := mgr.Instance("demo.editor")
	if !ok {
		t.Fatal("old plugin not discovered")
	}
	ins := NewInstaller(base, mgr)
	path, digest := installerArchive(t, installEditorManifest)
	_, err := ins.InstallFromURL(t.Context(), path, "", "", nil, nil)
	var review *ExtensionApprovalRequired
	if !errors.As(err, &review) || review.PluginID != "demo.editor" || review.Version != "1.0.0" || review.SHA256 != digest ||
		!slices.Equal(review.Permissions, []string{"document:read", "document:write"}) {
		t.Fatalf("wrong approval details: %+v, %v", review, err)
	}
	for _, grants := range [][]string{{}, {"document:read"}} {
		if _, err := ins.InstallFromURL(t.Context(), path, digest, "", grants, nil); err == nil {
			t.Fatalf("accepted incomplete grants %v", grants)
		}
		if current, _ := mgr.Instance("demo.editor"); current != old {
			t.Fatal("rejected upgrade detached the previous instance")
		}
	}
	if len(ins.LoadInstalled().Plugins) != 0 {
		t.Fatal("rejected upgrade persisted permissions")
	}

	granted := []string{"document:read", "document:write", "secrets:read-write"}
	if _, err := ins.InstallFromURL(t.Context(), path, digest, "", granted, nil); err != nil {
		t.Fatal(err)
	}
	rec := loadInstalledRecords(base)["demo.editor"]
	if rec.Version != "1.0.0" || rec.SHA256 != digest || rec.RegistryID != "direct-url" || !rec.ExtensionsApproved {
		t.Fatalf("wrong approval metadata: %+v", rec)
	}
	if !slices.Equal(rec.GrantedPermissions, []string{"document:read", "document:write"}) {
		t.Fatalf("wrong permissions after direct install: %+v", rec)
	}
	current, ok := mgr.Instance("demo.editor")
	if !ok || current == old {
		t.Fatal("successful upgrade did not replace the legacy instance")
	}
	if state, _ := current.State(); state != StateStopped {
		t.Fatalf("installation launched the extension: %s", state)
	}
	if err := ins.Uninstall("demo.editor"); err != nil {
		t.Fatal(err)
	}
	if _, ok := mgr.Instance("demo.editor"); ok || len(loadInstalledRecords(base)) != 0 {
		t.Fatal("uninstallation left an extension or its approval behind")
	}
}

func TestInstallerExtensionsDistinguishesEmptyAndMissingApproval(t *testing.T) {
	const panel = `{
		"id":"demo.panel","name":"Panel","version":"1.0.0","engines":{"protocol":1},
		"runtime":{"kind":"stdio-rpc","entry":{"any":"bin/editor"}},
		"contributes":{"panels":[{"id":"tools","title":"Tools","location":"tab","renderers":[{"kind":"native"}]}]}
	}`
	ins := NewInstaller(t.TempDir(), nil)
	path, digest := installerArchive(t, panel)
	if _, err := ins.InstallFromURL(t.Context(), path, digest, "", nil, nil); err == nil {
		t.Error("approved a direct install without consent")
	}
	if _, err := ins.InstallFromURL(t.Context(), path, digest, "", []string{}, nil); err != nil {
		t.Fatal(err)
	}
	if !loadInstalledRecords(ins.baseDir)["demo.panel"].ExtensionsApproved {
		t.Fatal("discovery lost approval for a panel without permissions")
	}
}

func TestInstallerExtensionsPreservesLegacyDirectInstall(t *testing.T) {
	const legacy = `{
		"id":"demo.legacy","name":"Legacy","version":"1.0.0",
		"runtime":{"kind":"stdio-rpc","entry":{"any":"bin/editor"}},
		"permissions":["mcp:register"],"contributes":{"commands":[{"id":"open","title":"Open"}]}
	}`
	ins := NewInstaller(t.TempDir(), nil)
	path, digest := installerArchive(t, legacy)
	rec, err := ins.InstallFromURL(t.Context(), path, digest, "", nil, nil)
	if err != nil || rec.ExtensionsApproved || !slices.Equal(rec.GrantedPermissions, []string{"mcp:register"}) {
		t.Fatalf("v1 direct install lost its permissions: %+v, %v", rec, err)
	}
}

func TestInstallerExtensionsChecksRegistryAndPackageRequirements(t *testing.T) {
	path, digest := installerArchive(t, strings.Replace(installEditorManifest, ">=0.7.0", ">=0.8.0", 1))
	grants := []string{"document:read", "document:write"}
	base := t.TempDir()
	writeFakePluginManifest(t, base, "demo.editor")
	mgr := NewManager(ManagerOptions{UserPluginsDir: base, AssetCacheDir: t.TempDir(), ConfigProvider: &stubConfigProvider{}})
	defer mgr.Close()
	old, ok := mgr.Instance("demo.editor")
	if !ok {
		t.Fatal("old plugin not discovered")
	}
	ins := NewInstaller(base, mgr)
	var review *ExtensionApprovalRequired
	for _, approval := range [][]string{nil, grants} {
		if _, err := ins.InstallFromURL(t.Context(), path, digest, "", approval, nil); err == nil || errors.As(err, &review) {
			t.Errorf("incompatible package accepted for installation or review: %v", err)
		}
	}
	if current, _ := mgr.Instance("demo.editor"); current != old {
		t.Fatal("incompatible package detached the previous version")
	}
	entry := MarketplaceEntry{RegistryID: "local", RegistryURL: path, Plugin: RegistryPlugin{ID: "demo.editor"}}
	ver := RegistryVersion{
		Version: "1.0.0", ProtocolVersion: 1, MinGodeVersion: ">=0.6.0", Permissions: grants,
		Artifacts: map[string]RegistryArtifact{"any": {URL: path, SHA256: digest}},
	}
	ins = NewInstaller(t.TempDir(), nil)
	if _, err := ins.InstallFromRegistry(t.Context(), entry, ver, grants, "0.7.0", nil); err == nil {
		t.Error("registry metadata bypassed package minimum version")
	}
	ver.MinGodeVersion = ">=0.8.0"
	ver.Permissions = []string{"document:read"}
	if _, err := ins.InstallFromRegistry(t.Context(), entry, ver, grants, "0.8.0", nil); err == nil {
		t.Error("accepted package permission missing from registry disclosure")
	}
	ver.Permissions = grants
	ver.Version = ""
	if _, err := ins.InstallFromRegistry(t.Context(), entry, ver, grants, "0.8.0", nil); err == nil {
		t.Error("accepted a registry extension with no declared package version")
	}
	ver.Version = "1.0.0"
	if _, err := ins.InstallFromRegistry(t.Context(), entry, ver, grants, "0.8.0", nil); err != nil {
		t.Fatal(err)
	}
	rec := loadInstalledRecords(ins.baseDir)["demo.editor"]
	if rec.Version != "1.0.0" || rec.SHA256 != digest || rec.RegistryID != "local" || !rec.ExtensionsApproved {
		t.Fatalf("discovery lost approved marketplace installation: %+v", rec)
	}
}

func TestInstallerExtensionsRejectsManifestChangedDuringSwap(t *testing.T) {
	ins := NewInstaller(t.TempDir(), nil)
	path, digest := installerArchive(t, installEditorManifest)
	ins.verifyHook = func(dir string, _ godeplugin.Manifest) error {
		changed := strings.Replace(installEditorManifest, `"document:write"`, `"document:write","secrets:read-write"`, 1)
		return os.WriteFile(filepath.Join(dir, ManifestFilename), []byte(changed), 0o600)
	}
	if _, err := ins.InstallFromURL(t.Context(), path, digest, "", []string{"document:read", "document:write"}, nil); err == nil {
		t.Fatal("installed a manifest that no longer matches the approved package")
	}
	if _, err := os.Stat(filepath.Join(ins.baseDir, "demo.editor")); !os.IsNotExist(err) {
		t.Fatalf("unexpected package after failed install: %v", err)
	}
}

func TestInstallerExtensionsRollbackRestoresDiscovery(t *testing.T) {
	base := t.TempDir()
	mgr := NewManager(ManagerOptions{UserPluginsDir: base, AssetCacheDir: t.TempDir()})
	defer mgr.Close()
	ins := NewInstaller(base, mgr)
	previous := strings.NewReplacer(
		"1.0.0", "0.9.0",
		`,"document:write"`, "",
		`"access":"edit"`, `"access":"read"`,
	).Replace(installEditorManifest)
	path, digest := installerArchive(t, previous)
	if _, err := ins.InstallFromURL(t.Context(), path, digest, "", []string{"document:read"}, nil); err != nil {
		t.Fatal(err)
	}
	recordFile := filepath.Join(base, installedFilename)
	before, err := os.ReadFile(recordFile)
	if err != nil {
		t.Fatal(err)
	}
	path, digest = installerArchive(t, installEditorManifest)
	staged := false
	ins.verifyHook = func(dir string, _ godeplugin.Manifest) error {
		if err := os.Remove(filepath.Join(dir, "bin", "editor")); err != nil {
			t.Fatal(err)
		}
		staged = true
		return nil
	}
	if _, err := ins.InstallFromURL(t.Context(), path, digest, "", []string{"document:read", "document:write"}, nil); err == nil {
		t.Fatal("accepted a package with an entry lost after initial verification")
	}
	if !staged {
		t.Fatal("failed before staging a valid extension")
	}
	current, ok := mgr.Instance("demo.editor")
	if !ok || current.Manifest.Version != "0.9.0" {
		t.Fatal("failed swap did not restore the previous version in discovery")
	}
	if got := mgr.EffectivePermissions(current); !slices.Equal(got, []string{"document:read"}) {
		t.Fatalf("rollback changed effective permissions: %v", got)
	}
	after, err := os.ReadFile(recordFile)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("failed swap changed the installation record: %s, %v", after, err)
	}
}

func TestRegistryExtensionUpgradeIgnoresUnconfirmedGrants(t *testing.T) {
	const index = `{"schemaVersion":1,"plugins":[{
		"id":"demo.editor","latest":"2.0.0","versions":[{"version":"2.0.0",
		"permissions":["mcp:register","document:read","document:write","ui:webview","workflow:run"]}]
	}]}`
	dir := t.TempDir()
	path := filepath.Join(dir, "index.json")
	if err := os.WriteFile(path, []byte(index), 0o600); err != nil {
		t.Fatal(err)
	}
	client := NewRegistryClient(dir)
	regs := []config.PluginRegistryConfig{{ID: "local", Enabled: true, URL: path}}
	installed := InstalledManifest{Plugins: []InstalledRecord{{
		ID: "demo.editor", Version: "1.0.0",
		GrantedPermissions: []string{"mcp:register", "document:read", "document:write", "ui:webview"},
	}}}
	for _, tc := range []struct {
		approved bool
		want     []string
	}{
		{false, []string{"document:read", "document:write", "ui:webview", "workflow:run"}},
		{true, []string{"workflow:run"}},
	} {
		installed.Plugins[0].ExtensionsApproved = tc.approved
		entries, errs := client.FetchAll(t.Context(), regs, installed, nil)
		if len(errs) != 0 || len(entries) != 1 || !entries[0].UpdateAvailable {
			t.Fatalf("upgrade missing: %+v, errors: %v", entries, errs)
		}
		if got := entries[0].NewPermissions; !slices.Equal(got, tc.want) {
			t.Errorf("approved=%v: prompted for %v, want %v", tc.approved, got, tc.want)
		}
	}
}
