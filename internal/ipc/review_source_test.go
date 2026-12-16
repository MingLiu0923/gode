package ipc

import (
	"gode/internal/engine"
	"testing"
)

func TestIPCReviewSource(t *testing.T) {
	root := t.TempDir()
	e, err := engine.New(root, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	srv, err := Listen(root, e)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	client, err := Dial(root)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	a := e.BeginCheckpointTurn("chat-a", "", "owner")
	e.BindReviewSource(a, "process-a")
	b := e.BeginCheckpointTurn("chat-b", "", "foreground")
	defer e.EndCheckpointTurn(a)
	defer e.EndCheckpointTurn(b)
	if _, err := client.CreateWorkspaceFile(engine.WithReviewSource(t.Context(), "process-a"), "a.txt", "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.CreateWorkspaceFile(t.Context(), "external.txt", "external"); err != nil {
		t.Fatal(err)
	}
	if len(e.AgentEditedReviewsForSession("chat-a")) != 1 || len(e.AgentEditedReviewsForSession("chat-b")) != 0 || e.PendingReviewCount() != 2 {
		t.Fatal("stdio MCP edit lost its source on IPC")
	}
}
