package ai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gode/internal/config"
)

var tinyPNG = []byte{
	0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a,
	0x00, 0x00, 0x00, 0x0d, 'I', 'H', 'D', 'R',
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x02, 0x00, 0x00, 0x00, 0x90, 0x77, 0x53, 0xde,
}

func TestLoadProjectRules(t *testing.T) {
	ws := t.TempDir()
	_ = os.WriteFile(filepath.Join(ws, "AGENTS.md"), []byte("Always run go test -race."), 0o644)
	_ = os.MkdirAll(filepath.Join(ws, ".github"), 0o755)
	_ = os.WriteFile(filepath.Join(ws, ".github", "copilot-instructions.md"), []byte("Use idiomatic Go."), 0o644)
	// Symlink CLAUDE.md -> AGENTS.md must be deduplicated cleanly.
	_ = os.Symlink(filepath.Join(ws, "AGENTS.md"), filepath.Join(ws, "CLAUDE.md"))

	text, loaded := LoadProjectRules([]string{ws})
	if len(loaded) != 2 {
		t.Fatalf("expected 2 deduplicated rule files, got %d (%v)", len(loaded), loaded)
	}
	if !strings.Contains(text, "Always run go test -race.") || !strings.Contains(text, "Use idiomatic Go.") {
		t.Fatalf("missing expected rules content: %q", text)
	}
}

func TestBuildFollowUpSuggestions(t *testing.T) {
	planSess := Session{
		Mode: ModePlan,
		Messages: []Message{
			{Role: "user", Text: "design caching"},
			{Role: "assistant", Done: true, Blocks: []ContentBlock{{Type: "text", Text: "Step 1..."}}},
		},
	}
	sugs := BuildFollowUpSuggestions(planSess, "Run benchmark after adding LRU", IDEContextState{
		FailedTests:      2,
		ErrorDiagnostics: 1,
		ReviewFileCount:  3,
	})
	if len(sugs) != 3 {
		t.Fatalf("expected capped 3 suggestions, got %d (%+v)", len(sugs), sugs)
	}
	if sugs[0].Source != "native" || sugs[0].Prompt != "Run benchmark after adding LRU" {
		t.Fatalf("expected native suggestion first, got %+v", sugs[0])
	}
	if !sugs[1].SwitchToAgent {
		t.Fatalf("expected Plan-to-Agent follow-up second, got %+v", sugs[1])
	}
	if !strings.Contains(sugs[2].Label, "2") {
		t.Fatalf("expected failing-test follow-up third, got %+v", sugs[2])
	}
}

func TestImageAttachmentAndMultimodalEncoders(t *testing.T) {
	att, err := SaveImageAttachment(tinyPNG, "screen.png")
	if err != nil {
		t.Fatalf("SaveImageAttachment: %v", err)
	}
	defer os.Remove(att.ImagePath)
	if att.Kind != "image" || att.MimeType != "image/png" {
		t.Fatalf("unexpected attachment: %+v", att)
	}
	mime, b64, err := LoadImageAttachmentBase64(att)
	if err != nil || mime != "image/png" || b64 != base64.StdEncoding.EncodeToString(tinyPNG) {
		t.Fatalf("LoadImageAttachmentBase64 mismatch: mime=%q err=%v", mime, err)
	}

	if _, err := SaveImageAttachment([]byte("not an image"), "bad.bin"); err == nil {
		t.Fatal("expected error for non-image bytes")
	}

	// Claude args include --prompt-suggestions true for interactive modes, omit on single-shot ModeAsk,
	// and add --input-format stream-json when images are attached.
	textArgs := BuildClaudeArgs(TurnRequest{Prompt: "hi"}, "/tmp/mcp.json", "")
	if !containsArgPair(textArgs, "--prompt-suggestions", "true") {
		t.Fatalf("expected --prompt-suggestions true in Claude args: %v", textArgs)
	}
	if containsArgPair(textArgs, "--input-format", "stream-json") {
		t.Fatalf("did not expect --input-format stream-json without images: %v", textArgs)
	}
	askArgs := BuildClaudeArgs(TurnRequest{Prompt: "hi", Mode: ModeAsk}, "/tmp/mcp.json", "")
	if containsArgPair(askArgs, "--prompt-suggestions", "true") {
		t.Fatalf("did not expect --prompt-suggestions on single-shot ModeAsk: %v", askArgs)
	}

	imgReq := TurnRequest{
		Prompt:      "What is wrong in this screenshot?",
		Attachments: []ContextAttachment{att},
	}
	imgArgs := BuildClaudeArgs(imgReq, "/tmp/mcp.json", "")
	if !containsArgPair(imgArgs, "--input-format", "stream-json") {
		t.Fatalf("expected --input-format stream-json with image attachment: %v", imgArgs)
	}
	streamInput := buildClaudeStreamJSONUserInput(imgReq)
	if !strings.Contains(streamInput, `"type":"image"`) || !strings.Contains(streamInput, `"media_type":"image/png"`) || !strings.Contains(streamInput, b64) {
		t.Fatalf("unexpected Claude stream-json multimodal payload: %s", streamInput)
	}

	// OpenAI-compatible backend encodes multimodal image_url + injects project rules into system prompt!
	ws := t.TempDir()
	_ = os.WriteFile(filepath.Join(ws, "AGENTS.md"), []byte("Keep functions small."), 0o644)
	imgReq.PrimaryRoot = ws
	ob := &OpenAICompatBackend{Preset: config.AIProviderPreset{ID: "oa", Model: "gpt-5.4"}}
	msgs := ob.buildInitialMessages(imgReq)
	if len(msgs) < 2 {
		t.Fatalf("expected system + user messages, got %d", len(msgs))
	}
	sysStr, _ := msgs[0].Content.(string)
	if !strings.Contains(sysStr, "<project_rules>") || !strings.Contains(sysStr, "Keep functions small.") {
		t.Fatalf("expected project rules in OpenAI system prompt, got %q", sysStr)
	}
	rawUser, _ := json.Marshal(msgs[len(msgs)-1].Content)
	if !strings.Contains(string(rawUser), `"type":"image_url"`) || !strings.Contains(string(rawUser), "data:image/png;base64,"+b64) {
		t.Fatalf("expected OpenAI multimodal image_url payload, got %s", string(rawUser))
	}
}

func containsArgPair(args []string, k, v string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == k && args[i+1] == v {
			return true
		}
	}
	return false
}

func TestClaudeStreamParserSuggestionPlanAndContext(t *testing.T) {
	var events []Event
	p := newClaudeStreamParser(func(ev Event) { events = append(events, ev) })

	p.FeedLine(`{"type":"system","subtype":"init","session_id":"s-1","model":"claude-opus-5-5"}`)
	p.FeedLine(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tu-1","name":"TodoWrite","input":{"todos":[{"content":"Inspect handlers","status":"completed"},{"content":"Write tests","status":"in_progress"}]}}]}}`)
	p.FeedLine(`{"type":"prompt_suggestion","suggestion":"Run go test -race ./internal/ai/..."}`)
	p.FeedLine(`{"type":"result","session_id":"s-1","total_cost_usd":0.12,"usage":{"input_tokens":1000,"output_tokens":400,"cache_read_input_tokens":150000,"cache_creation_input_tokens":5000}}`)

	var (
		gotPlan       []PlanStep
		gotSuggestion string
		gotCtxUsed    int
		gotCtxWin     int
	)
	for _, ev := range events {
		switch ev.Kind {
		case EventPlanUpdate:
			gotPlan = ev.PlanSteps
		case EventPromptSuggestion:
			gotSuggestion = ev.Text
		case EventUsage:
			gotCtxUsed = ev.ContextUsed
			gotCtxWin = ev.ContextWindow
		}
	}
	if len(gotPlan) != 2 || gotPlan[0].Status != "done" || gotPlan[1].Status != "in_progress" {
		t.Fatalf("unexpected parsed plan steps: %+v", gotPlan)
	}
	if gotSuggestion != "Run go test -race ./internal/ai/..." {
		t.Fatalf("got suggestion %q", gotSuggestion)
	}
	if gotCtxUsed != 156000 || gotCtxWin != 1000000 {
		t.Fatalf("unexpected context usage: used=%d win=%d", gotCtxUsed, gotCtxWin)
	}
}

func TestClaudeStreamParserLiveContextAndModelUsageWindow(t *testing.T) {
	var usageEvents []Event
	p := newClaudeStreamParser(func(ev Event) {
		if ev.Kind == EventUsage {
			usageEvents = append(usageEvents, ev)
		}
	})

	p.FeedLine(`{"type":"system","subtype":"init","session_id":"s-live","model":"claude-opus-4-6[1m]"}`)
	// Step 1 message_start streams initial context usage before turn ends.
	p.FeedLine(`{"type":"stream_event","event":{"type":"message_start","message":{"model":"claude-opus-4-6[1m]","usage":{"input_tokens":500,"cache_read_input_tokens":20000,"cache_creation_input_tokens":1500}}}}`)
	// Step 2 assistant message updates live context usage after tool result.
	p.FeedLine(`{"type":"assistant","message":{"model":"claude-opus-4-6[1m]","usage":{"input_tokens":800,"cache_read_input_tokens":25000,"cache_creation_input_tokens":2200},"content":[{"type":"text","text":"done"}]}}`)
	// Result carries cumulative usage across both steps (should NOT overwrite single-step 28000!)
	// plus exact modelUsage.contextWindow = 1000000.
	p.FeedLine(`{"type":"result","session_id":"s-live","total_cost_usd":0.25,"usage":{"input_tokens":1300,"output_tokens":600,"cache_read_input_tokens":45000,"cache_creation_input_tokens":3700},"modelUsage":{"claude-opus-4-6[1m]":{"contextWindow":1000000}}}`)

	if len(usageEvents) != 3 {
		t.Fatalf("expected 3 usage events (message_start + assistant + result), got %d: %+v", len(usageEvents), usageEvents)
	}
	if usageEvents[0].ContextUsed != 22000 || usageEvents[0].InputTokens != 0 {
		t.Fatalf("unexpected live step 1 usage: %+v", usageEvents[0])
	}
	if usageEvents[1].ContextUsed != 28000 || usageEvents[1].InputTokens != 0 {
		t.Fatalf("unexpected live step 2 usage: %+v", usageEvents[1])
	}
	final := usageEvents[2]
	if final.ContextUsed != 28000 || final.ContextWindow != 1000000 || final.InputTokens != 1300 || final.OutputTokens != 600 {
		t.Fatalf("unexpected final result usage: %+v", final)
	}
}

func TestEstimateSessionContextUsed(t *testing.T) {
	// Empty session -> 0, exact.
	if used, est := EstimateSessionContextUsed(Session{}); used != 0 || est {
		t.Fatalf("empty session: got used=%d est=%v, want 0/false", used, est)
	}
	// Exact ContextUsed recorded -> returned directly.
	if used, est := EstimateSessionContextUsed(Session{ContextUsed: 42000}); used != 42000 || est {
		t.Fatalf("exact session: got used=%d est=%v, want 42000/false", used, est)
	}
	// Legacy session with messages but ContextUsed == 0 -> positive estimate.
	used, est := EstimateSessionContextUsed(Session{
		Messages: []Message{
			{Role: "user", Text: "请帮我重构 router.go"},
			{Role: "assistant", Blocks: []ContentBlock{{Type: "text", Text: strings.Repeat("code ", 200)}}},
		},
	})
	if used <= 1200 || !est {
		t.Fatalf("legacy session estimate: got used=%d est=%v, want >1200/true", used, est)
	}
}

func TestACPHandleUpdatePlanAndUsage(t *testing.T) {
	var events []Event
	ts := &acpTurnState{
		emit:  func(ev Event) { events = append(events, ev) },
		tools: make(map[string]*acpToolTracker),
	}

	ts.handleUpdate("plan", json.RawMessage(`{"sessionUpdate":"plan","entries":[{"content":"Audit API","status":"completed"},{"content":"Fix race","status":"in_progress"}]}`))
	ts.handleUpdate("usage_update", json.RawMessage(`{"sessionUpdate":"usage_update","used":92000,"size":200000,"cost":{"amount":0.08,"currency":"USD"}}`))

	var gotPlan []PlanStep
	var gotUsage *Event
	for i := range events {
		switch events[i].Kind {
		case EventPlanUpdate:
			gotPlan = events[i].PlanSteps
		case EventUsage:
			gotUsage = &events[i]
		}
	}
	if len(gotPlan) != 2 || gotPlan[0].Title != "Audit API" || gotPlan[1].Status != "in_progress" {
		t.Fatalf("unexpected ACP plan steps: %+v", gotPlan)
	}
	if gotUsage == nil || gotUsage.ContextUsed != 92000 || gotUsage.ContextWindow != 200000 || gotUsage.CostUSD != 0.08 {
		t.Fatalf("unexpected ACP usage event: %+v", gotUsage)
	}
}

func TestOpenAIDirectToolsUpdatePlanAndAskUserQuestion(t *testing.T) {
	var stepNum atomic.Int32
	cli := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			n := stepNum.Add(1)
			var body string
			if n == 1 {
				body = `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"update_plan","arguments":"{\"steps\":[{\"title\":\"Confirm DB\",\"status\":\"in_progress\"}]}"}},{"index":1,"id":"c2","type":"function","function":{"name":"ask_user_question","arguments":"{\"header\":\"Database\",\"question\":\"Which DB?\",\"options\":[{\"label\":\"SQLite\"},{\"label\":\"Postgres\"}]}"}}]},"finish_reason":"tool_calls"}]}` + "\n\n" +
					"data: [DONE]\n\n"
			} else {
				body = `data: {"choices":[{"delta":{"content":"Using Postgres as requested."},"finish_reason":"stop"}],"usage":{"prompt_tokens":1200,"completion_tokens":30}}` + "\n\n" +
					"data: [DONE]\n\n"
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		}),
	}

	mgr := NewManager(nil, NewSessionStore(t.TempDir()), nil)
	mgr.RegisterBackend(&OpenAICompatBackend{
		Preset: config.AIProviderPreset{
			ID:      "mock-oa",
			Name:    "Mock OpenAI",
			BaseURL: "https://mock.local/v1",
			Model:   "gpt-5.4",
		},
		Broker:     mgr.Broker(),
		HTTPClient: cli,
	})

	sess := &Session{
		ID:            "sess-q-1",
		WorkspaceRoot: t.TempDir(),
		BackendID:     "mock-oa",
		BackendKind:   BackendOpenAICompat,
		Mode:          ModeAgent,
		Approval:      ApprovalReview,
	}
	if err := mgr.SendPrompt(sess, "mock-oa", "setup database", nil, false); err != nil {
		t.Fatalf("SendPrompt: %v", err)
	}

	// Wait for ask_user_question card to appear, then answer "Postgres"!
	deadline := time.Now().Add(3 * time.Second)
	var q *PendingQuestion
	for time.Now().Before(deadline) {
		if q = mgr.PendingQuestion(sess.ID); q != nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if q == nil || q.Question != "Which DB?" || len(q.Options) != 2 {
		t.Fatalf("expected pending question card, got %+v", q)
	}
	if !mgr.ResolveQuestion(sess.ID, "Postgres") {
		t.Fatal("ResolveQuestion returned false")
	}

	// Wait for turn completion.
	for time.Now().Before(deadline) {
		if !mgr.IsRunning(sess.ID) {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	snap, running, _, ok := mgr.SnapshotSession(sess.ID)
	if !ok || running {
		t.Fatalf("expected completed session, ok=%v running=%v", ok, running)
	}
	if len(snap.PlanSteps) != 1 || snap.PlanSteps[0].Title != "Confirm DB" {
		t.Fatalf("expected PlanSteps updated, got %+v", snap.PlanSteps)
	}
	if snap.ContextUsed != 1200 || snap.ContextWindow == 0 {
		t.Fatalf("expected ContextUsed/ContextWindow populated, got %d/%d", snap.ContextUsed, snap.ContextWindow)
	}
	last := snap.Messages[len(snap.Messages)-1]
	if !strings.Contains(last.PlainText(), "Using Postgres") {
		t.Fatalf("unexpected final assistant reply: %q (err=%q)", last.PlainText(), last.Error)
	}
}

type staticTextBackend struct {
	id   string
	resp string
}

func (b *staticTextBackend) ID() string                        { return b.id }
func (b *staticTextBackend) Name() string                      { return "Static" }
func (b *staticTextBackend) Kind() BackendKind                 { return BackendOpenAICompat }
func (b *staticTextBackend) Capabilities() BackendCapabilities { return BackendCapabilities{} }
func (b *staticTextBackend) RunTurn(_ context.Context, _ TurnRequest, emit func(Event)) error {
	emit(Event{Kind: EventTextDelta, Text: b.resp})
	emit(Event{Kind: EventDone, StopReason: "stop"})
	return nil
}

func TestFIMInlineEditAndCommitMessage(t *testing.T) {
	// 1. FIM completion cleans fences & echoed prefix/suffix
	cli := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			raw, _ := json.Marshal(map[string]any{
				"choices": []map[string]any{
					{"message": map[string]string{"content": "```go\nreturn a + b\n```"}},
				},
			})
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewReader(raw)),
			}, nil
		}),
	}

	preset := config.AIProviderPreset{ID: "fim", BaseURL: "https://mock.local/v1", Model: "qwen2.5-coder"}
	gotFIM, err := RequestFIMCompletionWithClient(context.Background(), preset, FIMRequest{
		FilePath: "math.go",
		Language: "go",
		Prefix:   "func add(a, b int) int {\n\t",
		Suffix:   "\n}",
	}, cli)
	if err != nil {
		t.Fatalf("RequestFIMCompletionWithClient: %v", err)
	}
	if gotFIM != "return a + b" {
		t.Fatalf("got FIM %q, want %q", gotFIM, "return a + b")
	}

	// 2. RequestInlineEdit strips outer markdown code fences cleanly
	mgr := NewManager(nil, NewSessionStore(t.TempDir()), nil)
	mgr.RegisterBackend(&staticTextBackend{
		id:   "mock",
		resp: "```go\nif err != nil {\n\treturn fmt.Errorf(\"read: %w\", err)\n}\n```",
	})
	edited, err := RequestInlineEdit(context.Background(), mgr, "mock", InlineEditRequest{
		FilePath:     "main.go",
		Language:     "go",
		SelectedCode: "if err != nil { return err }",
		Instruction:  "wrap error",
		StartLine:    10,
		EndLine:      10,
	})
	if err != nil {
		t.Fatalf("RequestInlineEdit: %v", err)
	}
	if strings.Contains(edited, "```") || !strings.Contains(edited, "fmt.Errorf") {
		t.Fatalf("unexpected cleaned inline edit: %q", edited)
	}

	// 3. GenerateCommitMessage strips markdown fences / quotes cleanly
	mgr2 := NewManager(nil, NewSessionStore(t.TempDir()), nil)
	mgr2.RegisterBackend(&staticTextBackend{
		id:   "mock",
		resp: "```\nfeat(ai): add inline edit and FIM completion\n```",
	})
	cm, err := GenerateCommitMessage(context.Background(), mgr2, "mock", t.TempDir(), "diff --git a/a.go b/a.go\n+func foo() {}\n")
	if err != nil {
		t.Fatalf("GenerateCommitMessage: %v", err)
	}
	if cm != "feat(ai): add inline edit and FIM completion" {
		t.Fatalf("unexpected commit message: %q", cm)
	}
}
