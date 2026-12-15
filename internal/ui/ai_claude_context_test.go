package ui

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gode/internal/ai"
	"gode/internal/config"
)

func TestClaudeWindowPicker(t *testing.T) {
	t.Setenv("CLAUDE_CODE_DISABLE_1M_CONTEXT", "")
	a := chatTestApp(t)
	s := a.ensureActiveAISession()
	s.BackendID, s.BackendKind, s.Model = "claude_cli", ai.BackendClaudeCLI, "claude-opus-5-5"
	s.ContextUsed = 147874
	if _, capacity, pct, _ := a.aiSessionContextStats(*s); capacity != 1000000 || pct != 15 {
		t.Fatalf("wrong initial capacity %d / %d%%", capacity, pct)
	}
	a.ai.width = 300
	tt := ui.NewTester(a.view, 1440, 900)
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	chatClick(t, tt, "上下文用量 15%")
	if !tt.HasText("147.9k / 1.00M") || !tt.HasText("自动压缩窗口") {
		t.Fatalf("no context controls: %v", tt.Texts())
	}
	for _, tc := range []struct{ label, value string }{{"400K", "400000"}, {"1M", "1000000"}, {"自动", "auto"}, {"200K", "200000"}, {"跟随 CLI", ""}} {
		chatClick(t, tt, tc.label)
		if got := config.Load(a.cfgPath).AI.ClaudeAutoCompact[s.Model]; got != tc.value {
			t.Fatalf("clicked %s, saved %q", tc.label, got)
		}
		if _, capacity, _, _ := a.aiSessionContextStats(*s); capacity != 1000000 {
			t.Fatal("compaction changed model capacity")
		}
	}
	s.ContextWindow = 200000
	tt.Frame()
	if !tt.HasText("147.9k / 200.0k") {
		t.Fatal("ignored backend capacity")
	}
	if _, ok := tt.Find("1M"); ok {
		t.Fatal("impossible 1M option active")
	}
}
