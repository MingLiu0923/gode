package plugins

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"gode/pkg/godeplugin"
)

// Use the real transport with a deliberately non-SDK peer. The SDK never
// generates ambiguous frames or requests directed at the host.
func TestHelperExtensionPeer(t *testing.T) {
	mode := os.Getenv("GODE_TEST_EXTENSION_PEER")
	if mode == "" {
		return
	}
	send := func(frame map[string]any) {
		frame["jsonrpc"] = "2.0"
		if err := godeplugin.WriteMessage(os.Stdout, frame); err != nil {
			os.Exit(2)
		}
	}
	br := bufio.NewReader(os.Stdin)
	for {
		raw, err := godeplugin.ReadMessage(br)
		var req godeplugin.RPCMessage
		if err != nil || json.Unmarshal(raw, &req) != nil {
			os.Exit(2)
		}
		result := map[string]any{"ok": true}
		switch req.Method {
		case godeplugin.MethodInitialize:
			result = map[string]any{"protocolVersion": 1, "statusText": "initialized"}
			switch mode {
			case "unsupported":
				result["protocolVersion"] = 2
			case "modern", "no-version":
				result["capabilities"] = []string{"surface/1", "ui.grid/2", "editor/1", "editor/1"}
				if mode == "no-version" {
					delete(result, "protocolVersion")
				}
			}
		case godeplugin.MethodShutdown:
			if mode == "retire" {
				if err := os.WriteFile("shutdown", nil, 0600); err != nil {
					os.Exit(2)
				}
			}
		case godeplugin.MethodMCPListTools:
			result["tools"] = []any{map[string]any{"name": "example", "inputSchema": map[string]string{"type": "object"}}}
		case "notifications":
			send(map[string]any{"method": "host/unknown", "params": map[string]any{}})
			send(map[string]any{"method": "host/notify", "params": "invalid"})
			send(map[string]any{"method": "host/persistState", "params": nil})
			send(map[string]any{"method": "host/notify", "params": map[string]string{"message": "hello"}})
			send(map[string]any{"method": "host/persistState", "params": map[string]any{"statusText": "ready", "connected": true}})
		case "hold":
			send(map[string]any{"method": "host/notify", "params": map[string]string{"message": "hold"}})
		case "record":
			if err := os.WriteFile("received", nil, 0600); err != nil {
				os.Exit(2)
			}
		case "unsupported":
			send(map[string]any{"id": req.ID, "error": map[string]any{"code": -32040, "message": "unsupported"}})
			continue
		case "empty":
			result = nil
		case "environment":
			_, result["inheritedMarker"] = os.LookupEnv("GODE_TEST_PRIVATE_LAUNCH_MARKER")
		case "probe":
			var invalid map[string]any
			if json.Unmarshal(req.Params, &invalid) != nil {
				os.Exit(2)
			}
			invalid["id"] = req.ID
			send(invalid)
		}
		send(map[string]any{"id": req.ID, "result": result})
		if req.Method == godeplugin.MethodShutdown {
			os.Exit(0)
		}
	}
}

func TestExtensionProcessEnvironment(t *testing.T) {
	t.Setenv("GODE_TEST_PRIVATE_LAUNCH_MARKER", "fixture")
	for _, extended := range []bool{true, false} {
		p := extensionPeer(t, "modern")
		if extended {
			p.Manifest.Contributes.Editors = []godeplugin.EditorContribution{{ID: "form"}}
		}
		var got struct{ InheritedMarker bool }
		if err := p.Call(t.Context(), "environment", nil, &got); err != nil {
			t.Fatal(err)
		}
		if got.InheritedMarker == extended {
			t.Errorf("extended=%t, inherited marker=%t", extended, got.InheritedMarker)
		}
	}
}

func TestInstanceScopesCapabilitiesToHandshake(t *testing.T) {
	host := []string{"surface/1", "ui.grid/1", "editor/1"}
	for _, tc := range []struct {
		mode        string
		offer, want []string
	}{
		{"modern", host, []string{"editor/1", "surface/1"}},
		{"modern", nil, nil},
		{"no-version", host, nil},
		{"v1", host, nil},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			p := extensionPeer(t, tc.mode)
			p.initParamsFn = func() godeplugin.InitParams {
				return godeplugin.InitParams{ProtocolVersion: 1, HostCapabilities: tc.offer}
			}
			if err := p.EnsureStarted(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := p.Capabilities(); !slices.Equal(got, tc.want) {
				t.Fatalf("negotiated %v, want %v", got, tc.want)
			} else if len(got) != 0 {
				got[0] = "changed/1"
				if !slices.Equal(p.Capabilities(), tc.want) {
					t.Fatal("caller changed the live capability set")
				}
			}
			if err := p.Stop(); err != nil {
				t.Fatal(err)
			}
			if got := p.Capabilities(); len(got) != 0 {
				t.Fatalf("stopped instance retained %v", got)
			}
		})
	}
}

func TestInstanceToolSchemasAreIndependent(t *testing.T) {
	p := extensionPeer(t, "modern")
	// Mutating either the first RPC result or a cached response must not
	// change the declaration returned by the next lookup.
	for i := range 3 {
		tools, err := p.ListMCPTools(t.Context())
		if err != nil || len(tools) != 1 || string(tools[0].InputSchema) != `{"type":"object"}` {
			t.Fatalf("lookup %d: tools=%v err=%v", i, tools, err)
		}
		tools[0].InputSchema[0] = '!'
	}
}

func TestInstanceQueuedNotificationsStayWithTheirProcess(t *testing.T) {
	for _, action := range []string{"synchronous", "deliver", "restart", "retire"} {
		t.Run(action, func(t *testing.T) {
			p := extensionPeer(t, "modern")
			var queue []func()
			if action != "synchronous" {
				p.postNotification = func(deliver func()) { queue = append(queue, deliver) }
			}
			var got []string
			p.onNotify = func(_ string, n godeplugin.HostNotifyParams) { got = append(got, n.Message) }
			p.SetPersistStateHandler(func(_ string, st godeplugin.HostPersistStateParams) {
				got = append(got, st.StatusText)
			})
			// The peer sends all notifications before the response, which
			// synchronizes the read loop and this test without a timer.
			if err := p.Call(t.Context(), "notifications", nil, nil); err != nil {
				t.Fatal(err)
			}
			if action != "synchronous" {
				if status, connected := p.StatusInfo(); len(queue) != 2 || len(got) != 0 || status != "initialized" || connected {
					t.Fatalf("before delivery: queued=%d callbacks=%v status=%q connected=%v", len(queue), got, status, connected)
				}
			}
			switch action {
			case "restart":
				if err := p.Stop(); err != nil {
					t.Fatal(err)
				}
				if err := p.EnsureStarted(t.Context()); err != nil {
					t.Fatal(err)
				}
			case "retire":
				p.retire()
			}
			for _, deliver := range queue {
				deliver()
			}
			status, connected := p.StatusInfo()
			if action == "deliver" || action == "synchronous" {
				if !slices.Equal(got, []string{"hello", "ready"}) || status != "ready" || !connected {
					t.Fatalf("lost valid notifications: callbacks=%v status=%q connected=%v", got, status, connected)
				}
			} else if len(got) != 0 || status != "initialized" || connected {
				t.Fatalf("applied stale notifications: callbacks=%v status=%q connected=%v", got, status, connected)
			}
		})
	}
}

func TestInstanceRetirementAndAuthorization(t *testing.T) {
	p := extensionPeer(t, "retire")
	denied := errors.New("denied")
	authorized := false
	p.authorizeStart = func() error {
		_, _ = p.State() // A manager hook can inspect this instance.
		if !authorized {
			return denied
		}
		return nil
	}
	for range 3 {
		if err := p.EnsureStarted(t.Context()); !errors.Is(err, denied) {
			t.Fatalf("denied start: %v", err)
		}
	}
	authorized = true
	if err := p.EnsureStarted(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := p.ListMCPTools(t.Context()); err != nil {
		t.Fatal(err)
	}
	authorized = false
	if err := p.Call(t.Context(), "probe", struct{}{}, nil); !errors.Is(err, denied) {
		t.Fatalf("revoked access to running instance: %v", err)
	}
	if err := p.PushConfig(t.Context(), nil, nil); !errors.Is(err, denied) {
		t.Errorf("revoked config update: %v", err)
	}
	authorized = true
	p.retire()
	if err := p.Call(t.Context(), "probe", struct{}{}, nil); err == nil {
		t.Error("retired instance accepted another RPC")
	}
	if _, err := p.ListMCPTools(t.Context()); err == nil {
		t.Error("retired instance served its cached tools")
	}
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(p.Dir, "shutdown")); err != nil {
		t.Errorf("retirement blocked graceful shutdown: %v", err)
	}
	if err := p.EnsureStarted(t.Context()); err == nil {
		t.Error("retired instance restarted")
	}
}

func extensionPeer(t *testing.T, mode string) *Instance {
	t.Helper()
	p := NewInstance(godeplugin.Manifest{
		ID: "test.extensions", Runtime: godeplugin.RuntimeSpec{Kind: "stdio-rpc"},
	}, t.TempDir(), SourceDev, nil, nil)
	p.SetTestCommand(os.Args[0], []string{"-test.run=^TestHelperExtensionPeer$"}, []string{"GODE_TEST_EXTENSION_PEER=" + mode})
	t.Cleanup(func() { _ = p.Stop() })
	return p
}

func TestInstanceRejectsUnsupportedHandshake(t *testing.T) {
	p := extensionPeer(t, "unsupported")
	if err := p.EnsureStarted(t.Context()); err == nil {
		t.Fatal("plugin with unsupported protocol completed initialization")
	}
	if state, _ := p.State(); state != StateStopped {
		t.Fatalf("state after rejected initialization = %s", state)
	}
}

func TestInstanceRejectsAmbiguousRPCFrames(t *testing.T) {
	p := extensionPeer(t, "probe")
	for _, invalid := range []string{
		`{"method":"host/notify","params":{"message":"unexpected request"}}`,
		`{"method":"host/persistState","result":{"ok":false}}`,
		`{"method":"","result":{"ok":false}}`,
		`{"result":{"ok":false},"error":null}`,
		`{"error":{"message":"missing code"}}`,
		`{"error":{"code":-32600}}`,
		`{"result":false,"error":{"code":-32600,"message":"both fields"}}`,
		`{}`,
	} {
		var reply struct{ OK bool }
		if err := p.Call(t.Context(), "probe", json.RawMessage(invalid), &reply); err != nil || !reply.OK {
			t.Errorf("invalid frame %s consumed pending reply: ok=%t err=%v", invalid, reply.OK, err)
		}
	}
	var rpcErr *godeplugin.RPCError
	if err := p.Call(t.Context(), "unsupported", nil, nil); !errors.As(err, &rpcErr) || rpcErr.Code != -32040 {
		t.Fatalf("valid RPC error lost: %v", err)
	}
	if err := p.Call(t.Context(), "empty", nil, nil); err != nil {
		t.Fatalf("valid null result rejected: %v", err)
	}
}

type retiringParams struct{ p *Instance }

func (params retiringParams) MarshalJSON() ([]byte, error) {
	params.p.retire()
	return []byte("{}"), nil
}

func TestInstanceRetirementBeforeWrite(t *testing.T) {
	p := extensionPeer(t, "retire")
	if err := p.Call(t.Context(), "record", retiringParams{p}, nil); err == nil {
		t.Fatal("accepted request after retirement")
	}
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(p.Dir, "received")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("sent a request to a retired process: %v", err)
	}
}

type extensionReplyDecoder func() error

func (decode extensionReplyDecoder) UnmarshalJSON([]byte) error { return decode() }

func TestInstanceRejectsReplyWhenProcessRestartsDuringDecode(t *testing.T) {
	p := extensionPeer(t, "modern")
	restarted := false
	// Hold completion after routing a valid response to its pending request.
	// A replacement process must not inherit this response's side effects.
	reply := extensionReplyDecoder(func() error {
		if err := p.Stop(); err != nil {
			return err
		}
		err := p.EnsureStarted(t.Context())
		restarted = err == nil
		return err
	})
	if err := p.Call(t.Context(), "decode", nil, &reply); !restarted || err == nil {
		t.Fatalf("restarted=%v, stale response error=%v", restarted, err)
	}
}

func TestInstanceDiscardsOldProcessMessagesAndExit(t *testing.T) {
	p := extensionPeer(t, "modern")
	held, release := make(chan struct{}), make(chan struct{})
	var notified, persisted bool
	p.onNotify = func(_ string, n godeplugin.HostNotifyParams) {
		if n.Message == "hold" {
			close(held)
			<-release
			return
		}
		notified = true
	}
	p.SetPersistStateHandler(func(_ string, _ godeplugin.HostPersistStateParams) { persisted = true })
	done := make(chan error, 1)
	var reply struct{ OK bool }
	go func() { done <- p.Call(t.Context(), "hold", nil, &reply) }()
	select {
	case <-held:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("current process did not reach the notification barrier")
	}

	// Replay a delayed stream from a different process while the real
	// process has a pending call. Its final Wait error must be ignored too.
	var old bytes.Buffer
	for _, msg := range []map[string]any{
		{"method": "host/notify", "params": map[string]string{"message": "stale"}},
		{"method": "host/persistState", "params": map[string]string{"statusText": "stale"}},
		{"id": p.nextID.Load(), "result": map[string]bool{"ok": false}},
	} {
		msg["jsonrpc"] = "2.0"
		if err := godeplugin.WriteMessage(&old, msg); err != nil {
			close(release)
			t.Fatal(err)
		}
	}
	stderrDone := make(chan struct{})
	close(stderrDone)
	p.readLoop(&old, nil, &exec.Cmd{}, stderrDone, make(chan struct{}))
	close(release)
	if err := <-done; err != nil || !reply.OK {
		t.Errorf("stale stream consumed current call: ok=%v err=%v", reply.OK, err)
	}
	if status, _ := p.StatusInfo(); status != "initialized" || notified || persisted {
		t.Errorf("stale notifications applied: status=%q notified=%v persisted=%v", status, notified, persisted)
	}
	if state, _ := p.State(); state != StateRunning {
		t.Errorf("stale exit changed current state to %s", state)
	}
}
