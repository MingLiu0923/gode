package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	gp "gode/pkg/godeplugin"
)

func TestPluginDiagnosticsAreBoundedAndRedacted(t *testing.T) {
	m, ref, peer := testEditorHost(t, []string{"document:read", "document:write"})
	d, ok := m.Diagnostics(ref.PluginID)
	if !ok || d.State != StateStopped || d.Sessions != 0 || len(d.Providers) != 2 || !d.Trusted {
		t.Fatal(d)
	}
	s, err := m.OpenEditor(t.Context(), ref, "private-file.properties", []byte("key=secret-value\n"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background(), "test")
	if _, err = s.View(t.Context(), "private-view"); err != nil {
		t.Fatal(err)
	}
	peer.appendLog("/private/sensitive customer=secret-value")
	for range 100 {
		peer.recordRPC("unknown/secret-value", time.Now(), errors.New("/private/sensitive"))
	}
	peer.recordRPC(gp.MethodSurfaceEvent, time.Now(), context.DeadlineExceeded)
	d, _ = m.Diagnostics(ref.PluginID)
	if d.Sessions != 1 || d.Views != 1 || len(d.Recent) != 32 || d.Recent[31].Result != "timeout" || len(d.Capabilities) == 0 || d.DebugPID != 0 {
		t.Fatal(d)
	}
	b, _ := json.Marshal(d)
	for _, bad := range []string{"secret-value", "private-file", "/private/", "private-view", s.id, peer.Dir} {
		if strings.Contains(string(b), bad) {
			t.Fatal("diagnostic disclosed private data")
		}
	}
	d.Recent[0].Result = "tampered"
	again, _ := m.Diagnostics(ref.PluginID)
	if again.Recent[0].Result == "tampered" {
		t.Fatal("diagnostic alias")
	}
	peer.Stop()
	d, _ = m.Diagnostics(ref.PluginID)
	if d.Exit != "stopped" || d.Sessions != 0 {
		t.Fatal(d)
	}
}
