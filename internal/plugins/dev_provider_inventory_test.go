package plugins

import (
	"encoding/json"
	"errors"
	"testing"

	gp "gode/pkg/godeplugin"
)

func TestMarketplaceLegacyCommandWithFutureEditor(t *testing.T) {
	var mf gp.Manifest
	if err := json.Unmarshal([]byte(installEditorManifest), &mf); err != nil {
		t.Fatal(err)
	}
	mf.Contributes.Commands = []gp.CommandContribution{{ID: "export", Title: "Export"}}
	mf.Contributes.Editors[0].Renderers[0].Requires = []string{"ui.grid/2"}
	if err := ValidateManifest(mf); err != nil {
		t.Fatal(err)
	}
	m := devManager(t, t.TempDir())
	summary := mf.CapabilityProfile()
	v := RegistryVersion{Version: mf.Version, ProtocolVersion: 1, CapabilityProfile: summary, Artifacts: map[string]RegistryArtifact{"any": {URL: "file:///fixture.zip"}}}
	if m.Compatibility(v) != "legacy" {
		t.Fatal("the missing editor disabled a separate v1 command")
	}
}
func TestDevelopmentRejectsMissingProviderWithoutOpenSessions(t *testing.T) {
	dir, mf := devFixture(t)
	m := devManager(t, t.TempDir())
	publishDev(t, beginDev(t, m, testDevInspect(t, dir), false))
	orig, _ := m.Instance(mf.ID)
	mf.Contributes.Editors[0].ID = "other"
	putCatalogManifest(t, dir, mf)
	b := testDevInspect(t, dir)
	tx, err := m.PrepareDevelopment(t.Context(), b, b.Approve(false))
	if tx != nil {
		tx.Abort()
	}
	if !errors.Is(err, ErrDevelopmentCompatibility) {
		t.Fatalf("invalid provider passed preflight: %v", err)
	}
	cur, _ := m.Instance(mf.ID)
	if cur != orig {
		t.Fatal("discarded the original process")
	}
	ref := m.Registry().MatchEditors("demo.properties")[0].ExtensionRef
	session, err := m.OpenEditor(t.Context(), ref, "demo.properties", []byte("x=123\n"), false)
	if err != nil {
		t.Fatal("old registration is no longer usable", err)
	}
	defer session.Close(t.Context(), "clean")
}
