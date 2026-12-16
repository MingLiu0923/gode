package plugins

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	gp "gode/pkg/godeplugin"
)

// A raw peer makes it possible to exercise mismatched ranges and delayed
// replies that a conforming SDK will not send.
func TestHelperGridPeer(t *testing.T) {
	mode := os.Getenv("GODE_GRID_TEST_PEER")
	if mode == "" {
		return
	}
	in := bufio.NewReader(os.Stdin)
	reply := func(id json.RawMessage, res any) {
		if err := gp.WriteMessage(os.Stdout, map[string]any{"jsonrpc": "2.0", "id": id, "result": res}); err != nil {
			os.Exit(2)
		}
	}
	state := gp.State{StateID: "a"}
	viewVersion := uint64(1)
	var session string
	var waiting json.RawMessage
	pageCalls := 0
	var first gp.RangeRequest
	for {
		b, err := gp.ReadMessage(in)
		var req gp.RPCMessage
		if err != nil || json.Unmarshal(b, &req) != nil {
			os.Exit(2)
		}
		var result any = gp.OKResult{OK: true}
		switch req.Method {
		case gp.MethodInitialize:
			var init gp.InitParams
			_ = json.Unmarshal(req.Params, &init)
			if !slices.Contains(init.HostCapabilities, gp.CapabilityGrid) {
				os.Exit(2)
			}
			caps := NativeEditorCapabilities()
			if mode == "missing-capability" {
				caps = slices.DeleteFunc(caps, func(s string) bool { return s == gp.CapabilityGrid })
			}
			result = gp.InitResult{ProtocolVersion: 1, Capabilities: caps}
		case gp.MethodSurfaceOpen:
			var x gp.OpenRequest
			_ = json.Unmarshal(req.Params, &x)
			session = x.SessionID
			result = gp.OpenResult{Status: "loading"}
		case gp.MethodSurfaceLoad:
			var x gp.LoadRequest
			_ = json.Unmarshal(req.Params, &x)
			result = gp.LoadResult{State: state, Status: "ready", NextOffset: x.Offset + int64(len(x.Data))}
		case gp.MethodSurfaceView:
			result = gp.ViewResult{Revision: state.Revision, ViewVersion: viewVersion, Root: &gp.Node{ID: "sheet", Type: "grid", Props: gp.NodeProps{Editable: true}, Events: []string{"grid.edit", "grid.sort", "grid.filter"}}}
		case gp.MethodSurfaceQuery:
			var q gp.RangeRequest
			if err = json.Unmarshal(req.Params, &q); err != nil || q.SessionID != session || q.NodeID != "sheet" || q.Revision != state.Revision || q.ViewVersion != 1 {
				os.Exit(2)
			}
			if mode == "busy" {
				pageCalls++
				if pageCalls == 1 {
					first = q
				}
				if first != q {
					os.Exit(2)
				}
				if pageCalls <= 2 {
					_ = gp.WriteMessage(os.Stdout, gp.RPCMessage{JSONRPC: "2.0", ID: req.ID, Error: &gp.RPCError{Code: gp.CodeBusy, Message: "draining canceled read"}})
					continue
				}
			}
			if mode == "slow" {
				waiting = req.ID
				_ = gp.WriteMessage(os.Stdout, gp.RPCMessage{JSONRPC: "2.0", Method: gp.MethodHostNotify, Params: json.RawMessage(`{"message":"ready"}`)})
				continue
			}
			page := gp.RangeResult{SessionID: q.SessionID, ViewID: q.ViewID, NodeID: q.NodeID, Revision: state.Revision, ViewVersion: 1, TotalRows: 1, TotalCols: 1, Columns: []gp.GridColumn{{ID: "col", Title: "item"}}, Rows: []gp.GridRow{{ID: "row", Cells: []gp.GridCell{{ColumnID: "col", Value: "007", Kind: "text"}}}}}
			switch mode {
			case "wrong-session":
				page.SessionID = "other"
			case "wrong-view":
				page.ViewID = "other"
			case "wrong-node":
				page.NodeID = "other"
			case "stale":
				page.Revision++
			case "wrong-version":
				page.ViewVersion++
			case "sparse":
				page.Rows[0].Cells = nil
			case "wrong-column":
				page.Rows[0].Cells[0].ColumnID = "lost"
			case "large":
				page.Rows[0].Cells[0].Value = strings.Repeat("a", gp.MaxViewBytes+100)
			case "huge":
				page.Rows[0].Cells[0].Value = strings.Repeat("a", gp.MaxGridPageBytes)
			case "missing-revision":
				raw, _ := json.Marshal(page)
				reply(req.ID, json.RawMessage(strings.Replace(string(raw), `"revision":0,`, "", 1)))
				continue
			}
			result = page
		case gp.MethodCancelRequest:
			if waiting != nil {
				_ = os.WriteFile("canceled", req.Params, 0600)
				reply(waiting, gp.OKResult{OK: true})
				waiting = nil
			}
			continue
		case gp.MethodSurfaceEvent:
			var event gp.EventRequest
			_ = json.Unmarshal(req.Params, &event)
			if mode == "ignored-filter" {
				viewVersion++
				result = gp.EventResult{OpID: event.OpID, State: state, Refresh: "view"}
				break
			}
			if mode == "bad-remap" {
				result = gp.EventResult{OpID: event.OpID, State: state, Refresh: "view"}
				break
			}
			state = gp.State{Revision: 1, StateID: "b", CanUndo: true}
			result = gp.EventResult{OpID: event.OpID, State: state, Refresh: "data"}
		}
		reply(req.ID, result)
		if req.Method == gp.MethodShutdown {
			os.Exit(0)
		}
	}
}

func openGridPeer(t *testing.T, mode string) (*EditorSession, *Instance, <-chan string, error) {
	t.Helper()
	base := t.TempDir()
	dir, mf := catalogFixture(t, base, "demo.grid", "spreadsheet")
	if mode == "not-declared" {
		mf.Contributes.Editors[0].Renderers[0].Requires = nil
		putCatalogManifest(t, dir, mf)
	}
	notifications := make(chan string, 8)
	m := NewManager(ManagerOptions{
		UserPluginsDir: t.TempDir(), AssetCacheDir: t.TempDir(), DevDirs: []string{base},
		HostCapabilities: NativeEditorCapabilities(),
		ExtensionGrants:  func(string, PluginSource, gp.Manifest) ([]string, bool) { return mf.Permissions, true },
		OnNotify:         func(_ string, n gp.HostNotifyParams) { notifications <- n.Message },
	})
	t.Cleanup(m.Close)
	p, ok := m.Instance(mf.ID)
	if !ok {
		t.Fatal(m.Registry().Diagnostics())
	}
	p.SetTestCommand(os.Args[0], []string{"-test.run=^TestHelperGridPeer$"}, []string{"GODE_GRID_TEST_PEER=" + mode})
	ref := m.Registry().MatchEditors("sample.csv")[0].ExtensionRef
	s, err := m.OpenEditor(t.Context(), ref, "sample.csv", []byte("item\n007\n"), false)
	if err == nil {
		t.Cleanup(func() { _ = s.Close(context.Background(), "clean") })
	}
	return s, p, notifications, err
}

func TestEditorGridNegotiationAndPageIntegrity(t *testing.T) {
	for _, mode := range []string{"missing-capability", "not-declared", "wrong-session", "wrong-view", "wrong-node", "stale", "wrong-version", "sparse", "wrong-column", "missing-revision", "huge", "large", "busy", "ok"} {
		t.Run(mode, func(t *testing.T) {
			s, _, _, err := openGridPeer(t, mode)
			if mode == "missing-capability" {
				if err == nil {
					t.Fatal("unnegotiated renderer")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			_, err = s.View(t.Context(), "left")
			if mode == "not-declared" {
				if err == nil {
					t.Fatal("accepted undeclared grid")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			q := gp.RangeRequest{ViewID: "left", NodeID: "sheet", ViewVersion: 1, Rows: 30, Cols: 4}
			page, err := s.Query(t.Context(), q)
			switch mode {
			case "ok", "large", "busy":
				if err != nil || len(page.Rows) != 1 {
					t.Fatalf("valid page failed: %v", err)
				}
				if mode == "large" && len(page.Rows[0].Cells[0].Value) <= gp.MaxViewBytes {
					t.Fatal("truncated cell")
				}
			case "huge":
				var rpc *gp.RPCError
				if !errors.As(err, &rpc) || rpc.Code != gp.CodeLimit {
					t.Fatalf("expected shrink signal, got %v", err)
				}
			default:
				if err == nil || page.Rows != nil {
					t.Fatalf("accepted %s", mode)
				}
			}
		})
	}
}

func TestEditorGridDataRefreshAndStaleView(t *testing.T) {
	s, _, _, err := openGridPeer(t, "ok")
	if err != nil {
		t.Fatal(err)
	}
	for _, view := range []string{"left", "right"} {
		if _, err = s.View(t.Context(), view); err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	q := gp.RangeRequest{ViewID: "left", NodeID: "sheet", ViewVersion: 1, Rows: 1, Cols: 1}
	for _, bad := range []func(*gp.RangeRequest){
		func(r *gp.RangeRequest) { r.NodeID = "other" }, func(r *gp.RangeRequest) { r.SessionID = "another" },
		func(r *gp.RangeRequest) { r.Rows = 201 }, func(r *gp.RangeRequest) { r.ViewVersion++ },
	} {
		r := q
		bad(&r)
		if _, err = s.Query(ctx, r); err == nil {
			t.Fatal("invalid query reached plugin")
		}
	}
	x := gp.EventRequest{ViewID: "left", NodeID: "sheet", ViewVersion: 1, Type: "grid.edit", Payload: json.RawMessage(`{"edits":[{"rowId":"row","columnId":"col","kind":"text","value":"02"}]}`)}
	if _, err = s.Event(ctx, x); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Query(ctx, q); err == nil {
		t.Fatal("accepted old document revision")
	}
	q.Revision = 1
	if _, err = s.Query(ctx, q); err != nil {
		t.Fatalf("data-only refresh required new view: %v", err)
	}
	q.ViewID = "right"
	if _, err = s.Query(ctx, q); err == nil {
		t.Fatal("accepted old split view with new revision")
	}
	if _, err = s.View(ctx, q.ViewID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Query(ctx, q); err != nil {
		t.Fatal(err)
	}
}

func TestEditorGridDetachCancelsPendingPages(t *testing.T) {
	s, p, notifications, err := openGridPeer(t, "slow")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.View(t.Context(), "left"); err != nil {
		t.Fatal(err)
	}
	q := gp.RangeRequest{ViewID: "left", NodeID: "sheet", ViewVersion: 1, Rows: 1, Cols: 1}
	done := make(chan error, 2)
	for i := range 2 {
		x := q
		x.Row = i
		go func() { _, err := s.Query(t.Context(), x); done <- err }()
		select {
		case <-notifications:
		case <-time.After(2 * time.Second):
			t.Fatal("concurrent query not sent")
		}
	}
	var rpc *gp.RPCError
	if _, err = s.Query(t.Context(), q); !errors.As(err, &rpc) || rpc.Code != gp.CodeBusy {
		t.Fatalf("missing per-view bound: %v", err)
	}
	if err = s.Detach(t.Context(), q.ViewID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		select {
		case err = <-done:
			if err == nil {
				t.Fatal("late page reached detached pane")
			}
		case <-time.After(time.Second):
			t.Fatal("did not cancel page")
		}
	}
	for until := time.Now().Add(time.Second); ; {
		if _, err = os.Stat(filepath.Join(p.Dir, "canceled")); err == nil {
			break
		}
		if time.Now().After(until) {
			t.Fatal("no cancellation sent to plugin")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestEditorGridRejectsReorderedViewWithoutVersionChange(t *testing.T) {
	s, _, _, err := openGridPeer(t, "bad-remap")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.View(t.Context(), "left"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Event(t.Context(), gp.EventRequest{ViewID: "left", ViewVersion: 1, Type: "grid.sort", NodeID: "sheet", Payload: json.RawMessage(`{"columnId":"col","direction":"asc"}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.View(t.Context(), "left"); err == nil {
		t.Fatal("mapping changed without advancing viewVersion")
	}
}
