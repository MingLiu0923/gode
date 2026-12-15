package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

type commandOwnerKey struct{}

func startTestCommand(c *Client, ctx context.Context, owner string) <-chan error {
	done := make(chan error, 1)
	go func() {
		done <- c.ExecuteCommand(context.WithValue(ctx, commandOwnerKey{}, owner), Command{Command: owner})
	}()
	return done
}

func nextCommandMessage(t *testing.T, h *pipeHarness) rpcMessage {
	t.Helper()
	msgs := make(chan rpcMessage, 1)
	go func() {
		msg, _, _ := h.readFromClient()
		msgs <- msg
	}()
	select {
	case msg := <-msgs:
		return msg
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for client message")
		return rpcMessage{}
	}
}

func sendTestEdit(t *testing.T, h *pipeHarness, wantApplied bool) {
	t.Helper()
	if err := h.sendToClient(map[string]any{
		"jsonrpc": "2.0", "id": "edit", "method": "workspace/applyEdit", "params": ApplyWorkspaceEditParams{},
	}); err != nil {
		t.Fatal(err)
	}
	res := nextCommandMessage(t, h)
	var applied ApplyWorkspaceEditResult
	if json.Unmarshal(res.Result, &applied) != nil || applied.Applied != wantApplied {
		t.Fatalf("applyEdit response = %s, want applied=%t", res.Result, wantApplied)
	}
}

func TestExecuteCommandOwnsApplyEdit(t *testing.T) {
	h := newPipeHarness(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	owners := make(chan any, 3)
	h.client.SetApplyEditContextHandler(func(ctx context.Context, _ WorkspaceEdit) error {
		owners <- ctx.Value(commandOwnerKey{})
		return nil
	})

	task := startTestCommand(h.client, ctx, "scheduled")
	first := nextCommandMessage(t, h)
	if first.Method != "workspace/executeCommand" {
		t.Fatalf("unexpected command: %s", first.Method)
	}
	chat := startTestCommand(h.client, ctx, "chat")
	sendTestEdit(t, h, true)
	if owner := <-owners; owner != "scheduled" {
		t.Fatalf("scheduled edit attributed to %v", owner)
	}
	if err := h.replyResult(first.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err := <-task; err != nil {
		t.Fatal(err)
	}
	second := nextCommandMessage(t, h)
	if second.Method != "workspace/executeCommand" {
		t.Fatalf("unexpected command: %s", second.Method)
	}
	sendTestEdit(t, h, true)
	if owner := <-owners; owner != "chat" {
		t.Fatalf("chat edit attributed to %v", owner)
	}
	if err := h.replyResult(second.ID, nil); err != nil {
		t.Fatal(err)
	}
	sendTestEdit(t, h, true)
	if owner := <-owners; owner != nil {
		t.Fatalf("unrelated edit inherited command %v", owner)
	}
	if err := <-chat; err != nil {
		t.Fatal(err)
	}
}

func TestExecuteCommandCancellationRejectsLateEdits(t *testing.T) {
	h := newPipeHarness(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h.client.SetApplyEditHandler(func(WorkspaceEdit) error { return nil })
	task := startTestCommand(h.client, ctx, "scheduled")
	command := nextCommandMessage(t, h)

	waitCtx, stopWaiting := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer stopWaiting()
	select {
	case err := <-startTestCommand(h.client, waitCtx, "queued"):
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("queued command = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("queued command ignored cancellation")
	}
	cancel()
	if err := <-task; !errors.Is(err, context.Canceled) {
		t.Fatalf("scheduled command = %v", err)
	}
	if got := nextCommandMessage(t, h); got.Method != "$/cancelRequest" {
		t.Fatalf("expected cancellation, got %q", got.Method)
	}
	sendTestEdit(t, h, false)
	if err := h.replyResult(command.ID, nil); err != nil {
		t.Fatal(err)
	}
	sendTestEdit(t, h, true)
}
