package plugins

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	gp "gode/pkg/godeplugin"
)

func (p *surfacePeer) SubscriptionsChanged(_ context.Context, v gp.Subscriptions) {
	b, _ := json.Marshal(v)
	_ = os.WriteFile("subscriptions.json", b, 0600)
}

func (p *surfacePeer) WorkspaceEvent(_ context.Context, e gp.WorkspaceEvent) {
	b, _ := json.Marshal(e)
	_ = os.WriteFile(e.Topic+".json", b, 0600)
	if e.Topic == "document.saved" {
		_ = p.server.Invalidate(gp.Invalidation{SessionID: e.ScopeID, ViewID: "left", Revision: 0, Refresh: "view"})
	}
}

func waitSurfaceFile[T any](t *testing.T, s *EditorSession, name string, want func(T) bool) T {
	t.Helper()
	var v T
	for end := time.Now().Add(4 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		b, err := os.ReadFile(filepath.Join(s.owner.dir, name+".json"))
		if err == nil && json.Unmarshal(b, &v) == nil && want(v) {
			return v
		}
	}
	t.Fatalf("%s did not arrive: %+v", name, v)
	return v
}

func TestSurfaceEventsAndInvalidations(t *testing.T) {
	ctx := t.Context()
	seen := make(chan *EditorSession, 8)
	root := t.TempDir()
	m, p, f := surfaceHost(t, true, []string{root}, nil, func(o *ManagerOptions) { o.OnInvalidate = func(s *EditorSession, _ gp.Invalidation) { seen <- s } })
	m.NotifyTheme(true)
	inst, _ := m.Instance(p.PluginID)
	if st, _ := inst.State(); st != StateStopped {
		t.Fatal("events started provider")
	}
	panel := openSurfacePanel(t, m, p)
	check := func(n int) gp.Subscriptions {
		return waitSurfaceFile(t, panel, "subscriptions", func(v gp.Subscriptions) bool { return len(v.Subscriptions) == n })
	}
	check(2)
	s, err := m.OpenEditor(ctx, f, "secret.drawing", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.View(ctx, "left"); err != nil {
		t.Fatal(err)
	}
	set := check(3)
	if b, _ := json.Marshal(set); strings.Contains(string(b), root) {
		t.Fatal("path in subscriptions")
	}
	for range 20 {
		m.NotifyTheme(true)
	}
	m.NotifyFilesChanged()
	s.documentEvent("document.saved", "self", 0)
	for _, topic := range []string{"theme.changed", "workspace.filesChanged", "document.saved"} {
		e := waitSurfaceFile(t, s, topic, func(e gp.WorkspaceEvent) bool { return e.Seq > 0 })
		if e.Topic != topic || strings.Contains(string(e.Payload), "secret") || strings.Contains(string(e.Payload), root) {
			t.Fatal(e)
		}
		if topic == "document.saved" && (!strings.Contains(string(e.Payload), s.documentID) || e.ScopeID != s.id) {
			t.Fatal(e)
		}
	}
	select {
	case got := <-seen:
		if got != s {
			t.Fatal("foreign refresh")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no invalidate")
	}
	for _, req := range []gp.Invalidation{
		{SessionID: s.id, Revision: 5, Refresh: "view"}, {SessionID: s.id, ViewID: "missing", Refresh: "data"}, {SessionID: "foreign", Refresh: "data"}, {SessionID: s.id, Refresh: "write"},
	} {
		if s.owner.hints.invalidate(s.cmd, req) {
			t.Fatalf("invalid refresh %+v", req)
		}
	}
	s.Close(ctx, "done")
	check(2)
	if s.owner.hints.invalidate(s.cmd, gp.Invalidation{SessionID: s.id, Refresh: "view"}) {
		t.Fatal("retired session")
	}
	panel.Close(ctx, "done")
	check(0)
}

func TestSurfaceCommandsBindToVerifiedProvider(t *testing.T) {
	ctx := t.Context()
	m, p, e := surfaceHost(t, false, []string{t.TempDir()}, nil)
	s := openSurfacePanel(t, m, p)
	req := SurfaceCommand{Ref: p, Location: "panel.title", Command: "show", Session: s, ViewID: "main"}
	got, err := m.RunSurfaceCommand(ctx, req)
	if err != nil || got.OpenSurface == nil || got.OpenSurface.ProviderID != "inventory" || !strings.Contains(got.Toast, s.id) || strings.Contains(got.Toast, "documentId") {
		t.Fatal(got, err)
	}
	req.Location = "keybinding"
	if _, err = m.RunSurfaceCommand(ctx, req); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []SurfaceCommand{
		{Ref: p, Location: "editor.title", Command: "show", Session: s, ViewID: "main"},
		{Ref: p, Location: "panel.title", Command: "bad", Session: s, ViewID: "main"},
		{Ref: e, Location: "files.context", Command: "show", Filename: "a.txt"},
		{Ref: e, Location: "files.context", Command: "show", Filename: "a.drawing", Session: s},
		{Ref: p, Location: "panel.title", Command: "show", Session: s, ViewID: "wrong"},
	} {
		if _, err = m.RunSurfaceCommand(ctx, bad); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	req = SurfaceCommand{Ref: e, Location: "files.context", Command: "show", Filename: "/private/a.drawing"}
	got, err = m.RunSurfaceCommand(ctx, req)
	if err != nil || strings.Contains(got.Toast, "private") || strings.Contains(got.Toast, "drawing") {
		t.Fatal(got, err)
	}
	foreign, _, _ := surfaceHost(t, true, []string{t.TempDir()}, nil)
	if _, err = foreign.RunSurfaceCommand(ctx, req); err == nil {
		t.Fatal("cross-workspace command")
	}
}

func TestSurfaceQueuedEventRevokedWhileWaitingForWriter(t *testing.T) {
	m, _, ref := surfaceHost(t, true, []string{t.TempDir()}, nil)
	s, err := m.OpenEditor(t.Context(), ref, "a.drawing", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close(context.Background(), "clean") })
	if _, err = s.View(t.Context(), "left"); err != nil {
		t.Fatal(err)
	}
	check := func(n int) {
		waitSurfaceFile(t, s, "subscriptions", func(set gp.Subscriptions) bool { return len(set.Subscriptions) == n })
	}
	check(3)
	h := &s.owner.hints
	inst := s.owner.instance
	inst.writer <- struct{}{}
	s.documentEvent("document.saved", "self", 0)
	until := time.Now().Add(2 * time.Second)
	for {
		h.mu.Lock()
		sending := h.sending
		h.mu.Unlock()
		if sending {
			break
		}
		if time.Now().After(until) {
			<-inst.writer
			t.Fatal("worker did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	s.Retire()
	<-inst.writer
	check(0)
	if _, err = os.Stat(filepath.Join(s.owner.dir, "document.saved.json")); !os.IsNotExist(err) {
		t.Fatal("retired document leaked a queued event while waiting for the RPC writer")
	}
}
