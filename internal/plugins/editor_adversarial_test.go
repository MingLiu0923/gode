package plugins

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	gp "gode/pkg/godeplugin"
)

// This peer speaks framed JSON directly. It deliberately sends responses
// which the SDK refuses to construct, and can withhold individual replies.
type editorPeerTrace struct {
	Open                    gp.OpenRequest
	Prepare                 gp.PrepareSaveRequest
	Prepares, Reads, Events int
	Finishes                []gp.FinishSaveRequest
	Event                   gp.EventRequest
	Status                  []gp.StatusRequest
}

const editorPeerOutput = "name=updated\n"

func TestHelperAdversarialEditor(t *testing.T) {
	if os.Getenv("GODE_TEST_EDITOR_PEER") != "1" {
		return
	}
	send := func(frame map[string]any) {
		frame["jsonrpc"] = "2.0"
		if gp.WriteMessage(os.Stdout, frame) != nil {
			os.Exit(2)
		}
	}
	notify := func(msg string) {
		send(map[string]any{"method": gp.MethodHostNotify, "params": gp.HostNotifyParams{Message: msg}})
	}
	in := bufio.NewReader(os.Stdin)
	var trace editorPeerTrace
	var mode, held string
	state := gp.State{StateID: "start"}
	for {
		raw, err := gp.ReadMessage(in)
		var req gp.RPCMessage
		if err != nil || json.Unmarshal(raw, &req) != nil {
			os.Exit(2)
		}
		decode := func(dst any) {
			if json.Unmarshal(req.Params, dst) != nil {
				os.Exit(2)
			}
		}
		var result any = gp.OKResult{OK: true}
		switch req.Method {
		case gp.MethodInitialize:
			result = gp.InitResult{ProtocolVersion: 1, Capabilities: NativeEditorCapabilities()}
		case gp.MethodSurfaceOpen:
			trace = editorPeerTrace{}
			decode(&trace.Open)
			mode = strings.TrimSuffix(trace.Open.Source.Name, ".properties")
			result = gp.OpenResult{Status: "loading"}
		case gp.MethodSurfaceLoad:
			var chunk gp.LoadRequest
			decode(&chunk)
			res := gp.LoadResult{NextOffset: chunk.Offset + int64(len(chunk.Data)), Status: "ready", State: state}
			if mode == "initial-revision" {
				res.Revision = 7
			}
			if mode == "wrong-next" {
				res.NextOffset++
			}
			result = res
			if mode == "missing-load-offset" {
				result = map[string]any{"status": "ready", "stateId": "start", "revision": 0, "canUndo": false, "canRedo": false}
			}
			if mode == "missing-load-revision" {
				result = map[string]any{"nextOffset": 0, "status": "ready", "stateId": "start", "canUndo": false, "canRedo": false}
			}
		case gp.MethodSurfaceView:
			view := gp.ViewResult{ViewVersion: 1, Root: &gp.Node{Type: "button", ID: "action", Props: gp.NodeProps{Text: "Apply"}, Events: []string{"activate"}}}
			switch mode {
			case "bogus-control":
				view.Root.Type = "script"
			case "wrong-revision":
				view.Revision = 1
			case "first-version":
				view.ViewVersion = 9
			}
			result = view
			if mode == "missing-view-revision" {
				result = map[string]any{"viewVersion": 1, "root": view.Root}
			}
		case gp.MethodSurfaceEvent:
			trace.Events++
			decode(&trace.Event)
			held = string(req.ID)
			continue // the caller must reconcile instead of replaying
		case gp.MethodSurfaceStatus:
			var q gp.StatusRequest
			decode(&q)
			trace.Status = append(trace.Status, q)
			status := gp.StatusResult{State: state, Operation: mode}
			if mode == "applied" {
				if len(trace.Status) == 1 {
					status.Operation = "pending"
				} else {
					status.State = gp.State{StateID: "edited", Revision: 1, CanUndo: true}
				}
			}
			result = status
		case gp.MethodSurfacePrepareSave:
			trace.Prepares++
			decode(&trace.Prepare)
			meta := gp.PrepareSaveResult{SaveID: trace.Prepare.SaveID, Revision: trace.Prepare.Revision, StateID: state.StateID, Size: int64(len(editorPeerOutput)), SHA256: digest([]byte(editorPeerOutput))}
			switch mode {
			case "foreign-save":
				meta.SaveID = "someone-else"
			case "foreign-state":
				meta.StateID = "earlier"
			case "stale":
				meta.Revision++
			case "negative":
				meta.Size = -1
			case "oversize":
				meta.Size = gp.MaxDocumentBytes + 1
			case "malformed-sha":
				meta.SHA256 = "x"
			case "mismatch":
				meta.SHA256 = digest([]byte("other bytes"))
			case "long-chunk":
				meta.Size = gp.MaxChunkBytes + 1
				meta.SHA256 = digest(make([]byte, meta.Size))
			}
			result = meta
			// Both zero values are otherwise legitimate. A missing field
			// must not silently turn into an initial or empty document.
			switch mode {
			case "missing-revision":
				result = map[string]any{"saveId": meta.SaveID, "stateId": meta.StateID, "size": meta.Size, "sha256": meta.SHA256}
			case "missing-size":
				result = map[string]any{"saveId": meta.SaveID, "stateId": meta.StateID, "revision": 0, "sha256": digest(nil)}
			}
		case gp.MethodSurfaceReadOutput:
			trace.Reads++
			part := gp.ReadOutputResult{Data: []byte(editorPeerOutput), EOF: true}
			switch mode {
			case "missing-size":
				part.Data = []byte{}
			case "offset":
				part.Offset++
			case "overrun":
				part.Data = append(part.Data, 'x')
			case "long-chunk":
				part.Data = make([]byte, gp.MaxChunkBytes+1)
			case "early-eof":
				part.Data = part.Data[:1]
			case "late-eof":
				part.EOF = false
			case "no-progress":
				part.Data = []byte{}
				part.EOF = false
			case "pause-read":
				held = string(req.ID)
				notify("reading")
				continue
			}
			result = part
			switch mode {
			case "numeric-array":
				result = map[string]any{"offset": 0, "data": []rune(editorPeerOutput), "eof": true}
			case "missing-offset":
				result = map[string]any{"data": part.Data, "eof": true}
			case "missing-eof":
				result = map[string]any{"offset": 0, "data": part.Data}
			case "bad-base64":
				result = map[string]any{"offset": 0, "data": "!abc", "eof": true}
			}
		case gp.MethodSurfaceFinishSave:
			var finish gp.FinishSaveRequest
			decode(&finish)
			trace.Finishes = append(trace.Finishes, finish)
			if mode == "lost-ack" || mode == "retry-ack" {
				if len(trace.Finishes) == 1 {
					held = string(req.ID)
					continue
				}
				result = gp.OKResult{OK: mode == "retry-ack"}
			}
		case gp.MethodCancelRequest:
			var cancel struct{ ID json.RawMessage }
			decode(&cancel)
			if len(req.ID) == 0 && held != "" && held == string(cancel.ID) {
				notify("canceled")
			}
			continue
		case "test/editorTrace":
			result = trace
		}
		send(map[string]any{"id": req.ID, "result": result})
		if req.Method == gp.MethodShutdown {
			os.Exit(0)
		}
	}
}

type adversarialEditor struct {
	manager       *Manager
	ref           ExtensionRef
	peer          *Instance
	notifications chan string
}

func adversarialHost(t *testing.T) adversarialEditor {
	t.Helper()
	m, ref, p := testEditorHost(t, []string{gp.PermissionDocumentRead, gp.PermissionDocumentWrite})
	p.SetTestCommand(os.Args[0], []string{"-test.run=^TestHelperAdversarialEditor$"}, []string{"GODE_TEST_EDITOR_PEER=1"})
	messages := make(chan string, 16)
	p.onNotify = func(_ string, n gp.HostNotifyParams) { messages <- n.Message }
	return adversarialEditor{m, ref, p, messages}
}

func (h adversarialEditor) open(t *testing.T, mode string) *EditorSession {
	t.Helper()
	s, err := h.manager.OpenEditor(t.Context(), h.ref, "/private/hidden/"+mode+".properties", []byte("name=original\n"), false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close(context.Background(), "discard") })
	return s
}

func (h adversarialEditor) trace(t *testing.T) editorPeerTrace {
	t.Helper()
	var trace editorPeerTrace
	if err := h.peer.Call(t.Context(), "test/editorTrace", nil, &trace); err != nil {
		t.Fatal(err)
	}
	return trace
}

func (h adversarialEditor) waitFor(t *testing.T, want string) {
	t.Helper()
	select {
	case msg := <-h.notifications:
		if msg != want {
			t.Fatalf("notification %q, want %q", msg, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("missing peer notification %q", want)
	}
}

func TestEditorRejectsDamagedOutputAndAborts(t *testing.T) {
	h := adversarialHost(t)
	for _, tc := range []struct {
		mode  string
		reads int
	}{
		{"foreign-save", 0}, {"foreign-state", 0}, {"stale", 0}, {"negative", 0}, {"oversize", 0}, {"malformed-sha", 0},
		{"missing-revision", 0}, {"missing-size", 0},
		{"mismatch", 1}, {"offset", 1}, {"overrun", 1}, {"long-chunk", 1}, {"early-eof", 1}, {"late-eof", 1},
		{"no-progress", 1}, {"numeric-array", 1}, {"missing-offset", 1}, {"missing-eof", 1}, {"bad-base64", 1},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			s := h.open(t, tc.mode)
			before := s.State()
			writes := 0
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			committed, err := s.Write(ctx, "save", func([]byte) error { writes++; return nil })
			trace := h.trace(t)
			if committed || err == nil || writes != 0 || s.State() != before || !s.Alive() {
				t.Fatalf("damaged output reached sink or changed model: committed=%v writes=%d alive=%v err=%v", committed, writes, s.Alive(), err)
			}
			want := gp.FinishSaveRequest{SessionID: trace.Open.SessionID, SaveID: trace.Prepare.SaveID, Outcome: "aborted"}
			if trace.Prepares != 1 || trace.Reads != tc.reads || trace.Prepare.SaveID == "" || len(trace.Finishes) != 1 || trace.Finishes[0] != want {
				t.Fatalf("did not release original transaction: %+v", trace)
			}
		})
	}
}

func TestEditorLostAcknowledgementDoesNotRepeatCommit(t *testing.T) {
	h := adversarialHost(t)
	for _, mode := range []string{"lost-ack", "retry-ack"} {
		t.Run(mode, func(t *testing.T) {
			s := h.open(t, mode)
			writes := 0
			committed, err := s.Write(t.Context(), "save", func(data []byte) error {
				writes++
				if string(data) != editorPeerOutput {
					t.Errorf("bad output %q", data)
				}
				return nil
			})
			h.waitFor(t, "canceled")
			trace := h.trace(t)
			confirmed := mode == "retry-ack"
			if !committed || (err == nil) != confirmed || writes != 1 || s.Alive() != confirmed || trace.Prepares != 1 || trace.Reads != 1 {
				t.Fatalf("commit/ack confusion: committed=%v err=%v writes=%d alive=%v trace=%+v", committed, err, writes, s.Alive(), trace)
			}
			want := gp.FinishSaveRequest{SessionID: trace.Open.SessionID, SaveID: trace.Prepare.SaveID, Outcome: "committed", SHA256: digest([]byte(editorPeerOutput))}
			if len(trace.Finishes) != 2 || trace.Finishes[0] != want || trace.Finishes[1] != want {
				t.Fatalf("acknowledgement retry changed transaction: %+v", trace.Finishes)
			}
		})
	}
}

func TestEditorEventTimeoutReconcilesOriginalOperation(t *testing.T) {
	h := adversarialHost(t)
	for _, mode := range []string{"applied", "rejected", "unknown"} {
		t.Run(mode, func(t *testing.T) {
			s := h.open(t, mode)
			view, err := s.View(t.Context(), "left")
			if err != nil {
				t.Fatal(err)
			}
			before := s.State()
			ctx, cancel := context.WithTimeout(t.Context(), 350*time.Millisecond)
			defer cancel()
			result, err := s.Event(ctx, gp.EventRequest{ViewID: "left", ViewVersion: view.ViewVersion, NodeID: "action", Type: "activate", OpID: "spoof", SessionID: "spoof"})
			h.waitFor(t, "canceled")
			trace := h.trace(t)
			wantPolls := 1
			if mode == "applied" {
				wantPolls = 2
			}
			if trace.Events != 1 || len(trace.Status) != wantPolls || trace.Event.OpID == "" || trace.Event.OpID == "spoof" || trace.Open.SessionID != trace.Event.SessionID {
				t.Fatalf("lost operation identity or replayed event: %+v", trace)
			}
			for _, status := range trace.Status {
				if status.SessionID != trace.Open.SessionID || status.OpID != trace.Event.OpID {
					t.Fatalf("queried a different operation: %+v", trace)
				}
			}
			if mode == "applied" {
				if err != nil || !s.Alive() || result.OpID != trace.Event.OpID || result.Refresh != "view" || result.Revision != 1 || result.State != s.State() || result.StateID != "edited" {
					t.Fatalf("pending edit not recovered: %+v %v", result, err)
				}
			} else if !errors.Is(err, context.DeadlineExceeded) || s.State() != before || s.Alive() != (mode == "rejected") {
				t.Fatalf("uncertain operation treated as retryable: state=%+v alive=%v err=%v", s.State(), s.Alive(), err)
			}
		})
	}
}

func TestEditorInterruptedReadNeverCommits(t *testing.T) {
	h := adversarialHost(t)
	for _, mode := range []string{"cancel", "restart"} {
		t.Run(mode, func(t *testing.T) {
			s := h.open(t, "pause-read")
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			type outcome struct {
				committed bool
				err       error
			}
			done := make(chan outcome, 1)
			writes := 0
			go func() {
				ok, err := s.Write(ctx, "save", func([]byte) error { writes++; return nil })
				done <- outcome{ok, err}
			}()
			h.waitFor(t, "reading")
			if mode == "cancel" {
				cancel()
				h.waitFor(t, "canceled")
			} else if err := h.peer.Stop(); err != nil {
				t.Fatal(err)
			}
			if got := <-done; got.committed || got.err == nil || writes != 0 {
				t.Fatalf("interrupted write: commits=%d result=%+v", writes, got)
			}
			if mode == "cancel" {
				trace := h.trace(t)
				if !s.Alive() || len(trace.Finishes) != 1 || trace.Finishes[0].Outcome != "aborted" {
					t.Fatalf("canceled output leaked: %+v", trace)
				}
				return
			}
			fresh := h.open(t, "fresh")
			if ok, err := s.Write(t.Context(), "save", func([]byte) error { writes++; return nil }); ok || err == nil || writes != 0 {
				t.Fatalf("old process wrote: %v %v", ok, err)
			}
			if trace := h.trace(t); !fresh.Alive() || trace.Prepares != 0 || len(trace.Finishes) != 0 {
				t.Fatalf("stale requests reached new process: %+v", trace)
			}
		})
	}
}

func TestEditorRejectsInvalidStartupAndViews(t *testing.T) {
	h := adversarialHost(t)
	for _, mode := range []string{"wrong-next", "initial-revision", "missing-load-offset", "missing-load-revision"} {
		t.Run(mode, func(t *testing.T) {
			s, err := h.manager.OpenEditor(t.Context(), h.ref, mode+".properties", nil, false)
			if err == nil || s != nil {
				t.Fatalf("accepted %s", mode)
			}
		})
	}
	for _, mode := range []string{"bogus-control", "wrong-revision", "first-version", "missing-view-revision"} {
		t.Run(mode, func(t *testing.T) {
			s := h.open(t, mode)
			before := s.State()
			if _, err := s.View(t.Context(), "left"); err == nil {
				t.Fatal("accepted invalid initial view")
			}
			if _, err := s.Event(t.Context(), gp.EventRequest{ViewID: "left", ViewVersion: 1, NodeID: "action", Type: "activate"}); err == nil {
				t.Fatal("invalid view remained interactive")
			}
			trace := h.trace(t)
			if trace.Open.Source.Name != mode+".properties" || strings.Contains(trace.Open.Source.DocumentID, "hidden") || trace.Events != 0 || s.State() != before {
				t.Fatalf("path disclosed or invalid view changed state: %+v", trace)
			}
		})
	}
}
