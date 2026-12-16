package plugins

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	gp "gode/pkg/godeplugin"
)

func TestMarketplaceCapabilityAndPermissionUpgrade(t *testing.T) {
	ctx := t.Context()
	base := t.TempDir()
	m := devManager(t, base)
	ins := NewInstaller(base, m)
	var mf gp.Manifest
	if err := json.Unmarshal([]byte(installEditorManifest), &mf); err != nil {
		t.Fatal(err)
	}
	pkg := func(body string) RegistryVersion {
		var v gp.Manifest
		if err := json.Unmarshal([]byte(body), &v); err != nil {
			t.Fatal(err)
		}
		path, hash := installerArchive(t, body)
		return RegistryVersion{Version: v.Version, ProtocolVersion: 1, Permissions: v.Permissions, CapabilityProfile: v.CapabilityProfile(), Artifacts: map[string]RegistryArtifact{"any": {URL: path, SHA256: hash}}}
	}
	entry := MarketplaceEntry{RegistryID: "local", Plugin: RegistryPlugin{ID: mf.ID}}
	first := pkg(installEditorManifest)
	if _, err := ins.InstallFromRegistry(ctx, entry, first, first.Permissions, "0.7.12", nil); err != nil {
		t.Fatal(err)
	}
	prev, _ := m.Instance(mf.ID)
	body := strings.Replace(installEditorManifest, "1.0.0", "1.0.1", 1)
	body = strings.Replace(body, `"document:write"`, `"document:write","workspace:read"`, 1)
	next := pkg(body)
	if diff := ins.RequiredPermissions(mf.ID, next.Permissions); !slices.Equal(diff, []string{"workspace:read"}) {
		t.Fatal(diff)
	}
	if _, err := ins.InstallFromRegistry(ctx, entry, next, first.Permissions, "0.7.12", nil); err == nil {
		t.Fatal("implicit new grants")
	}
	invalid := pkg(body)
	invalid.CapabilityProfile.Providers[0].ID = "another"
	if _, err := ins.InstallFromRegistry(ctx, entry, invalid, invalid.Permissions, "0.7.12", nil); err == nil {
		t.Fatal("summary mismatch accepted")
	}
	incompatible := pkg(strings.Replace(body, `"kind":"native"`, `"kind":"native","requires":["future.control/7"]`, 1))
	if _, err := ins.InstallFromRegistry(ctx, entry, incompatible, incompatible.Permissions, "0.7.12", nil); !errors.Is(err, ErrDevelopmentCompatibility) {
		t.Fatal(err)
	}
	if got, _ := m.Instance(mf.ID); got != prev || ins.LoadInstalled().Plugins[0].Version != "1.0.0" {
		t.Fatal("failed upgrade replaced original")
	}
	if _, err := ins.InstallFromRegistry(ctx, entry, next, next.Permissions, "0.7.12", nil); err != nil {
		t.Fatal(err)
	}
	if len(ins.RequiredPermissions(mf.ID, next.Permissions)) != 0 {
		t.Fatal("explicit approval was not retained")
	}
	next = pkg(strings.Replace(installEditorManifest, "1.0.0", "1.0.2", 1))
	if _, err := ins.InstallFromRegistry(ctx, entry, next, []string{"document:read", "document:write", "workspace:read"}, "0.7.12", nil); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ins.RequiredPermissions(mf.ID, []string{"workspace:read"}), []string{"workspace:read"}) {
		t.Fatal("permission removed then implicitly regained")
	}
}

func TestDevOverlayRejectsInstallerSwap(t *testing.T) {
	dir, mf := devFixture(t)
	m := devManager(t, t.TempDir())
	publishDev(t, beginDev(t, m, testDevInspect(t, dir), false))
	if err := m.DetachForSwap(mf.ID); !errors.Is(err, ErrEditorInUse) {
		t.Fatal(err)
	}
	if err := NewInstaller(m.UserPluginsDir(), m).Uninstall(mf.ID); !errors.Is(err, ErrEditorInUse) {
		t.Fatal(err)
	}
	if d, _ := m.Diagnostics(mf.ID); d.State != StateRunning {
		t.Fatal("overlay detached")
	}
}
