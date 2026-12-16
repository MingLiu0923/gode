package plugins

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"

	gp "gode/pkg/godeplugin"
)

func TestInstalledGenerationRevokedAcrossWindows(t *testing.T) {
	dir, b := sampleDevelopment(t, "GODE_TEST_PROPERTIES_DEV")
	base := t.TempDir()
	first := devManager(t, base)
	ins := NewInstaller(base, first)
	mf := b.Manifest()
	publish := func() {
		raw, _ := json.Marshal(mf)
		exe := mf.Runtime.Entry["any"]
		bytes, err := os.ReadFile(filepath.Join(dir, exe))
		if err != nil {
			t.Fatal(err)
		}
		archive, hash := buildTestZip(t, map[string][]byte{ManifestFilename: raw, exe: bytes})
		name := filepath.Join(t.TempDir(), "local.zip")
		if err := os.WriteFile(name, archive, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err = ins.InstallFromURL(t.Context(), name, hash, "", mf.Permissions, nil); err != nil {
			t.Fatal(err)
		}
	}
	publish()
	second := devManager(t, base)
	next := second.Registry().MatchEditors("app.properties")[0].ExtensionRef
	mf.Version = "0.2.0"
	mf.Permissions = []string{"document:read"}
	mf.Contributes.Editors[0].Access = "read"
	publish()
	current := first.Registry().MatchEditors("app.properties")[0].ExtensionRef
	now, _, _ := first.EditorAccess(current, "app.properties", false)
	other := second.Registry().MatchEditors("app.properties")[0]
	mode, _, err := second.EditorAccess(other.ExtensionRef, "app.properties", false)
	if err != nil || now != "read" || mode != "read" || other.Generation == next.Generation {
		t.Fatalf("stale editor grant after upgrade: first=%q second=%q generation=%d err=%v", now, mode, other.Generation, err)
	}
	if _, err := second.OpenEditor(t.Context(), next, "app.properties", []byte("demo=hello\n"), false); err == nil {
		t.Fatal("accepted handle from previous generation")
	}
	if err := ins.Uninstall(mf.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := second.Instance(mf.ID); ok {
		t.Fatal("removed installation still visible in another window")
	}
}

func TestInstallationLeaseAcrossProcesses(t *testing.T) {
	const child = "GODE_TEST_INSTALLATION_LEASE_CHILD"
	if dir := os.Getenv(child); dir != "" {
		_, release, err := NewInstaller(dir, nil).beginChange(t.Context(), "demo.editor", nil)
		if release != nil {
			release()
		}
		if !errors.Is(err, ErrEditorInUse) {
			t.Fatalf("expected active package lease, got %v", err)
		}
		return
	}
	base := t.TempDir()
	m := devManager(t, base)
	ins := NewInstaller(base, m)
	archive, sum := installerArchive(t, installEditorManifest)
	if _, err := ins.InstallFromURL(t.Context(), archive, sum, "", []string{"document:read", "document:write"}, nil); err != nil {
		t.Fatal(err)
	}
	release, err := m.pinInstallation(m.snapshot().plugins["demo.editor"])
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestInstallationLeaseAcrossProcesses$")
	cmd.Env = append(os.Environ(), child+"="+base)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if len(ins.LoadInstalled().Plugins) != 1 {
		t.Fatal("a different process uninstalled an active package")
	}
	release()
	if err := ins.Uninstall("demo.editor"); err != nil {
		t.Fatal(err)
	}
}
func TestInstalledRecordsSerializedAcrossWindows(t *testing.T) {
	dir := t.TempDir()
	const n = 8
	errs := make(chan error, n)
	barrier := new(sync.WaitGroup)
	barrier.Add(n)
	for i := 0; i < n; i++ {
		mgr := devManager(t, dir)
		ins := NewInstaller(dir, mgr)
		var mf gp.Manifest
		if err := json.Unmarshal([]byte(installEditorManifest), &mf); err != nil {
			t.Fatal(err)
		}
		mf.ID = fmt.Sprintf("review.item%d", i)
		body, _ := json.Marshal(mf)
		archive, sum := installerArchive(t, string(body))
		ins.verifyHook = func(string, gp.Manifest) error { barrier.Done(); barrier.Wait(); return nil }
		go func() {
			_, err := ins.InstallFromURL(t.Context(), archive, sum, "", mf.Permissions, nil)
			errs <- err
		}()
	}
	for range n {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	stored := len(NewInstaller(dir, nil).LoadInstalled().Plugins)
	mgr := devManager(t, dir)
	trusted := 0
	for _, p := range mgr.List() {
		if p.Trusted {
			trusted++
		}
	}
	if stored != n || trusted != n {
		t.Fatalf("all %d successful, discovered %d, %d records on disk, %d trusted after fresh start", n, mgr.PluginCount(), stored, trusted)
	}
}

func TestInstallationRefusesStaleDownloadAfterPermissionsChanged(t *testing.T) {
	dir := t.TempDir()
	first, second := devManager(t, dir), devManager(t, dir)
	a, b := NewInstaller(dir, first), NewInstaller(dir, second)
	publish := func(ins *Installer, version string, write bool) error {
		var mf gp.Manifest
		if err := json.Unmarshal([]byte(installEditorManifest), &mf); err != nil {
			return err
		}
		mf.Version = version
		if !write {
			mf.Permissions = []string{"document:read"}
			mf.Contributes.Editors[0].Access = "read"
		}
		raw, err := json.Marshal(mf)
		if err != nil {
			return err
		}
		name, hash := installerArchive(t, string(raw))
		_, err = ins.InstallFromURL(t.Context(), name, hash, "", mf.Permissions, nil)
		return err
	}
	if err := publish(a, "1.0.0", true); err != nil {
		t.Fatal(err)
	}
	// Another window revokes writing after verification but before the
	// delayed update gets its directory transaction.
	a.verifyHook = func(string, gp.Manifest) error { return publish(b, "1.2.0", false) }
	if err := publish(a, "1.1.0", true); !errors.Is(err, ErrInstallationChanged) {
		t.Error("a stale download was not rejected", err)
	}
	records := a.LoadInstalled().Plugins
	if len(records) != 1 || records[0].Version != "1.2.0" || len(records[0].GrantedPermissions) != 1 {
		t.Fatalf("late install changed permissions: %+v", records)
	}
}
