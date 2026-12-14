package ai

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRenameSessionSaveError(t *testing.T) {
	root := t.TempDir()
	bad := filepath.Join(root, "not-a-directory")
	if err := os.WriteFile(bad, nil, 0600); err != nil {
		t.Fatal(err)
	}
	m := NewManager(nil, NewSessionStore(bad), nil)
	defer m.Close()
	s := NewDraftSession(root, "local", BackendClaudeCLI, "", ModeAsk, ApprovalReadOnly)
	s.Title = "Before"
	s.Messages = []Message{{Role: "user", Text: "hello"}}
	m.PutSession(s)
	if err := m.RenameSession(root, s.ID, "After"); err == nil {
		t.Fatal("missing save error")
	}
	if got, _, _, _ := m.SnapshotSession(s.ID); got.Title != "Before" {
		t.Fatal("failed rename changed the visible title")
	}
}
