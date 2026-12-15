package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gode/internal/ai"
)

func TestAgentLocalCommandsAndContext(t *testing.T) {
	a := chatTestApp(t)
	s := a.ensureActiveAISession()
	s.BackendID = "skills-fixture"
	s.BackendKind = ai.BackendOpenAICompat
	b := &scriptedCapBackend{id: s.BackendID, staticText: "ok"}
	a.ai.mgr.RegisterBackend(b)
	tt := ui.NewTester(a.view, 1340, 830)
	tt.Frame()
	chatClick(t, tt, "上下文用量 0%")
	if tt.HasText("/fixture-review") {
		t.Fatal("unexpected preexisting command")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	put := func(name, text string) string {
		p := filepath.Join(a.eng.RootDir(), filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	put(".agent/skills/fixture-review/SKILL.md", "---\nname: fixture-review\ndescription: Local review\n---\nInspect $ARGUMENTS")
	rule := put(".agents/rules/style.md", "Always use consistent names.")
	chatClick(t, tt, "上下文用量 0%")
	if !tt.HasText("/fixture-review") || !tt.HasText(".agents/rules/style.md") {
		t.Fatalf("missing skill or rule: %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if err := os.Remove(rule); err != nil {
		t.Fatal(err)
	}
	chatClick(t, tt, "上下文用量 0%")
	if tt.HasText(".agents/rules/style.md") {
		t.Fatal("stale filename retained")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	late := put(".agents/skills/added/SKILL.md", "---\nname: added\n---\nLate $ARGUMENTS")
	a.ai.input = "/added"
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("/added") {
		t.Fatal("typing slash did not refresh skills")
	}
	if err := os.Remove(late); err != nil {
		t.Fatal(err)
	}
	a.ai.input = "/added sample"
	a.submitAIComposer()
	if a.ai.input != "/added sample" || len(b.prompts) != 0 {
		t.Fatal("missing skill must preserve draft without sending")
	}
	a.ai.input = "/fixture-review cache"
	a.submitAIComposer()
	saved := waitForSavedChat(t, a, s, 2)
	if len(b.prompts) != 1 || !strings.Contains(b.prompts[0], "Inspect cache") || strings.Contains(b.prompts[0], "description:") || saved.Messages[0].Text != b.prompts[0] {
		t.Fatalf("wrong skill invocation %q", b.prompts)
	}
}
