package ipc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"gode/internal/engine"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestIsTransportErrorClassification(t *testing.T) {
	transportErrs := []error{
		io.EOF,
		io.ErrUnexpectedEOF,
		io.ErrClosedPipe,
		os.ErrClosed,
		net.ErrClosed,
		syscall.EPIPE,
		syscall.ECONNRESET,
		syscall.ECONNREFUSED,
		fmt.Errorf("dial unix: %w", syscall.ECONNREFUSED),
		&net.OpError{Op: "read", Net: "unix", Err: syscall.ECONNRESET},
	}
	for _, err := range transportErrs {
		if !isTransportError(err) {
			t.Errorf("expected isTransportError(%v) == true", err)
		}
	}

	domainErrs := []error{
		nil,
		context.Canceled,
		errors.New("MCP tool edit denied by user"),
		errors.New("old_text not found in main.go"),
		errors.New("permission request timed out"),
		errors.New("no active debug session"),
	}
	for _, err := range domainErrs {
		if isTransportError(err) {
			t.Errorf("expected isTransportError(%v) == false", err)
		}
	}
}

func TestAutoAttachDoesNotDetachOnDomainErrors(t *testing.T) {
	ws := t.TempDir()
	fallbackEng, err := engine.New(ws, "headless")
	if err != nil {
		t.Fatalf("engine.New fallback: %v", err)
	}
	defer fallbackEng.Close()

	// Simulate an attached GUI IPC client whose transport first returns domain
	// JSON-RPC errors (e.g. user clicked Deny on MCP permission, or file not
	// found) and later simulates a real socket disconnect (ECONNRESET).
	var mode atomic.Int32 // 0=permission denied, 1=domain error, 2=socket broken
	fakeGUI := &Client{
		sockPath: "/tmp/fake-gode.sock",
		httpCli: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				switch mode.Load() {
				case 0:
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     make(http.Header),
						Body:       io.NopCloser(strings.NewReader(`{"error":"MCP edit denied by user"}`)),
					}, nil
				case 1:
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     make(http.Header),
						Body:       io.NopCloser(strings.NewReader(`{"error":"old_text not found in main.go"}`)),
					}, nil
				default:
					return nil, &net.OpError{Op: "read", Net: "unix", Err: syscall.ECONNRESET}
				}
			}),
		},
	}

	auto := &AutoAttachService{
		rootDir:  ws,
		fallback: fallbackEng,
		gui:      fakeGUI,
	}
	defer auto.Close()

	if !auto.Attached() {
		t.Fatalf("expected AutoAttachService to start attached")
	}

	// 1. Permission denied from GUI -> returns error, MUST stay attached.
	mode.Store(0)
	if err := auto.RequestMCPPermission(context.Background(), "editor_edit", "write", `{"path":"a.go"}`); err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("expected permission denied error, got %v", err)
	}
	if !auto.Attached() {
		t.Fatalf("AutoAttachService must NOT detach on GUI permission denial")
	}

	// 2. Domain error from GUI EditFile -> returns error, MUST stay attached.
	mode.Store(1)
	if _, err := auto.EditFile(context.Background(), engine.EditRequest{Path: "main.go", OldText: "missing", NewText: "x"}); err == nil {
		t.Fatalf("expected domain edit error")
	}
	if !auto.Attached() {
		t.Fatalf("AutoAttachService must NOT detach on GUI domain error")
	}

	// 3. Transport error (ECONNRESET) -> MUST detach cleanly.
	mode.Store(2)
	if _, err := auto.ActiveContext(context.Background()); err == nil {
		t.Fatalf("expected transport error on disconnected GUI socket")
	}
	if auto.Attached() {
		t.Fatalf("expected AutoAttachService to detach on transport/connection error")
	}
}
