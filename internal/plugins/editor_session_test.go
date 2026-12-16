package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"gode/examples/plugins/properties"
	gp "gode/pkg/godeplugin"
)

func TestHelperNativeEditor(t *testing.T) {
	if os.Getenv("GODE_TEST_NATIVE_EDITOR") != "1" {
		return
	}
	server := gp.NewServer(os.Stdout, gp.BaseHandler{})
	if server.RegisterEditor("properties", properties.Provider{}) != nil || server.Serve(context.Background(), os.Stdin) != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func testEditorHost(t *testing.T, grants []string) (*Manager, ExtensionRef, *Instance) {
	t.Helper()
	root := t.TempDir()
	_, mf := catalogFixture(t, root, "demo.native", "properties")
	m := NewManager(ManagerOptions{
		UserPluginsDir: t.TempDir(), DevDirs: []string{root}, AssetCacheDir: t.TempDir(),
		HostCapabilities: NativeEditorCapabilities(),
		ExtensionGrants:  func(string, PluginSource, gp.Manifest) ([]string, bool) { return grants, true },
	})
	t.Cleanup(m.Close)
	p, ok := m.Instance(mf.ID)
	if !ok {
		t.Fatalf("missing provider: %+v", m.Registry().Diagnostics())
	}
	p.SetTestCommand(os.Args[0], []string{"-test.run=^TestHelperNativeEditor$"}, []string{"GODE_TEST_NATIVE_EDITOR=1"})
	return m, m.Registry().MatchEditors("a.properties")[0].ExtensionRef, p
}

func TestEditorSessionRoundTrip(t *testing.T) {
	m, ref, _ := testEditorHost(t, []string{"document:read", "document:write"})
	ctx := t.Context()
	src := []byte("\ufeff# note\r\nui.name = alpha\r\nnet.live=true\n")
	s, err := m.OpenEditor(ctx, ref, "/private/credentials/a.properties", src, false)
	if err != nil {
		t.Fatal(err)
	}
	initial := s.State()
	left, err := s.View(ctx, "left")
	if err != nil {
		t.Fatal(err)
	}
	right, err := s.View(ctx, "right")
	if err != nil {
		t.Fatal(err)
	}
	change := gp.EventRequest{ViewID: "left", BaseRevision: left.Revision, ViewVersion: left.ViewVersion, NodeID: "field-0", Type: "change", Payload: json.RawMessage(`{"value":"测试"}`)}
	got, err := s.Event(ctx, change)
	if err != nil || got.Revision != initial.Revision+1 || !got.CanUndo || got.StateID == initial.StateID {
		t.Fatalf("event: %+v %v", got, err)
	}
	change.ViewID = "right"
	if _, err := s.Event(ctx, change); err == nil {
		t.Fatal("accepted stale event")
	}
	want := bytes.Replace(src, []byte("alpha"), []byte("测试"), 1)
	for _, purpose := range []string{"backup", "copy", "save"} {
		var wrote int
		ok, err := s.Write(ctx, purpose, func(b []byte) error {
			wrote++
			if !bytes.Equal(b, want) {
				t.Errorf("%s: %q", purpose, b)
			}
			return nil
		})
		if !ok || err != nil || wrote != 1 {
			t.Fatalf("%s: %v %v, writes %d", purpose, ok, err, wrote)
		}
	}
	if right, err = s.View(ctx, "right"); err != nil || right.Revision != got.Revision {
		t.Fatalf("split: %+v %v", right, err)
	}
	undo := gp.EventRequest{ViewID: "right", BaseRevision: right.Revision, ViewVersion: right.ViewVersion, Type: "undo"}
	if got, err = s.Event(ctx, undo); err != nil || !got.CanRedo || got.StateID != initial.StateID || got.Revision != initial.Revision+2 {
		t.Fatalf("undo: %+v %v", got, err)
	}
	if err = s.Detach(ctx, "right"); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.Write(ctx, "save", func([]byte) error { return os.ErrPermission }); ok || !errors.Is(err, os.ErrPermission) {
		t.Fatalf("failed commit: %v %v", ok, err)
	}
	if ok, err := s.Write(ctx, "save", func(b []byte) error {
		if !bytes.Equal(b, src) {
			t.Errorf("undo did not preserve source")
		}
		return nil
	}); !ok || err != nil {
		t.Fatalf("unfreeze after abort: %v %v", ok, err)
	}
	if err := s.Close(ctx, "clean"); err != nil || s.Alive() {
		t.Fatalf("close: %v", err)
	}
	if _, err := s.View(ctx, "left"); err == nil {
		t.Fatal("read after close")
	}
}

func TestEditorSessionAuthorizationAndRestart(t *testing.T) {
	ctx := t.Context()
	m, ref, p := testEditorHost(t, []string{"document:read"})
	if _, err := m.OpenEditor(ctx, ref, "b.txt", nil, false); err == nil {
		t.Fatal("unmatched filename")
	}
	if state, _ := p.State(); state != StateStopped {
		t.Fatal("started without file match")
	}
	s, err := m.OpenEditor(ctx, ref, "a.properties", []byte("a=one\n"), false)
	if err != nil || !s.ReadOnly() {
		t.Fatalf("read only open: %v", err)
	}
	v, err := s.View(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Event(ctx, gp.EventRequest{ViewID: "one", BaseRevision: v.Revision, ViewVersion: v.ViewVersion, Type: "change", NodeID: "field-0", Payload: json.RawMessage(`{"value":"b"}`)}); err == nil {
		t.Fatal("read only event")
	}
	if _, err := s.Write(ctx, "save", func([]byte) error { t.Fatal("read only save"); return nil }); err == nil {
		t.Fatal("read only prepare")
	}
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.View(ctx, "one"); err == nil || s.Alive() {
		t.Fatal("dead session restarted")
	}
	if state, _ := p.State(); state != StateStopped {
		t.Fatal("stale session launched plugin")
	}
	fresh, err := m.OpenEditor(ctx, ref, "b.properties", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if s.Alive() || !fresh.Alive() {
		t.Fatal("wrong process generation")
	}
	if _, err = s.View(ctx, "one"); err == nil {
		t.Fatal("old session used successor process")
	}
	if err = fresh.Close(ctx, "clean"); err != nil {
		t.Fatal(err)
	}
}

func TestEditorChunkBoundaries(t *testing.T) {
	ctx := t.Context()
	m, ref, _ := testEditorHost(t, []string{"document:read", "document:write"})
	for _, size := range []int{0, gp.MaxChunkBytes, gp.MaxChunkBytes + 1} {
		data := bytes.Repeat([]byte("#"), size)
		s, err := m.OpenEditor(ctx, ref, "a.properties", data, false)
		if err != nil {
			t.Fatal(err)
		}
		ok, err := s.Write(ctx, "copy", func(b []byte) error {
			if !bytes.Equal(b, data) {
				t.Errorf("size %d received %d", size, len(b))
			}
			return nil
		})
		if !ok || err != nil {
			t.Fatalf("size %d: %v", size, err)
		}
		if err = s.Close(ctx, "clean"); err != nil {
			t.Fatal(err)
		}
	}
}

func TestEditorPackageCannotBeSwappedUnderOpenSession(t *testing.T) {
	m, ref, _ := testEditorHost(t, []string{gp.PermissionDocumentRead, gp.PermissionDocumentWrite})
	s, err := m.OpenEditor(t.Context(), ref, "a.properties", []byte("a=1"), false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close(context.Background(), "discard") })
	dir := m.UserPluginsDir()
	ins := NewInstaller(dir, m)
	other := NewInstaller(dir, nil)
	for _, it := range []*Installer{ins, other} {
		if err := it.Uninstall(ref.PluginID); !errors.Is(err, ErrEditorInUse) {
			t.Fatalf("removed package with active editor: %v", err)
		}
	}
	if !s.Alive() {
		t.Fatal("failed uninstall still retired instance")
	}
	if err := s.Close(t.Context(), "clean"); err != nil {
		t.Fatal(err)
	}
	release, err := reserveEditorPackage(dir, ref.PluginID, true)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := m.OpenEditor(t.Context(), ref, "a.properties", nil, false); !errors.Is(err, ErrEditorInUse) {
		t.Fatal("session acquired during swap")
	}
	release()
	if err := ins.Uninstall(ref.PluginID); err != nil {
		t.Fatal(err)
	}
}

func TestEditorLeaseReleasedOnManagerShutdown(t *testing.T) {
	m, ref, _ := testEditorHost(t, []string{gp.PermissionDocumentRead, gp.PermissionDocumentWrite})
	s, err := m.OpenEditor(t.Context(), ref, "a.properties", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	m.Close()
	if s.Alive() {
		t.Fatal("session survived shutdown")
	}
	release, err := reserveEditorPackage(m.UserPluginsDir(), ref.PluginID, true)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err = s.Close(t.Context(), "disable"); err != nil {
		t.Fatal(err)
	}
}

func TestEditorQueuedFrameHonorsDeadline(t *testing.T) {
	m, ref, p := testEditorHost(t, []string{gp.PermissionDocumentRead})
	s, err := m.OpenEditor(t.Context(), ref, "a.properties", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background(), "clean")
	p.writer <- struct{}{}
	defer func() { <-p.writer }()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := s.View(ctx, "queued"); done <- err }()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("unexpected error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blocked behind a different frame past deadline")
	}
}
