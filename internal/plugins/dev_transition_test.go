package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"gode/examples/plugins/properties"
	gp "gode/pkg/godeplugin"
)

func TestDevelopmentPeer(t *testing.T) {
	if os.Getenv("GODE_DEV_SESSION") != "1" {
		return
	}
	var mode string
	if n := len(os.Args); n >= 2 && os.Args[n-2] == "--" {
		mode = os.Args[n-1]
	}
	if os.Getenv("TEST_SECRET_FOR_PLUGIN") != "" || os.Getenv("HOME") == "" || os.Getenv("GODE_DEV_EXPECT_CLEAN") != "" {
		os.Exit(4)
	}
	if mode == "bad" {
		os.Exit(8)
	}
	if mode == "missing" {
		mode = "no-capability"
	}
	if mode == "hang" {
		select {}
	}
	s := gp.NewServer(os.Stdout, gp.BaseHandler{})
	if mode != "no-capability" {
		if s.RegisterEditor("properties", properties.Provider{}) != nil {
			os.Exit(2)
		}
	}
	if err := s.Serve(context.Background(), os.Stdin); err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}

func devFixture(t *testing.T) (string, gp.Manifest) {
	t.Helper()
	root := t.TempDir()
	dir, mf := catalogFixture(t, root, "demo.hotreload", "properties")
	mf.Contributes.Panels = nil
	mf.Contributes.Menus = nil
	mf.Contributes.Commands = nil
	mf.Contributes.Subscriptions = nil
	mf.Contributes.Editors[0].Renderers = append(mf.Contributes.Editors[0].Renderers, gp.RendererSpec{Kind: "webview", Entry: "ui/index.html"})
	mf.Permissions = append(mf.Permissions, gp.PermissionWebView)
	source, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	exe := "peer"
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	if err = os.Link(source, filepath.Join(dir, exe)); err != nil {
		contents, err := os.ReadFile(source)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, exe), contents, 0700); err != nil {
			t.Fatal(err)
		}
	}
	mf.Runtime.Entry = map[string]string{"any": exe}
	mf.Runtime.Args = []string{"-test.run=^TestDevelopmentPeer$", "--", "ok"}
	putCatalogManifest(t, dir, mf)
	return dir, mf
}
func devManager(t *testing.T, dir string) *Manager {
	t.Helper()
	m := NewManager(ManagerOptions{UserPluginsDir: dir, AssetCacheDir: t.TempDir(), HostCapabilities: DesktopCapabilities(true)})
	t.Cleanup(m.Close)
	return m
}
func beginDev(t *testing.T, m *Manager, b *DevelopmentBuild, debug bool) *DevelopmentChange {
	t.Helper()
	tx, err := m.PrepareDevelopment(t.Context(), b, b.Approve(debug))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tx.Abort)
	return tx
}
func publishDev(t *testing.T, tx *DevelopmentChange) {
	t.Helper()
	if err := tx.Seal(); err != nil {
		t.Fatal(err)
	}
	if err := tx.Probe(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := tx.Finish(); err != nil {
		t.Fatal(err)
	}
}
func TestDevelopmentApprovalShadowAndRollback(t *testing.T) {
	t.Setenv("TEST_SECRET_FOR_PLUGIN", "must-not-inherit")
	dir, mf := devFixture(t)
	installed := t.TempDir()
	catalogFixture(t, installed, mf.ID, "properties")
	m := devManager(t, installed)
	other := devManager(t, installed)
	original, _ := m.Instance(mf.ID)
	b := testDevInspect(t, dir)
	if _, err := m.PrepareDevelopment(t.Context(), b, DeveloperGrant{}); err == nil {
		t.Fatal("missing grant")
	}
	tx := beginDev(t, m, b, true)
	if visible, _ := m.Instance(mf.ID); visible != original {
		t.Fatal("published before ready")
	}
	publishDev(t, tx)
	d, _ := m.Diagnostics(mf.ID)
	otherD, _ := other.Diagnostics(mf.ID)
	if d.Source != SourceDev || d.DebugPID == 0 || otherD.Source != SourceInstalled || otherD.DebugPID != 0 {
		t.Fatal(d, otherD)
	}
	m.Reload()
	active, _ := m.Instance(mf.ID)
	if active.Source != SourceDev {
		t.Fatal("rescan lost overlay")
	}
	oldGen := d.Generation
	for _, variant := range []string{"bad", "missing"} {
		mf.Runtime.Args[2] = variant
		putCatalogManifest(t, dir, mf)
		x := testDevInspect(t, dir)
		if _, err := m.PrepareDevelopment(t.Context(), x, x.Approve(false)); err == nil {
			t.Fatal("bad startup accepted")
		}
		if now, _ := m.Instance(mf.ID); now != active {
			t.Fatal("failed preflight retired original")
		}
	}
	mf.Runtime.Args[2] = "new"
	putCatalogManifest(t, dir, mf)
	tx = beginDev(t, m, testDevInspect(t, dir), false)
	if err := tx.Seal(); err != nil {
		t.Fatal(err)
	}
	replacement := tx.candidate.instance
	if visible, _ := m.Instance(mf.ID); visible != active {
		t.Fatal("unprobed instance became callable by public actions")
	}
	replacement.Stop()
	if tx.Probe(t.Context()) == nil {
		t.Fatal("exit missed")
	}
	tx.Abort()
	if now, _ := m.Diagnostics(mf.ID); now.Generation != oldGen || now.State != StateRunning {
		t.Fatal("old process not restored", now)
	}
	if err := m.EndDevelopment(mf.ID); err != nil {
		t.Fatal(err)
	}
	after, _ := m.Diagnostics(mf.ID)
	if after.Source != SourceInstalled || after.DebugPID != 0 {
		t.Fatal(after)
	}
}

func TestDevelopmentMigratesDirtyAndRejectsPartial(t *testing.T) {
	dir, mf := devFixture(t)
	m := devManager(t, t.TempDir())
	b := testDevInspect(t, dir)
	publishDev(t, beginDev(t, m, b, false))
	ref := m.Registry().Editors.Entries()[0].ExtensionRef
	old, err := m.OpenEditor(t.Context(), ref, "one.properties", []byte("color=red\n"), false)
	if err != nil {
		t.Fatal(err)
	}
	ro, err := m.OpenEditor(t.Context(), ref, "two.properties", []byte("readonly=true\n"), true)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []*EditorSession{old, ro} {
		for _, v := range []string{"main", "split"} {
			if _, err = s.View(t.Context(), v); err != nil {
				t.Fatal(err)
			}
		}
	}
	ev := gp.EventRequest{ViewID: "main", ViewVersion: 1, Type: "change", NodeID: "field-0", Payload: json.RawMessage(`{"value":"green"}`)}
	if _, err = old.Event(t.Context(), ev); err != nil {
		t.Fatal(err)
	}
	dirty := []byte("color=green\n")
	mf.Runtime.Args[2] = "v2"
	putCatalogManifest(t, dir, mf)
	build := testDevInspect(t, dir)
	tx := beginDev(t, m, build, false)
	if _, err := tx.Restore(t.Context(), old, MigrationSource{Dirty: true, Data: []byte("older\n")}); err == nil {
		t.Fatal("accepted stale recovery")
	}
	tx.Abort()
	if !old.Alive() {
		t.Fatal("lost old model")
	}
	tx = beginDev(t, m, build, false)
	change, err := tx.Restore(t.Context(), old, MigrationSource{Dirty: true, Data: dirty})
	if err != nil {
		t.Fatal(err)
	}
	if tx.Seal() == nil {
		t.Fatal("published subset of files")
	}
	if !old.Alive() {
		t.Fatal("old model was retired before commit")
	}
	tx.AbortAsync()
	if old.frozen.Load() {
		t.Fatal("UI rollback left the previous writer frozen")
	}
	if change.Session.Alive() {
		t.Fatal("aborted candidate still available")
	}
	tx = beginDev(t, m, build, false)
	change, err = tx.Restore(t.Context(), old, MigrationSource{Dirty: true, Data: dirty})
	if err != nil {
		t.Fatal(err)
	}
	read, err := tx.Restore(t.Context(), ro, MigrationSource{Data: []byte("readonly=true\n")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = old.Write(t.Context(), "save", func([]byte) error { t.Fatal("old writer ran"); return nil }); err == nil {
		t.Fatal("old writer not paused")
	}
	if _, err = change.Session.Write(t.Context(), "save", func([]byte) error { t.Fatal("staged writer ran"); return nil }); err == nil {
		t.Fatal("staged writer received authority")
	}
	publishDev(t, tx)
	if old.Alive() || ro.Alive() || !read.Session.ReadOnly() || !change.Dirty || len(change.Views) != 2 || !change.Session.Alive() {
		t.Fatal("wrong swap")
	}
	ok, err := change.Session.Write(t.Context(), "save", func(got []byte) error {
		if !bytes.Equal(got, dirty) {
			return errors.New("lost dirty state")
		}
		return nil
	})
	if !ok || err != nil {
		t.Fatal(err)
	}
	if !errors.Is(m.EndDevelopment(mf.ID), ErrEditorInUse) {
		t.Fatal("development stopped with live files")
	}
	if _, err := m.OpenEditor(t.Context(), ref, "a.properties", nil, false); err == nil {
		t.Fatal("old provider remained usable")
	}
	if !strings.Contains(change.Session.Ref().QualifiedID(), mf.ID) {
		t.Fatal("lost identity")
	}
	if !slices.Contains(change.Session.caps, gp.CapabilityEditor) {
		t.Fatal("lost negotiation")
	}
}

func TestDevelopmentReplayInTemporaryWorkspace(t *testing.T) {
	dir, _ := devFixture(t)
	data := []byte("key=original\n")
	if err := os.WriteFile(filepath.Join(dir, "sample.properties"), data, 0600); err != nil {
		t.Fatal(err)
	}
	spec := `{"cases":[{"providerId":"properties","sample":"sample.properties","event":{"type":"change","nodeId":"field-0","payload":{"value":"verified"}}}]}`
	if err := os.WriteFile(filepath.Join(dir, "gode-plugin.test.json"), []byte(spec), 0600); err != nil {
		t.Fatal(err)
	}
	b := testDevInspect(t, dir)
	if _, err := ReplayDevelopment(t.Context(), b, DeveloperGrant{}); err == nil {
		t.Fatal("unapproved test started")
	}
	result, err := ReplayDevelopment(t.Context(), b, b.Approve(false))
	if err != nil || len(result.Cases) != 1 {
		t.Fatal(err, result)
	}
	for _, name := range []string{"timeout", "duplicate", "write-failure", "external-change", "process-exit", "lost-save-ack", "recover"} {
		if !slices.Contains(result.Cases[0].Checks, name) {
			t.Fatal("missing scenario", name, result)
		}
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "sample.properties")); !bytes.Equal(got, data) {
		t.Fatal("fixture was modified")
	}
	if err = os.WriteFile(filepath.Join(dir, "gode-plugin.test.json"), []byte(strings.Replace(spec, "sample.properties", "../sample.properties", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = ReplayDevelopment(t.Context(), b, b.Approve(false)); err == nil {
		t.Fatal("fixture path escaped")
	}
}

func TestDevelopmentOnlyUsesPrivateStorageAndNeverPublishesStderr(t *testing.T) {
	dir, mf := devFixture(t)
	mf.Permissions = append(mf.Permissions, gp.PermissionStorage)
	putCatalogManifest(t, dir, mf)
	m := devManager(t, t.TempDir())
	publishDev(t, beginDev(t, m, testDevInspect(t, dir), false))
	inst, _ := m.Instance(mf.ID)
	inst.appendLog("local /Users/example token=secret-123")
	if strings.Contains(strings.Join(inst.Logs(), ""), "secret-123") {
		t.Fatal("developer logged raw stderr")
	}
	if got := developmentEnvironment([]string{"HOME=/outside", "GODE_DEBUG_ATTACH=1", "MY_TOKEN=s", "PATH=/bin"}, inst.privateHome, false); slices.Contains(got, "HOME=/outside") || slices.Contains(got, "GODE_DEBUG_ATTACH=1") || slices.Contains(got, "MY_TOKEN=s") {
		t.Fatal("developer inherited sensitive environment")
	}
}

func TestDevelopmentPublishPreservesUnrelatedRemoval(t *testing.T) {
	dir, _ := devFixture(t)
	base := t.TempDir()
	writeFakePluginManifest(t, base, "other.removed")
	m := devManager(t, base)
	tx := beginDev(t, m, testDevInspect(t, dir), false)
	if err := m.DetachForSwap("other.removed"); err != nil {
		t.Fatal(err)
	}
	prior := m.CatalogVersion()
	publishDev(t, tx)
	if _, ok := m.Instance("other.removed"); ok || m.CatalogVersion() <= prior {
		t.Fatal("publish resurrected unrelated entry or reused version")
	}
}
