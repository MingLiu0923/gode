package ai

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestClaudeContextEstimates(t *testing.T) {
	for id, want := range map[string]int{
		"claude-opus-5-5": 1000000, "claude-opus-4-7": 1000000, "claude-opus-4-8": 1000000,
		"claude-sonnet-5-5": 1000000, "claude-sonnet-5": 1000000, "claude-haiku-5-5": 1000000,
		"claude-fable-5": 1000000, "us.anthropic.claude-opus-4-8": 1000000, "claude-opus-4-6": 200000,
		"claude-sonnet-4-6": 200000, "claude-haiku-4-5": 200000, "claude-sonnet-4-6[1m]": 1000000,
	} {
		if got := EstimateContextWindow(id); got != want {
			t.Errorf("%s window=%d want %d", id, got, want)
		}
	}
}

func TestClaudeContextUsagePriority(t *testing.T) {
	t.Setenv("CLAUDE_CODE_DISABLE_1M_CONTEXT", "")
	var usage []Event
	p := newClaudeStreamParser(func(e Event) {
		if e.Kind == EventUsage {
			usage = append(usage, e)
		}
	})
	p.FeedLine(`{"type":"system","subtype":"init","model":"claude-opus-5-5"}`)
	p.FeedLine(`{"type":"assistant","message":{"model":"claude-opus-5-5","usage":{"input_tokens":120000}}}`)
	p.FeedLine(`{"type":"result","modelUsage":{"claude-opus-5-5":{"contextWindow":200000},"claude-opus-5-5[1m]":{"contextWindow":1000000}}}`)
	if len(usage) != 2 || usage[0].ContextWindow != 1000000 || usage[1].ContextWindow != 200000 {
		t.Fatalf("wrong capacity: %+v", usage)
	}
	usage = nil
	p = newClaudeStreamParser(func(e Event) {
		if e.Kind == EventUsage {
			usage = append(usage, e)
		}
	})
	p.FeedLine(`{"type":"system","subtype":"init","model":"claude-opus-4-6[1m]"}`)
	p.FeedLine(`{"type":"assistant","message":{"model":"claude-opus-4-6","usage":{"input_tokens":250000}}}`)
	if len(usage) != 1 || usage[0].ContextWindow != 1000000 {
		t.Fatal("lost explicit long-context variant")
	}
}

func TestClaudeWindowAliasesAndOverrides(t *testing.T) {
	t.Setenv("CLAUDE_CODE_DISABLE_1M_CONTEXT", "")
	b := &ClaudeCLIBackend{currentModel: "claude-opus-5-5", cachedModels: []ModelOption{{ID: "opus", ResolvedID: "claude-opus-5-5"}, {ID: "sonnet[1m]", ResolvedID: "claude-sonnet-4-6"}}}
	for _, id := range []string{"opus", "", "default", "sonnet[1m]"} {
		if ClaudeContextEstimate(b.ResolveContextModel(id)) != 1_000_000 {
			t.Errorf("wrong capacity for %q", id)
		}
	}
	t.Setenv("CLAUDE_CODE_DISABLE_1M_CONTEXT", "1")
	if ClaudeContextEstimate(b.ResolveContextModel("opus")) != 200000 {
		t.Fatal("ignored local 1m opt-out")
	}
	for _, opt := range []string{"", "auto", "200000", "400000", "1000000", "bad"} {
		req := TurnRequest{Model: "opus", interactiveAt: time.Now(), claudeAutoCompact: opt}
		args := BuildClaudeArgs(req, "", "")
		i := slices.Index(args, "--autocompact")
		if opt == "" || opt == "bad" {
			if i >= 0 {
				t.Fatal("overrode CLI default")
			}
		} else if i < 0 || args[i+1] != opt {
			t.Fatalf("missing compact setting %q", opt)
		}
		if args[slices.Index(args, "--model")+1] != "opus" {
			t.Fatal("changed user's model")
		}
		req.interactiveAt = time.Time{}
		if slices.Contains(BuildClaudeArgs(req, "", ""), "--autocompact") {
			t.Fatal("utility override")
		}
	}
}

func TestClaudeReportedWindowSurvivesNextStream(t *testing.T) {
	m := NewManager(nil, nil, nil)
	defer m.Close()
	s := NewDraftSession(t.TempDir(), "claude_cli", BackendClaudeCLI, "", ModeAgent, ApprovalReview)
	s.Messages = []Message{{Role: "assistant"}}
	rt := m.PutSession(s)
	m.applyEvent(rt, 0, Event{Kind: EventSessionInit, Model: "claude-opus-5-5"}, nil)
	m.applyEvent(rt, 0, Event{Kind: EventUsage, ContextWindow: 1000000, ContextUsed: 123000}, nil)
	m.applyEvent(rt, 0, Event{Kind: EventUsage, ContextWindow: 200000, WindowEstimated: true, ContextUsed: 145000}, nil)
	if s.Model != "" || s.ContextWindow != 1000000 || s.ContextUsed != 145000 || s.WindowEstimated {
		t.Fatal("stream replaced confirmed window or pinned the default")
	}
	m.applyEvent(rt, 0, Event{Kind: EventUsage, ContextWindow: 200000}, nil)
	if s.ContextWindow != 200000 {
		t.Fatal("ignored authoritative lower window")
	}
}

func TestClaudePersistentSettingsRefresh(t *testing.T) {
	req := TurnRequest{Mode: ModeAgent, PrimaryRoot: t.TempDir(), Model: "opus", Prompt: "Inspect this", interactiveAt: time.Now()}
	signature := func(r TurnRequest) string {
		return claudePersistentConfigSig("claude", r, "", "", "")
	}
	initial := signature(req)
	req.Prompt = "Check the tests too"
	req.CLISessionID = "resume"
	if signature(req) != initial {
		t.Fatal("a normal follow-up should reuse the process")
	}
	for _, change := range []func(*TurnRequest){
		func(r *TurnRequest) { r.claudeAutoCompact = "1000000" },
		func(r *TurnRequest) { r.Prompt = "每天九点检查构建" },
		func(r *TurnRequest) { r.ActiveFile = "different.go" },
	} {
		next := req
		change(&next)
		if signature(next) == initial {
			t.Error("changed Claude launch arguments reused stale process")
		}
	}
}

func TestClaudeWindowOriginSurvivesUpgradeAndReload(t *testing.T) {
	root := t.TempDir()
	store := NewSessionStore(t.TempDir())
	manager := NewManager(nil, store, nil)
	defer manager.Close()
	// Old sessions persisted the fallback number without its origin.
	path := store.sessionFilePath(root, "legacy")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	data := `{"id":"legacy","backend_kind":"claude_cli","model":"claude-opus-5-5","context_window":200000,"messages":[{"role":"assistant"}]}`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := store.Load(root, "legacy")
	if err != nil {
		t.Fatal(err)
	}
	s.WorkspaceRoot = root
	rt := manager.PutSession(s)
	estimate := Event{Kind: EventUsage, ContextWindow: 1_000_000, WindowEstimated: true}
	manager.applyEvent(rt, 0, estimate, nil)
	if s.ContextWindow != 1_000_000 || !s.WindowEstimated {
		t.Fatalf("legacy fallback blocked current estimate: %d", s.ContextWindow)
	}
	manager.applyEvent(rt, 0, Event{Kind: EventUsage, ContextWindow: 200_000}, nil)
	if err := store.Save(s); err != nil {
		t.Fatal(err)
	}
	s, err = store.Load(root, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	manager.applyEvent(manager.PutSession(s), 0, estimate, nil)
	if s.ContextWindow != 200_000 || s.WindowEstimated {
		t.Fatal("freshly reported capacity lost on reload")
	}
}

func TestClaudeContextSelectionReset(t *testing.T) {
	m := NewManager(nil, nil, nil)
	defer m.Close()
	s := NewDraftSession(t.TempDir(), "claude_cli", BackendClaudeCLI, "opus", ModeAgent, ApprovalReview)
	s.ContextWindow = 200000
	s.ContextUsed = 123000
	m.PutSession(s)
	m.UpdateSession(s.ID, func(s *Session) { s.Model = "sonnet[1m]" })
	if s.ContextWindow != 0 || s.ContextUsed != 0 {
		t.Fatal("stale context after switching model")
	}
}
