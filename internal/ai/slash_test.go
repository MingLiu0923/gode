package ai

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gode/internal/config"
	"gode/internal/engine"
)

func TestBuildClaudeArgsPermissionsEffortAndDefaultModel(t *testing.T) {
	cases := []struct {
		approval ApprovalPolicy
		wantMode string
	}{
		{ApprovalReview, "acceptEdits"},
		{ApprovalAuto, "auto"},
		{ApprovalBypass, "bypassPermissions"},
		{ApprovalReadOnly, "dontAsk"},
	}
	for _, tc := range cases {
		args := BuildClaudeArgs(TurnRequest{
			Mode:        ModeAgent,
			Approval:    tc.approval,
			Model:       "default",
			Effort:      "xhigh",
			ServiceTier: "fast",
		}, "/tmp/mcp.json", "")
		idx := slices.Index(args, "--permission-mode")
		if idx < 0 || idx+1 >= len(args) || args[idx+1] != tc.wantMode {
			t.Fatalf("approval=%q: args=%v, want --permission-mode %q", tc.approval, args, tc.wantMode)
		}
		if slices.Contains(args, "--model") {
			t.Fatalf("expected --model omitted for 'default', got args=%v", args)
		}
		eIdx := slices.Index(args, "--effort")
		if eIdx < 0 || eIdx+1 >= len(args) || args[eIdx+1] != "xhigh" {
			t.Fatalf("expected --effort xhigh in args=%v", args)
		}
		sIdx := slices.Index(args, "--settings")
		if sIdx < 0 || sIdx+1 >= len(args) || !strings.Contains(args[sIdx+1], `"fastMode":true`) {
			t.Fatalf("expected --settings fastMode in args=%v", args)
		}
	}

	// Explicit model alias should be passed through cleanly.
	args := BuildClaudeArgs(TurnRequest{Mode: ModeAgent, Model: "opus"}, "", "")
	mIdx := slices.Index(args, "--model")
	if mIdx < 0 || args[mIdx+1] != "opus" {
		t.Fatalf("expected --model opus in args=%v", args)
	}
}

func TestApprovalPoliciesBypassAndDontAsk(t *testing.T) {
	testMeta := ClassifyTool("go_test_run", `{"package":"./..."}`)
	if need, _ := needsBuiltInApproval(TurnRequest{Mode: ModeAgent, Approval: ApprovalBypass}, testMeta, ""); need {
		t.Fatal("ApprovalBypass should never prompt")
	}
	if denied, _ := isDeniedByDontAsk(TurnRequest{Mode: ModeAgent, Approval: ApprovalReadOnly}, testMeta, ""); !denied {
		t.Fatal("ApprovalReadOnly (dontAsk) should silently deny high-impact commands")
	}
	editMeta := ClassifyTool("editor_edit", `{"path":"main.go"}`)
	if denied, _ := isDeniedByDontAsk(TurnRequest{Mode: ModeAgent, Approval: ApprovalReadOnly}, editMeta, "main.go"); denied {
		t.Fatal("ApprovalReadOnly (dontAsk) should still allow safe in-scope buffer edits")
	}
}

func TestSlashCommandDiscoveryFilterAndParsing(t *testing.T) {
	ws := t.TempDir()
	cmdDir := filepath.Join(ws, ".claude", "commands")
	skillDir := filepath.Join(ws, ".agents", "skills", "go-bench")
	if err := os.MkdirAll(cmdDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cmdFile := filepath.Join(cmdDir, "ship.md")
	_ = os.WriteFile(cmdFile, []byte("# Ship\nRun release checks for $ARGUMENTS\n"), 0o644)
	_ = os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: go-bench\ndescription: Benchmark hot loops\n---\nInstructions here\n"), 0o644)

	all := DiscoverSlashCommands([]string{ws}, []string{"/context", "cost"})
	hasCmd := func(name string) bool {
		for _, c := range all {
			if c.Name == name {
				return true
			}
		}
		return false
	}
	for _, want := range []string{"model", "effort", "fast", "permission", "plan", "review", "help", "ship", "go-bench", "context", "cost"} {
		if !hasCmd(want) {
			t.Fatalf("expected slash command %q in discovered list", want)
		}
	}

	if got := FilterSlashCommands(all, "perm"); len(got) == 0 || got[0].Name != "permission" {
		t.Fatalf("FilterSlashCommands(perm) = %+v, want permission first", got)
	}
	if name, args, ok := ParseSlashInput("/model claude-opus-4-6"); !ok || name != "model" || args != "claude-opus-4-6" {
		t.Fatalf("ParseSlashInput = (%q, %q, %v)", name, args, ok)
	}
	if body := ReadLocalCommandPrompt(cmdFile, "v0.6.0"); !strings.Contains(body, "v0.6.0") {
		t.Fatalf("ReadLocalCommandPrompt did not substitute $ARGUMENTS: %q", body)
	}
}

func TestFetchOpenAIModelsAndRecommendedModels(t *testing.T) {
	orig := defaultTransport
	defer func() { defaultTransport = orig }()
	defaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/v1/models" {
			return &http.Response{
				StatusCode: 200,
				Body:       io.NopCloser(strings.NewReader(`{"data":[{"id":"gpt-5"},{"id":"o3-mini"}]}`)),
			}, nil
		}
		return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader("nope"))}, nil
	})

	models, err := FetchOpenAIModels(context.Background(), config.AIProviderPreset{BaseURL: "https://mock.local/v1"})
	if err != nil || len(models) != 2 || models[0] != "gpt-5" {
		t.Fatalf("FetchOpenAIModels = (%v, %v)", models, err)
	}

	cliModels := RecommendedModels("claude_cli", BackendClaudeCLI, nil, nil)
	if len(cliModels) != 4 || cliModels[0].ID != "" || cliModels[1].ID != "opus" || !slices.Contains(cliModels[1].Efforts, "xhigh") || cliModels[1].FastTier != "fast" {
		t.Fatalf("unexpected Claude CLI recommended models: %+v", cliModels)
	}
	oaModels := RecommendedModels("openai", BackendOpenAICompat, &config.AIProviderPreset{ID: "openai", BaseURL: "https://api.openai.com/v1", Model: "gpt-5.4"}, nil)
	effs, ft := EffortsForModel(oaModels, BackendOpenAICompat, "gpt-5.4")
	if !slices.Contains(effs, "minimal") || !slices.Contains(effs, "xhigh") || ft != "priority" {
		t.Fatalf("unexpected OpenAI efforts=%v fastTier=%q", effs, ft)
	}

	// Verify OpenAICompatBackend forwards reasoning_effort + service_tier: priority!
	var sentBody string
	b := &OpenAICompatBackend{
		Preset: config.AIProviderPreset{ID: "openai", BaseURL: "https://mock.local/v1", Model: "gpt-5.4"},
		HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(r.Body)
			sentBody = string(raw)
			return sseResponse(`{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`), nil
		})},
	}
	if err := b.RunTurn(context.Background(), TurnRequest{
		Prompt:      "hi",
		Mode:        ModeAsk,
		Model:       "gpt-5.4",
		Effort:      "xhigh",
		ServiceTier: "fast",
	}, func(Event) {}); err != nil {
		t.Fatalf("RunTurn: %v", err)
	}
	if !strings.Contains(sentBody, `"reasoning_effort":"xhigh"`) || !strings.Contains(sentBody, `"service_tier":"priority"`) {
		t.Fatalf("expected reasoning_effort=xhigh and service_tier=priority in payload, got %s", sentBody)
	}
}

type mockClosingBackend struct {
	closedSession string
}

func (m *mockClosingBackend) ID() string                        { return "mock-acp" }
func (m *mockClosingBackend) Name() string                      { return "Mock ACP" }
func (m *mockClosingBackend) Kind() BackendKind                 { return BackendACP }
func (m *mockClosingBackend) Capabilities() BackendCapabilities { return BackendCapabilities{} }
func (m *mockClosingBackend) RunTurn(_ context.Context, _ TurnRequest, emit func(Event)) error {
	emit(Event{Kind: EventTextDelta, Text: "ok"})
	return nil
}
func (m *mockClosingBackend) CloseSession(sid string) { m.closedSession = sid }

func TestBatch3AISandboxSessionCloseAndConcurrentSave(t *testing.T) {
	// 1. ScopeRoot traversal bypass must be blocked.
	editMeta := ClassifyTool("editor_edit", `{"path":"beta/../alpha/main.go"}`)
	req := TurnRequest{
		Mode:           ModeAgent,
		Approval:       ApprovalAuto,
		ScopeRoot:      "beta",
		WorkspaceRoots: []engine.WorkspaceRoot{{Name: "alpha", Dir: "/tmp/alpha"}, {Name: "beta", Dir: "/tmp/beta"}},
	}
	if need, _ := needsBuiltInApproval(req, editMeta, "beta/../alpha/main.go"); !need {
		t.Fatalf("expected ScopeRoot path traversal beta/../alpha/main.go to require approval")
	}

	// 2. Claude CLI under ApprovalReadOnly (dontAsk) must not pass mcp__gode__*.
	args := BuildClaudeArgs(TurnRequest{
		Mode:     ModeAgent,
		Approval: ApprovalReadOnly,
		Prompt:   "check",
	}, "", "")
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--allowedTools" && args[i+1] == "mcp__gode__*" {
			t.Fatalf("BuildClaudeArgs must not grant wildcard mcp__gode__* under ApprovalReadOnly: %v", args)
		}
	}

	// 3. runSingleShotBackend must close ephemeral ACP sessions to prevent subprocess leaks.
	mb := &mockClosingBackend{}
	out, err := runSingleShotBackend(context.Background(), mb, TurnRequest{SessionID: "inline-edit-ephemeral-1"})
	if err != nil || out != "ok" {
		t.Fatalf("runSingleShotBackend = (%q, %v)", out, err)
	}
	if mb.closedSession != "inline-edit-ephemeral-1" {
		t.Fatalf("expected CloseSession called for ephemeral session, got %q", mb.closedSession)
	}

	// 4. Concurrent SessionStore.Save calls on the same session must never race or corrupt JSON.
	store := NewSessionStore(t.TempDir())
	ws := t.TempDir()
	errCh := make(chan error, 8)
	for i := 0; i < 8; i++ {
		go func(idx int) {
			s := &Session{
				ID:            "same-sess",
				WorkspaceRoot: ws,
				Title:         "concurrent",
				Messages:      []Message{{Role: "user", Text: "hello"}},
			}
			errCh <- store.Save(s)
		}(i)
	}
	for i := 0; i < 8; i++ {
		if err := <-errCh; err != nil {
			t.Fatalf("concurrent Save failed: %v", err)
		}
	}
	loaded, err := store.Load(ws, "same-sess")
	if err != nil || loaded.ID != "same-sess" {
		t.Fatalf("Load after concurrent Save failed: (%+v, %v)", loaded, err)
	}
}
