package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gode/internal/config"
)

func TestChatSuggestionDirectToolsAreDisabled(t *testing.T) {
	for _, tool := range []bool{false, true} {
		calls := 0
		backend := &OpenAICompatBackend{
			Preset: config.AIProviderPreset{BaseURL: "https://mock.local/v1", Model: "default-model"},
			HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Fatal(err)
				}
				if calls > 1 || body["tools"] != nil || body["model"] != "active-model" || body["tool_choice"] != nil {
					t.Fatalf("unexpected request: %v", body)
				}
				if tool {
					return sseResponse(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"x","type":"function","function":{"name":"editor_edit","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`), nil
				}
				return sseResponse(`{"choices":[{"delta":{"content":"[\"How does the cache expire?\"]"},"finish_reason":"stop"}]}`), nil
			})},
		}
		got := generateFollowUps(context.Background(), backend, "active-model", "How does caching work?", "It uses an LRU.")
		if calls != 1 || tool && len(got) > 0 || !tool && !slices.Equal(got, []string{"How does the cache expire?"}) {
			t.Fatalf("got %v, calls %d", got, calls)
		}
	}
}

func TestChatSuggestionACPRequiresReadOnly(t *testing.T) {
	for _, variant := range []string{"ok", "missing", "reject"} {
		t.Run(variant, func(t *testing.T) {
			trace := filepath.Join(t.TempDir(), "trace.jsonl")
			b := &ACPBackend{Info: DiscoveredACP{ID: "acp:test", Name: "fixture", Path: os.Args[0], Args: []string{"-test.run=^TestHelperScheduledACPPermission$"}, Env: map[string]string{"GODE_TEST_SCHEDULE_ACP_TRACE": trace, "GODE_TEST_SCHEDULE_ACP_VARIANT": variant}}, GatewayURL: "http://localhost:9999"}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			generateFollowUps(ctx, b, "model", "Example?", "Answer")
			data, err := os.ReadFile(trace)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(data, []byte(`"mcpServers":[]`)) || bytes.Contains(data, []byte("session/load")) || bytes.Contains(data, []byte("session/prompt")) != (variant == "ok") || len(b.procs) != 0 {
				t.Fatalf("unexpected trace: %s", data)
			}
			if variant == "ok" && !bytes.Contains(data, []byte(`"modeId":"read-only"`)) {
				t.Fatalf("missing read-only request: %s", data)
			}
		})
	}
}

func TestConversationSuggestionsWithoutNativeHint(t *testing.T) {
	sess := Session{Mode: ModeAsk, Messages: []Message{
		{Role: "user", Text: "会员余额怎么算？", Done: true},
		{Role: "assistant", Blocks: []ContentBlock{{Type: "text", Text: "余额由 `balance` 字段计算。"}}, Done: true},
	}}
	got := BuildFollowUpSuggestions(sess, "", IDEContextState{})
	if len(got) < 2 || len(got) > 3 || !strings.Contains(got[0].Prompt, "balance") {
		t.Fatalf("missing contextual follow-ups: %+v", got)
	}
	sess.Messages[1].Done = false
	if got := BuildFollowUpSuggestions(sess, "", IDEContextState{}); len(got) != 0 {
		t.Fatalf("suggestion while streaming: %+v", got)
	}
	sess.Messages[1].Done = true
	sess.Messages[1].Error = "turn failed"
	if got := BuildFollowUpSuggestions(sess, "", IDEContextState{}); len(got) != 0 {
		t.Fatalf("suggestion on failure: %+v", got)
	}
}

type suggestionBackend struct {
	staticTextBackend
	calls     chan TurnRequest
	wait      chan struct{}
	cancelled chan struct{}
}

func (b *suggestionBackend) RunTurn(ctx context.Context, req TurnRequest, emit func(Event)) error {
	b.calls <- req
	if !req.DisableTools {
		emit(Event{Kind: EventThinkingDelta, Text: "internal reasoning"})
		emit(Event{Kind: EventTextDelta, Text: "余额通过 balance 计算"})
		emit(Event{Kind: EventDone})
		return nil
	}
	if b.wait != nil {
		select {
		case <-ctx.Done():
			close(b.cancelled)
			return ctx.Err()
		case <-b.wait:
		}
	}
	emit(Event{Kind: EventTextDelta, Text: `["举例说明余额计算","举例说明余额计算","/clear","哪些订单不计入余额？"]`})
	emit(Event{Kind: EventDone})
	return nil
}

func TestChatSuggestionLifecycle(t *testing.T) {
	for _, mode := range []string{"on", "off", "cancel", "scheduled"} {
		t.Run(mode, func(t *testing.T) {
			b := &suggestionBackend{staticTextBackend: staticTextBackend{id: "test"}, calls: make(chan TurnRequest, 4), cancelled: make(chan struct{})}
			if mode == "cancel" {
				b.wait = make(chan struct{})
			}
			m := NewManager(nil, NewSessionStore(t.TempDir()), nil)
			defer m.Close()
			m.lastCfg.GenerateFollowUps = mode != "off"
			m.RegisterBackend(b)
			s := NewDraftSession(t.TempDir(), b.ID(), b.Kind(), "model-42", ModeAsk, ApprovalReadOnly)
			s.CLISessionID = "live-session"
			att := []ContextAttachment{{Kind: "file", Content: "sensitive raw file"}}
			var err error
			if mode == "scheduled" {
				err = m.SendPromptWait(context.Background(), s, b.ID(), "如何计算余额？", att)
			} else {
				err = m.SendPrompt(s, b.ID(), "如何计算余额？", att, false)
			}
			if err != nil {
				t.Fatal(err)
			}
			next := func() TurnRequest {
				t.Helper()
				select {
				case r := <-b.calls:
					return r
				case <-time.After(2 * time.Second):
					t.Fatal("missing turn")
					return TurnRequest{}
				}
			}
			if next().DisableTools {
				t.Fatal("first request was not the user turn")
			}
			// The helper can start before the interactive turn's final Save.
			// Wait for that write before allowing t.TempDir cleanup to run.
			deadline := time.Now().Add(5 * time.Second)
			for {
				saved, err := m.Store().Load(s.WorkspaceRoot, s.ID)
				if err == nil && len(saved.Messages) == 2 && saved.Messages[1].Done {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("turn was not persisted: %v", err)
				}
				time.Sleep(5 * time.Millisecond)
			}
			if mode == "off" || mode == "scheduled" {
				if prompts, pending := m.ModelFollowUps(s.ID); pending || len(prompts) != 0 || len(b.calls) != 0 {
					t.Fatal("unexpected generation")
				}
				return
			}
			r := next()
			if r.Model != "model-42" || r.Mode != ModeAsk || r.Approval != ApprovalReadOnly || !r.DisableTools || r.SessionID == s.ID || r.CLISessionID != "" || r.PrimaryRoot == s.WorkspaceRoot || len(r.Attachments) > 0 || len(r.History) > 0 || !strings.Contains(r.Prompt, "balance") || !strings.Contains(r.Prompt, "如何计算余额") || strings.Contains(r.Prompt, "internal reasoning") || strings.Contains(r.Prompt, "sensitive raw file") {
				t.Fatalf("unexpected suggestion request %+v", r)
			}
			if mode == "cancel" {
				m.Cancel(s.ID)
				select {
				case <-b.cancelled:
				case <-time.After(time.Second):
					t.Fatal("generation not canceled")
				}
				return
			}
			deadline = time.Now().Add(time.Second)
			var got []string
			for time.Now().Before(deadline) {
				got, _ = m.ModelFollowUps(s.ID)
				if len(got) > 0 {
					break
				}
				time.Sleep(time.Millisecond)
			}
			if len(got) != 2 || got[0] != "举例说明余额计算" || got[1] != "哪些订单不计入余额？" {
				t.Fatalf("invalid suggestions: %v", got)
			}
			snap, running, queued, _ := m.SnapshotSession(s.ID)
			if running || len(queued) != 0 || len(snap.Messages) != 2 || len(b.calls) != 0 {
				t.Fatal("suggestions created a real turn")
			}
		})
	}
}
