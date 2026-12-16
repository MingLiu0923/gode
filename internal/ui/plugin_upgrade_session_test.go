package ui

import (
	"os"
	"strings"
	"testing"

	"gode/internal/plugins"
)

func TestMarketplaceUpgradeFailureRetainsCleanDocument(t *testing.T) {
	h, _ := installedCanvas(t, false)
	h.chooseFileEditor(h.path, "gode.canvas/canvas", false, "")
	tab := h.tabs[h.path]
	h.wait(t, func() bool { return !tab.surface.busy })
	s := tab.surface.session
	if !s.Alive() || tab.modified() {
		t.Fatal("expected clean active editor")
	}
	rec := h.plugins.installer.LoadInstalled().Plugins[0]
	v := plugins.RegistryVersion{Version: "0.1.1", ProtocolVersion: 1, Permissions: rec.GrantedPermissions, Artifacts: map[string]plugins.RegistryArtifact{"any": {URL: os.Getenv("GODE_TEST_CANVAS_PLUGIN"), SHA256: strings.Repeat("0", 64)}}}
	entry := plugins.MarketplaceEntry{RegistryID: "test", Plugin: plugins.RegistryPlugin{ID: rec.ID}, LatestVersion: &v, Installed: true, UpdateAvailable: true}
	h.requestInstallMarketplaceEntry(entry, true)
	h.wait(t, func() bool { return !h.plugins.market.Installing })
	if !strings.Contains(h.plugins.market.InstallErr, "SHA-256") || h.plugins.installer.LoadInstalled().Plugins[0].Version != rec.Version {
		t.Fatal("expected rejection before replacement", h.plugins.market.InstallErr)
	}
	if !s.Alive() || tab.surface == nil {
		t.Fatal("lost editor on a rejected download")
	}
}

func TestMarketplaceUpgradeBlockedByOtherWindowReturnsEditor(t *testing.T) {
	h, data := installedCanvas(t, false)
	h.chooseFileEditor(h.path, "gode.canvas/canvas", false, "")
	tab := h.tabs[h.path]
	h.wait(t, func() bool { return !tab.surface.busy })
	base := h.plugins.mgr.UserPluginsDir()
	other := plugins.NewManager(plugins.ManagerOptions{UserPluginsDir: base, AssetCacheDir: t.TempDir(), HostCapabilities: plugins.DesktopCapabilities(false)})
	defer other.Close()
	ref := other.Registry().MatchEditors(h.path)[0]
	s, err := other.OpenEditor(t.Context(), ref.ExtensionRef, h.path, data, true)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(t.Context(), "clean")
	rec := h.plugins.installer.LoadInstalled().Plugins[0]
	ver := plugins.RegistryVersion{Version: rec.Version, ProtocolVersion: 1, Permissions: rec.GrantedPermissions, Artifacts: map[string]plugins.RegistryArtifact{"any": {URL: os.Getenv("GODE_TEST_CANVAS_PLUGIN"), SHA256: rec.SHA256}}}
	h.installMarketplaceEntryAsync(plugins.MarketplaceEntry{RegistryID: "local", Plugin: plugins.RegistryPlugin{ID: rec.ID}}, ver)
	h.wait(t, func() bool { return !h.plugins.market.Installing })
	if h.plugins.market.InstallErr == "" || tab.surface == nil {
		t.Fatal("upgrade should fail and keep the clean document")
	}
	h.wait(t, func() bool { return tab.surface == nil || !tab.surface.busy })
	if tab.surface == nil || !tab.surface.session.Alive() || !s.Alive() {
		t.Fatal("rollback failed to retain both windows")
	}
}
