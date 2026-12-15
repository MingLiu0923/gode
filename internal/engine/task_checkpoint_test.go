package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"gode/internal/lsp"
)

func TestFormatCheckpointOnlyRestoresChangedFiles(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		".editorconfig": "root = true\n[*.js]\ntrim_trailing_whitespace = true\n",
		"asset.bin":     "hello\x00world",
		"clean.js":      "const x = 1;\n",
		"dirty.js":      "const x = 2;   \n",
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	e, err := New(root, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	e.SetFormatterConfig(FormatterConfig{Formatters: map[string]string{"web": "none"}})
	id := e.BeginTaskCheckpoint("schedule", "format", "")
	ctx := WithCheckpointTurn(context.Background(), id)
	if _, err := e.FormatFile(ctx, "asset.bin"); err == nil {
		t.Fatal("binary formatting should be rejected")
	}
	for _, name := range []string{"clean.js", "dirty.js"} {
		if _, err := e.FormatFile(ctx, name); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := e.ReadFile(ctx, "dirty.js", 0, 0); err != nil || got.Content != "const x = 2;\n" {
		t.Fatalf("expected trailing spaces to be removed: %+v %v", got, err)
	}
	if err := e.SaveFile(ctx, "dirty.js"); err != nil {
		t.Fatal(err)
	}
	e.EndCheckpointTurn(id)
	restored, err := e.RestoreToCheckpoint(id)
	if err != nil || len(restored) != 1 || restored[0] != "dirty.js" {
		t.Errorf("only the changed file belongs to the checkpoint, restored %v, err %v", restored, err)
	}
	for name, want := range files {
		if got, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(got) != want {
			t.Errorf("%s changed after restore: got %q, want %q, err %v", name, got, want, err)
		}
	}
}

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

func TestBackgroundCheckpointPendingEditsSurviveChatRestore(t *testing.T) {
	for _, save := range []string{"buffer", "edit-and-save", "separate-save"} {
		t.Run(save, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "note.txt")
			const original = "original\r\n"
			if err := os.WriteFile(path, []byte(original), 0600); err != nil {
				t.Fatal(err)
			}
			e, err := New(root, "test")
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()

			task := e.BeginTaskCheckpoint("task", "bg", "")
			chat := e.BeginCheckpointTurn("chat", "fg", "")
			ctx := context.Background()
			if _, err := e.EditFile(WithCheckpointTurn(ctx, task), EditRequest{Path: path, FullFile: true, NewText: "pending"}); err != nil {
				t.Fatal(err)
			}
			e.EndCheckpointTurn(task)
			if _, err := e.EditFile(ctx, EditRequest{Path: path, FullFile: true, NewText: "chat", Save: save == "edit-and-save"}); err != nil {
				t.Fatal(err)
			}
			if save == "separate-save" {
				if err := e.SaveFile(ctx, path); err != nil {
					t.Fatal(err)
				}
			}
			e.EndCheckpointTurn(chat)
			if _, err := e.RestoreToCheckpoint(chat); err != nil {
				t.Fatal(err)
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != original {
				t.Errorf("saved file after chat rollback: %q, %v", data, err)
			}
			doc, err := e.GetOrOpenDocument(path)
			if err != nil || doc.Buffer.String() != "pending" || !doc.Buffer.Modified() || doc.Original.String() != "original\n" {
				t.Errorf("lost task buffer or disk baseline: %v", err)
			}
			if !e.IsAgentEdited(path) || len(e.AgentFileHunks(path)) == 0 {
				t.Error("lost earlier task's pending review")
			}
			if _, err := e.RestoreToCheckpoint(task); err != nil || e.IsAgentEdited(path) {
				t.Errorf("task rollback: %v", err)
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != original {
				t.Errorf("task rollback changed file bytes: %q, %v", data, err)
			}
		})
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

func TestCheckpointRestoreKeepsNewerDiskChanges(t *testing.T) {
	for _, op := range []string{"save", "create", "refactor"} {
		t.Run(op, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "file.txt")
			if op != "create" {
				if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			e, err := New(root, "test")
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			ctx := context.Background()
			id := e.BeginCheckpointTurn("chat", "save", "")
			if _, err := e.CreateWorkspaceFile(ctx, "another.txt", "unchanged"); err != nil {
				t.Fatal(err)
			}
			switch op {
			case "save":
				_, err = e.EditFile(ctx, EditRequest{Path: path, FullFile: true, NewText: "chat", Save: true})
			case "create":
				_, err = e.CreateWorkspaceFile(ctx, path, "chat")
			case "refactor":
				_, err = e.ApplyWorkspaceEdit(ctx, &lsp.WorkspaceEdit{Changes: map[string][]lsp.TextEdit{
					lsp.PathToURI(path): {{NewText: "chat"}},
				}})
			}
			if err != nil {
				t.Fatal(err)
			}
			e.EndCheckpointTurn(id)
			if err := os.WriteFile(path, []byte("newer"), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := e.RestoreToCheckpoint(id); err == nil || !e.HasCheckpoint(id) {
				t.Fatal("expected a restore conflict preserving the checkpoint")
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != "newer" {
				t.Fatalf("overwrote newer content %q: %v", got, err)
			}
			if _, err := os.Stat(filepath.Join(root, "another.txt")); err != nil {
				t.Fatal("partially restored a conflicting checkpoint")
			}
		})
	}
}
