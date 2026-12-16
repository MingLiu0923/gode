package plugins

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"gode/internal/buildinfo"
	gp "gode/pkg/godeplugin"
)

// Use the real host version for the public examples, including rediscovery
// after installation. Tests simulating older hosts keep their own versions.
type distributionConfig struct{ stubConfigProvider }

func (*distributionConfig) GodeVersion() string { return buildinfo.DefaultVersion }

// The caller supplies trusted local builds. The test never downloads an
// archive or changes the real user's installation or enablement settings.
func TestPlatformDistributionLifecycle(t *testing.T) {
	for _, input := range []struct{ kind, archive, previous, development string }{
		{"form", "GODE_TEST_PROPERTIES_ZIP", "GODE_TEST_PROPERTIES_PREVIOUS", "GODE_TEST_PROPERTIES_DEV"},
		{"grid", "GODE_TEST_GRID_PLUGIN", "GODE_TEST_GRID_PREVIOUS", "GODE_TEST_SPREADSHEET_DEV"},
		{"canvas", "GODE_TEST_CANVAS_PLUGIN", "GODE_TEST_CANVAS_PREVIOUS", "GODE_TEST_CANVAS_DEV"},
	} {
		t.Run(input.kind, func(t *testing.T) {
			archive := os.Getenv(input.archive)
			build := os.Getenv(input.development)
			if archive == "" || build == "" {
				t.Skip("requires " + input.archive + " and " + input.development)
			}
			b := testDevInspect(t, build)
			tests, err := b.Samples()
			if err != nil || len(tests.Cases) == 0 {
				t.Fatal("no example data", err)
			}
			sample := tests.Cases[0]
			data, err := b.ReadSample(sample)
			if err != nil {
				t.Fatal(err)
			}
			mf, version := readDistribution(t, archive)
			id := mf.ID
			if id != b.Report.ID || version.Version != b.Report.Version {
				t.Fatal("mismatched development build")
			}
			prior := os.Getenv(input.previous)
			if prior == "" {
				// Clean CI checkouts have no local release history. Exercise a
				// registry upgrade from a relabelled copy, never publish it.
				prior = distributionBaseline(t, archive)
			}
			prev, oldVersion := readDistribution(t, prior)
			if prev.ID != id || CompareSemver(prev.Version, mf.Version) >= 0 {
				t.Fatal("invalid baseline", prev.ID, prev.Version)
			}
			cfg := &distributionConfig{}
			cfg.enabled = make(map[string]bool)
			m := NewManager(ManagerOptions{UserPluginsDir: t.TempDir(), AssetCacheDir: t.TempDir(), HostCapabilities: DesktopCapabilities(true), ConfigProvider: cfg})
			defer m.Close()
			ins := NewInstaller(m.UserPluginsDir(), m)
			entry := MarketplaceEntry{RegistryID: "local", Plugin: RegistryPlugin{ID: id}}
			install := func(v RegistryVersion) error {
				_, err := ins.InstallFromRegistry(t.Context(), entry, v, v.Permissions, cfg.GodeVersion(), nil)
				return err
			}
			if m.PluginCount() != 0 || len(ins.LoadInstalled().Plugins) != 0 {
				t.Fatal("non-empty initial installation")
			}
			if err := install(oldVersion); err != nil {
				t.Fatal(err)
			}
			open := func() *EditorSession {
				t.Helper()
				match, ok := m.Registry().Editors.Lookup(id, sample.ProviderID)
				if !ok {
					t.Fatal("missing editor", sample.ProviderID)
				}
				s, err := m.OpenEditor(t.Context(), match.ExtensionRef, sample.Sample, data, false)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := s.View(t.Context(), "main"); err != nil {
					t.Fatal(err)
				}
				return s
			}
			active := open()
			if err := install(version); !errors.Is(err, ErrEditorInUse) || !active.Alive() {
				t.Fatal("upgrade displaced a live document", err)
			}
			if err := active.Close(t.Context(), "clean"); err != nil {
				t.Fatal(err)
			}
			if err := install(version); err != nil {
				t.Fatal(err)
			}
			got := ins.LoadInstalled().Plugins
			if len(got) != 1 || got[0].ID != id || got[0].Version != version.Version || !slices.Equal(got[0].GrantedPermissions, version.Permissions) || !got[0].ExtensionsApproved {
				t.Fatal("invalid upgrade record", got)
			}
			if state, _ := m.Diagnostics(id); state.State != StateStopped || !state.Trusted {
				t.Fatal("unexpected eager activation", state)
			}
			for _, fixture := range tests.Cases {
				sample = fixture
				data, err = b.ReadSample(fixture)
				if err != nil {
					t.Fatal(err)
				}
				s := open()
				if err := s.Close(t.Context(), "clean"); err != nil {
					t.Fatal(err)
				}
			}
			setEnabled := func(enabled bool) {
				cfg.mu.Lock()
				cfg.enabled[id] = enabled
				cfg.mu.Unlock()
			}
			ref, _ := m.Registry().Editors.Lookup(id, sample.ProviderID)
			setEnabled(false)
			if err := m.StopPlugin(id); err != nil {
				t.Fatal(err)
			}
			if len(m.Registry().MatchEditors(sample.Sample)) != 0 {
				t.Fatal("disabled editor still matches")
			}
			if _, err = m.ActivateProvider(t.Context(), ref.ExtensionRef, false); err == nil {
				t.Fatal("disabled plugin started")
			}
			setEnabled(true)
			if err := open().Close(t.Context(), "clean"); err != nil {
				t.Fatal(err)
			}
			if err := ins.Uninstall(id); err != nil {
				t.Fatal(err)
			}
			if m.PluginCount() != 0 || len(ins.LoadInstalled().Plugins) != 0 {
				t.Fatal("stale provider or record")
			}
			if _, err := os.Stat(filepath.Join(m.UserPluginsDir(), id)); !os.IsNotExist(err) {
				t.Fatal("installed directory still present")
			}
			t.Logf("%s %s -> %s, %d samples, disable, enable, uninstall", id, prev.Version, mf.Version, len(tests.Cases))
		})
	}
}

func distributionRoot(t *testing.T, path string) string {
	t.Helper()
	dest := t.TempDir()
	if err := extractArchiveSafe(path, dest); err != nil {
		t.Fatal(err)
	}
	root, err := locateManifestRoot(dest)
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func readDistribution(t *testing.T, path string) (gp.Manifest, RegistryVersion) {
	t.Helper()
	mf, err := LoadManifest(distributionRoot(t, path))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return mf, RegistryVersion{
		Version:           mf.Version,
		MinGodeVersion:    mf.Engines.Gode,
		ProtocolVersion:   mf.Engines.Protocol,
		Permissions:       mf.Permissions,
		CapabilityProfile: mf.CapabilityProfile(),
		Artifacts:         map[string]RegistryArtifact{PlatformKey("", ""): {URL: path, SHA256: digest(raw)}},
	}
}

func distributionBaseline(t *testing.T, path string) string {
	t.Helper()
	root := distributionRoot(t, path)
	files := map[string][]byte{}
	err := filepath.WalkDir(root, func(name string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, name)
		if err != nil {
			return err
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = raw
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var mf map[string]any
	if err := json.Unmarshal(files[ManifestFilename], &mf); err != nil {
		t.Fatal(err)
	}
	mf["version"] = "0.0.0"
	files[ManifestFilename], err = json.Marshal(mf)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := buildTestZip(t, files)
	out := filepath.Join(t.TempDir(), "baseline.zip")
	if err := os.WriteFile(out, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return out
}
