package ui

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"gode/internal/ai"
)

func TestClaudeNativeSlashAndNewSession(t *testing.T) {
	a := chatTestApp(t)
	s := a.ensureActiveAISession()
	s.BackendID = "native-test"
	s.BackendKind = ai.BackendClaudeCLI
	s.Model = "opus"
	s.Effort = "xhigh"
	s.ServiceTier = "fast"
	dir := filepath.Join(a.eng.RootDir(), ".claude", "skills", "my-skill")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: my-skill\n---\noriginal body $ARGUMENTS"), 0600); err != nil {
		t.Fatal(err)
	}
	b := &scriptedCapBackend{id: s.BackendID, staticText: "ok"}
	a.ai.mgr.RegisterBackend(b)
	a.ai.input = "/my-skill quoted arguments"
	a.submitAIComposer()
	saved := waitForSavedChat(t, a, s, 2)
	if saved.Messages[0].Text != "/my-skill quoted arguments" {
		t.Fatalf("native slash was expanded: %q", saved.Messages[0].Text)
	}
	next := a.newAIDraftSession()
	if next.Model != "opus" || next.Effort != "xhigh" || next.ServiceTier != "fast" || next.CLISessionID != "" {
		t.Fatalf("settings drift: %+v", next)
	}
}
func TestClaudeTranscriptPlainTextFallback(t *testing.T) {
	a := chatTestApp(t)
	s := a.ensureActiveAISession()
	s.Messages = []ai.Message{{Role: "user", Text: "Question", Done: true}, {Role: "assistant", ID: "saved", Text: "Saved plain answer", Done: true}}
	tt := ui.NewTester(a.view, 1280, 860)
	tt.Frame()
	if !tt.HasText("Saved plain answer") {
		t.Fatal("missing plain reply")
	}
}
