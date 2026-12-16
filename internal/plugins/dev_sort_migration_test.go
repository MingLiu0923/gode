package plugins

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	gp "gode/pkg/godeplugin"
)

func TestDevelopmentReloadPreservesSortAfterColumnInsertion(t *testing.T) {
	dir, b := sampleDevelopment(t, "GODE_TEST_SPREADSHEET_DEV")
	m := devManager(t, t.TempDir())
	publishDev(t, beginDev(t, m, b, false))
	ref := m.Registry().MatchEditors("sample.csv")[0].ExtensionRef
	s, err := m.OpenEditor(t.Context(), ref, "sample.csv", []byte("item,qty\nZ,11\nA,12\nB,20\n"), false)
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.View(t.Context(), "main")
	if err != nil {
		t.Fatal(err)
	}
	apply := func(typ, msg string) {
		_, err = s.Event(t.Context(), gp.EventRequest{ViewID: "main", ViewVersion: v.ViewVersion, BaseRevision: v.Revision, Type: typ, NodeID: "sheet", Payload: json.RawMessage(msg)})
		if err != nil {
			t.Fatal(err)
		}
		v, err = s.View(t.Context(), "main")
		if err != nil {
			t.Fatal(err)
		}
	}
	apply("grid.sort", `{"columnId":"c2","direction":"asc"}`)
	apply("grid.insertColumn", `{"columnId":"c1","position":"before","title":"tag"}`)
	apply("grid.filter", `{"query":"1"}`)
	query := func() (string, string) {
		page, err := s.Query(t.Context(), gp.RangeRequest{ViewID: "main", ViewVersion: v.ViewVersion, Revision: v.Revision, NodeID: "sheet", Row: 0, Col: 0, Rows: 2, Cols: 3})
		if err != nil {
			t.Fatal(err)
		}
		if page.TotalRows != 2 || len(page.Rows) != 2 {
			t.Fatalf("expected two filtered rows, got %d", page.TotalRows)
		}
		title := ""
		for _, col := range page.Columns {
			if col.ID == v.Root.Props.SortColumn {
				title = col.Title
			}
		}
		t.Logf("sort=%q on %q, first item=%q", v.Root.Props.SortColumn, title, page.Rows[0].Cells[1].Value)
		return title, page.Rows[0].Cells[1].Value
	}
	initial, first := query()
	var snapshot []byte
	if _, err = s.Write(t.Context(), "backup", func(buf []byte) error { snapshot = buf; return nil }); err != nil {
		t.Fatal(err)
	}
	mf := b.Manifest()
	mf.Name += " recompiled"
	putCatalogManifest(t, dir, mf)
	tx := beginDev(t, m, testDevInspect(t, dir), false)
	move, err := tx.Restore(t.Context(), s, MigrationSource{Data: snapshot, Dirty: true})
	if err != nil {
		t.Fatal(err)
	}
	publishDev(t, tx)
	s = move.Session
	v = move.Views["main"]
	defer s.Close(t.Context(), "clean")
	newTitle, newFirst := query()
	if initial != "qty" || first != "Z" || initial != newTitle || first != newFirst || v.Root.Props.Filter != "1" {
		t.Fatalf("sort changed across successful live upgrade; confirmed bytes %q", snapshot)
	}
}

func TestDevelopmentReloadAmbiguousSortKeepsPreviousSession(t *testing.T) {
	dir, b := sampleDevelopment(t, "GODE_TEST_SPREADSHEET_DEV")
	m := devManager(t, t.TempDir())
	publishDev(t, beginDev(t, m, b, false))
	ref := m.Registry().MatchEditors("sample.csv")[0].ExtensionRef
	// The repeated title is on another page. Never infer identity from a
	// partial page or the fact that both plugin builds happen to use c1.
	data := []byte("amount," + strings.Repeat("tag,", gp.MaxGridCols-1) + "amount\n2,a\n1,b\n")
	s, err := m.OpenEditor(t.Context(), ref, "sample.csv", data, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(t.Context(), "clean")
	v, err := s.View(t.Context(), "main")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Event(t.Context(), gp.EventRequest{
		ViewID: "main", ViewVersion: v.ViewVersion, BaseRevision: v.Revision,
		Type: "grid.sort", NodeID: "sheet", Payload: json.RawMessage(`{"columnId":"c1","direction":"asc"}`),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.View(t.Context(), "main"); err != nil {
		t.Fatal(err)
	}
	mf := b.Manifest()
	mf.Name += " recompiled"
	putCatalogManifest(t, dir, mf)
	tx := beginDev(t, m, testDevInspect(t, dir), false)
	if _, err = tx.Restore(t.Context(), s, MigrationSource{Data: data}); !errors.Is(err, ErrDevelopmentRestore) {
		t.Fatalf("ambiguous header was accepted: %v", err)
	}
	tx.Abort()
	v, err = s.View(t.Context(), "main")
	if err != nil || v.Root.Props.SortColumn != "c1" {
		t.Fatal("original view no longer available", err)
	}
	page, err := s.Query(t.Context(), gp.RangeRequest{ViewID: "main", ViewVersion: v.ViewVersion, Revision: v.Revision, NodeID: "sheet", Rows: 2, Cols: 1})
	if err != nil || len(page.Rows) != 2 || page.Rows[0].Cells[0].Value != "1" {
		t.Fatal("original sort lost", err)
	}
}

func TestDevelopmentReloadRejectsIgnoredFilter(t *testing.T) {
	s, _, _, err := openGridPeer(t, "ignored-filter")
	if err != nil {
		t.Fatal(err)
	}
	// The candidate acknowledges a filter and advances the view version
	// without applying the selection. This cannot be a successful migration.
	previous := gp.ViewResult{ViewVersion: 1, Root: &gp.Node{
		ID: "sheet", Type: "grid", Props: gp.NodeProps{Filter: "keep"},
	}}
	if _, err := s.restoreView(t.Context(), "main", nil, previous); !errors.Is(err, ErrDevelopmentRestore) {
		t.Fatalf("unrestored filter accepted: %v", err)
	}
}
