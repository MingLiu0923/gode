package ipc

import (
	"context"
	"errors"
	"net"
	"os"
	"testing"
	"time"

	"gode/internal/engine"
)

type waitingApproval struct {
	engine.Service
	started  chan struct{}
	canceled chan struct{}
}

func (s *waitingApproval) RequestMCPPermission(ctx context.Context, tool, risk, args string) error {
	close(s.started)
	<-ctx.Done()
	close(s.canceled)
	return ctx.Err()
}

func TestAttachedIPCUsesCallDeadlineAndPropagatesCancellation(t *testing.T) {
	root := t.TempDir()
	svc := &waitingApproval{started: make(chan struct{}), canceled: make(chan struct{})}
	server, err := Listen(root, svc)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	c, err := DialAttached(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if c.httpCli.Timeout != 0 {
		t.Fatalf("fixed timeout truncates pending approvals: %v", c.httpCli.Timeout)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- c.RequestMCPPermission(ctx, "editor_edit", "write", "{}") }()
	select {
	case <-svc.started:
	case <-time.After(3 * time.Second):
		t.Fatal("server never received request")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	select {
	case <-svc.canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("server approval outlived cancellation")
	}
}
func TestRemoveStaleSocketPreservesLiveAndRegularFiles(t *testing.T) {
	root := t.TempDir()
	path := SocketPath(root)
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ln.SetUnlinkOnClose(false)
	t.Cleanup(func() { _ = ln.Close(); _ = os.Remove(path) })
	if err := RemoveStaleSocket(root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("live socket removed: %v", err)
	}
	_ = ln.Close()
	if err := RemoveStaleSocket(root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale socket remains: %v", err)
	}
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := RemoveStaleSocket(root); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "keep" {
		t.Fatal("removed unrelated non-socket")
	}
}

func TestServerCloseWithUnusedConnection(t *testing.T) {
	root := t.TempDir()
	srv, err := Listen(root, &waitingApproval{})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	// A transport may open a second socket and then reuse the first
	// connection for its RPC. The unused socket never sends a header.
	spare, err := net.Dial("unix", srv.SocketPath())
	if err != nil {
		t.Fatal(err)
	}
	defer spare.Close()
	// A later health request confirms the server accepted the spare.
	client, err := DialAttached(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := srv.Close(); err != nil {
		t.Fatalf("unused connection prevented shutdown: %v", err)
	}
}

func TestServerCloseCancelsAcceptedTaskCalls(t *testing.T) {
	root := t.TempDir()
	svc := &waitingApproval{started: make(chan struct{}), canceled: make(chan struct{})}
	srv, err := Listen(root, svc)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	c, err := DialAttached(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	result := make(chan error, 1)
	go func() { result <- c.RequestMCPPermission(context.Background(), "edit", "write", "{}") }()
	select {
	case <-svc.started:
	case <-time.After(3 * time.Second):
		t.Fatal("operation did not start")
	}
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-svc.canceled:
	default:
		t.Fatal("handler outlived the workspace")
	}
	if err := <-result; err == nil {
		t.Fatal("cancelled call returned success")
	}
}
