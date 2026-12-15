package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"gode/internal/lsp"
)

func TestBackgroundCheckpointWriteSet(t *testing.T) {
	root := t.TempDir()
	eng, err := New(root, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	if err := os.Mkdir(filepath.Join(root, "sub"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"sub/task.txt", "chat.txt", "third.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("original"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	task := eng.BeginTaskCheckpoint("task", "bg", "task")
	ctx := WithCheckpointTurn(context.Background(), task)
	user := context.Background()
	if _, err := eng.EditFile(ctx, EditRequest{Path: "sub/task.txt", FullFile: true, NewText: "background"}); err != nil {
		t.Fatal(err)
	}
	chat := eng.BeginCheckpointTurn("foreground", "fg", "chat")
	if _, err := eng.RestoreToCheckpoint(task); err == nil || !eng.HasCheckpoint(task) {
		t.Fatal("restore released an active task's file ownership")
	}
	if err := eng.SaveFile(user, "sub/task.txt"); err == nil {
		t.Fatal("saved another turn's buffer")
	}
	if err := eng.DeleteWorkspacePath(user, "sub"); err == nil {
		t.Fatal("deleted parent of a task-owned file")
	}
	if _, err := eng.RenameWorkspacePath(user, "third.txt", "sub/task.txt"); err == nil {
		t.Fatal("renamed over task file")
	}
	edits := func(names ...string) *lsp.WorkspaceEdit {
		edit := &lsp.WorkspaceEdit{Changes: map[string][]lsp.TextEdit{}}
		for _, name := range names {
			edit.Changes[lsp.PathToURI(filepath.Join(root, name))] = []lsp.TextEdit{{NewText: "inserted"}}
		}
		return edit
	}
	if _, err := eng.ApplyWorkspaceEdit(user, edits("chat.txt", "sub/task.txt")); err == nil {
		t.Fatal("expected workspace edit conflict")
	}
	if got, _ := os.ReadFile(filepath.Join(root, "chat.txt")); string(got) != "original" {
		t.Fatal("applied part of a conflicting edit")
	}
	if len(eng.ListCheckpoints("foreground")[0].Files) != 0 {
		t.Fatal("rejected edits captured the wrong snapshot")
	}
	if _, err := eng.ApplyWorkspaceEdit(ctx, edits("third.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.CreateWorkspaceFile(ctx, "added.txt", "sample"); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.EditFile(user, EditRequest{Path: "chat.txt", FullFile: true, NewText: "interactive"}); err != nil {
		t.Fatal(err)
	}
	eng.EndCheckpointTurn(task)
	if _, err := eng.EditFile(ctx, EditRequest{Path: "chat.txt", FullFile: true, NewText: "late"}); err == nil {
		t.Fatal("late edit allowed")
	}
	if r, err := eng.ReadFile(user, "chat.txt", 0, 0); err != nil || r.Content != "interactive" {
		t.Fatalf("lost chat edit: %v %v", r, err)
	}
	eng.EndCheckpointTurn(chat)
	if paths, err := eng.RestoreToCheckpoint(task); err != nil || len(paths) != 3 {
		t.Fatalf("wrong task scope: %v %v", paths, err)
	}
	if _, err := os.Stat(filepath.Join(root, "added.txt")); !os.IsNotExist(err) {
		t.Fatal("task-created file survived rollback")
	}
	if r, err := eng.ReadFile(user, "chat.txt", 0, 0); err != nil || r.Content != "interactive" {
		t.Fatal("restoring scheduled edits overwrote chat")
	}
}

func TestActiveBackgroundCheckpointRetained(t *testing.T) {
	eng, err := New(t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	task := eng.BeginTaskCheckpoint("task", "long", "background")
	for i := 0; i < maxStoredCheckpoints+2; i++ {
		id := eng.BeginCheckpointTurn("chat", fmt.Sprint(i), "")
		eng.EndCheckpointTurn(id)
	}
	ctx := WithCheckpointTurn(context.Background(), task)
	if _, err := eng.CreateWorkspaceFile(ctx, "note.txt", "background"); err != nil {
		t.Fatal(err)
	}
	eng.EndCheckpointTurn(task)
	if !eng.HasCheckpoint(task) {
		t.Fatal("active background history lost")
	}
}

func TestBackgroundCheckpointOlderRestoreBlocked(t *testing.T) {
	eng, err := New(t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	task := eng.BeginTaskCheckpoint("task", "long", "background")
	ctx := WithCheckpointTurn(context.Background(), task)
	if _, err := eng.CreateWorkspaceFile(ctx, "note.txt", "background"); err != nil {
		t.Fatal(err)
	}
	eng.EndCheckpointTurn(task)
	chat := eng.BeginCheckpointTurn("chat", "chat-turn", "reply")
	if _, err := eng.EditFile(context.Background(), EditRequest{Path: "note.txt", FullFile: true, NewText: "foreground"}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.RestoreToCheckpoint(task); err == nil {
		t.Fatal("early restore would discard active chat changes")
	}
	eng.EndCheckpointTurn(chat)
	if _, err := eng.RestoreToCheckpoint(task); err == nil {
		t.Fatal("early restore would discard newer chat changes")
	}
	if !eng.HasCheckpoint(task) {
		t.Fatal("conflicting restore discarded checkpoint")
	}
	if _, err := eng.RestoreToCheckpoint(chat); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.RestoreToCheckpoint(task); err != nil {
		t.Fatal(err)
	}
}
