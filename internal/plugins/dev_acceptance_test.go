package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	gp "gode/pkg/godeplugin"
)

// Use a disposable copy of the public SDK example build, never the author's
// development output or installed plugin.
func sampleDevelopment(t *testing.T, variable string) (string, *DevelopmentBuild) {
	t.Helper()
	src := os.Getenv(variable)
	if src == "" {
		t.Skip("provide a trusted local build via " + variable)
	}
	original := testDevInspect(t, src)
	temp := t.TempDir()
	dest := filepath.Join(temp, "package")
	if err := os.CopyFS(dest, os.DirFS(src)); err != nil {
		t.Fatal(err)
	}
	copy := testDevInspect(t, dest)
	if copy.Report.Digest != original.Report.Digest {
		t.Fatal("test input changed")
	}
	return dest, copy
}

func TestDevelopmentPageRefreshRetainsProcessAndUndo(t *testing.T) {
	dir, b := sampleDevelopment(t, "GODE_TEST_CANVAS_DEV")
	mgr := devManager(t, t.TempDir())
	publishDev(t, beginDev(t, mgr, b, true))
	ref := mgr.Registry().Editors.Entries()[0].ExtensionRef
	data, err := os.ReadFile(filepath.Join(dir, "sample.drawing"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := mgr.OpenEditor(t.Context(), ref, "sample.drawing", data, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background(), "clean")
	if _, err = s.View(t.Context(), "left"); err != nil {
		t.Fatal(err)
	}
	ev := gp.EventRequest{ViewID: "left", ViewVersion: 1, NodeID: "page", Type: "message", Payload: json.RawMessage(`{"op":"move","id":"stock","x":123,"y":300}`)}
	ack, err := s.Event(t.Context(), ev)
	if err != nil || !ack.CanUndo {
		t.Fatal(ack, err)
	}
	current, err := s.View(t.Context(), "left")
	if err != nil {
		t.Fatal(err)
	}
	var draft []byte
	_, err = s.Write(t.Context(), "backup", func(b []byte) error { draft = b; return nil })
	if err != nil {
		t.Fatal(err)
	}
	old, _ := mgr.Diagnostics(ref.PluginID)
	css := filepath.Join(dir, "ui", "canvas.css")
	for round := range 2 {
		updated := strings.Repeat("/* page reload */\n", round+1)
		if err = os.WriteFile(css, []byte(updated), 0600); err != nil {
			t.Fatal(err)
		}
		next := testDevInspect(t, dir)
		tx := beginDev(t, mgr, next, true)
		if !tx.PagesOnly() {
			t.Fatal("CSS change restarted the program")
		}
		change, err := tx.Restore(t.Context(), s, MigrationSource{Dirty: true, Data: draft})
		if err != nil || change.Session != s {
			t.Fatal(err)
		}
		publishDev(t, tx)
		now, _ := mgr.Diagnostics(ref.PluginID)
		if now.DebugPID == 0 || now.DebugPID != old.DebugPID || now.Generation != old.Generation || !s.State().CanUndo {
			t.Fatal("program or history lost")
		}
		if got, _, ok := s.WebResources().Lookup("ui/canvas.css"); !ok || got != updated {
			t.Fatal("stale asset")
		}
		sibling, err := mgr.OpenEditor(t.Context(), ref, "sample.drawing", data, true)
		if err != nil {
			t.Fatal(err)
		}
		if got, _, _ := sibling.WebResources().Lookup("ui/canvas.css"); got != updated {
			t.Fatal("new open used stale assets")
		}
		sibling.Close(t.Context(), "clean")
	}
	_, err = s.Event(t.Context(), gp.EventRequest{ViewID: "left", ViewVersion: current.ViewVersion, BaseRevision: ack.Revision, Type: "undo"})
	if err != nil {
		t.Fatal("undo after page reload", err)
	}
	_, err = s.Write(t.Context(), "backup", func(got []byte) error {
		if !bytes.Equal(got, data) {
			return errors.New("undo bytes")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestDevelopmentWorkbookRestoresBothTabSelections(t *testing.T) {
	dir, b := sampleDevelopment(t, "GODE_TEST_SPREADSHEET_DEV")
	m := devManager(t, t.TempDir())
	publishDev(t, beginDev(t, m, b, false))
	ref := m.Registry().MatchEditors("sample.xlsx")[0].ExtensionRef
	data, err := os.ReadFile(filepath.Join(dir, "sample.xlsx"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := m.OpenEditor(t.Context(), ref, "sample.xlsx", data, false)
	if err != nil {
		t.Fatal(err)
	}
	prev := map[string]string{}
	for i, view := range []string{"main", "split"} {
		tree, err := s.View(t.Context(), view)
		if err != nil {
			t.Fatal(err)
		}
		tabs := controlByID(tree.Root, "sheets")
		prev[view] = tabs.Props.Items[i+1].ID
		raw, _ := json.Marshal(map[string]string{"id": prev[view]})
		_, err = s.Event(t.Context(), gp.EventRequest{ViewID: view, ViewVersion: tree.ViewVersion, NodeID: tabs.ID, Type: "select", Payload: raw})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.View(t.Context(), view); err != nil {
			t.Fatal(err)
		}
	}
	mf := b.Manifest()
	mf.Name += " test"
	putCatalogManifest(t, dir, mf)
	tx := beginDev(t, m, testDevInspect(t, dir), false)
	move, err := tx.Restore(t.Context(), s, MigrationSource{Data: data})
	if err != nil {
		t.Fatal(err)
	}
	publishDev(t, tx)
	defer move.Session.Close(context.Background(), "done")
	if move.Session == s || s.Alive() || !slices.Contains(move.Session.caps, gp.CapabilityGrid) {
		t.Fatal("generation did not change")
	}
	for view, id := range prev {
		if tabs := controlByID(move.Views[view].Root, "sheets"); tabs == nil || tabs.Props.Selected != id {
			t.Fatal("lost sheet choice", view)
		}
	}
}
