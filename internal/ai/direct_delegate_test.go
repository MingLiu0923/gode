package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gode/internal/config"
	"gode/internal/engine"
)

type delegateTestPayload struct {
	Model    string
	Messages []chatMsg
	Tools    []openAIToolDef
}

func (p delegateTestPayload) offers(tool string) bool {
	return slices.ContainsFunc(p.Tools, func(d openAIToolDef) bool { return d.Function.Name == tool })
}

func delegateTestBackend(respond func(*http.Request, delegateTestPayload) (*http.Response, error)) *OpenAICompatBackend {
	return &OpenAICompatBackend{
		Preset: config.AIProviderPreset{BaseURL: "https://mock.local/v1", Model: "fallback"},
		HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			var p delegateTestPayload
			if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
				return nil, err
			}
			return respond(r, p)
		})},
	}
}

const delegatePair = `{"choices":[{"delta":{"tool_calls":[` +
	`{"index":0,"id":"step","function":{"name":"update_plan","arguments":"{\"steps\":[{\"title\":\"Inspect\",\"status\":\"in_progress\"}]}"}},` +
	`{"index":1,"id":"a","function":{"name":"delegate_task","arguments":"{\"description\":\"Read module\",\"prompt\":\"inspect files\"}"}},` +
	`{"index":2,"id":"b","function":{"name":"delegate_task","arguments":"{\"description\":\"Check tests\",\"prompt\":\"inspect tests\"}"}}` +
	`]},"finish_reason":"tool_calls"}]}`

func TestDirectDelegationParallelReadOnly(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "test.txt"), []byte("file contents"), 0600); err != nil {
		t.Fatal(err)
	}
	eng, err := engine.New(dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	first, second := make(chan struct{}), make(chan struct{})
	req := TurnRequest{
		Mode: ModeAgent, Model: "chosen", PrimaryRoot: dir, interactiveAt: time.Now(), Prompt: "review project",
		History:     []Message{{Role: "user", Text: "previous history"}},
		Attachments: []ContextAttachment{{Kind: "file", Content: "attachment contents"}},
	}
	b := delegateTestBackend(func(r *http.Request, p delegateTestPayload) (*http.Response, error) {
		if p.Model != "chosen" {
			t.Error("wrong model")
		}
		last := p.Messages[len(p.Messages)-1]
		if p.offers("delegate_task") {
			if last.Role == "user" {
				return sseResponse(delegatePair), nil
			}
			results := p.Messages[len(p.Messages)-3:]
			if results[0].ToolCallID != "step" || results[1].ToolCallID != "a" || results[2].ToolCallID != "b" ||
				results[1].Content != "from files" || results[2].Content != "from tests" {
				t.Errorf("out of order or missing results: %+v", results)
			}
			return sseResponse(`{"choices":[{"delta":{"content":"combined reply"}}]}`), nil
		}
		raw := fmt.Sprint(p.Messages)
		if !p.offers("editor_read") || p.offers("editor_edit") || p.offers("ask_user_question") || p.offers("update_plan") ||
			strings.Contains(raw, "attachment contents") || strings.Contains(raw, "previous history") {
			t.Error("parent tools or conversation leaked to child")
		}
		if last.Role == "tool" {
			if !strings.Contains(fmt.Sprint(last.Content), "file contents") {
				t.Error("missing read result")
			}
			return sseResponse(`{"choices":[{"delta":{"content":"from files"}}],"usage":{"prompt_tokens":8,"completion_tokens":2}}`), nil
		}
		if last.Content == "inspect files" {
			close(first)
			select {
			case <-second:
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
			return sseResponse(`{"choices":[{"delta":{"reasoning_content":"private", "content":"scratch","tool_calls":[{"index":0,"id":"read","function":{"name":"editor_read","arguments":"{\"path\":\"test.txt\"}"}}]}}]}`), nil
		}
		if last.Content != "inspect tests" {
			return nil, fmt.Errorf("unexpected child question %v", last.Content)
		}
		close(second)
		select {
		case <-first:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
		return sseResponse(`{"choices":[{"delta":{"content":"from tests"}}],"usage":{"prompt_tokens":10,"completion_tokens":4}}`), nil
	})
	b.Service = eng
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var text string
	var started, done, plans, input, output int
	var toolProgress bool
	err = b.RunTurn(ctx, req, func(e Event) {
		switch e.Kind {
		case EventTextDelta:
			text += e.Text
		case EventThinkingDelta:
			t.Error("child thinking exposed")
		case EventPlanUpdate:
			plans++
		case EventToolStart:
			if e.ToolName != "update_plan" {
				t.Errorf("child tool leaked: %q", e.ToolName)
			}
		case EventUsage:
			input += e.InputTokens
			output += e.OutputTokens
			if e.ContextUsed != 0 || e.ContextWindow != 0 {
				t.Error("child replaced parent context")
			}
		case EventSubagentUpdate:
			if e.Subagent.Status == "done" {
				done++
			}
			if e.Subagent.Status == "in_progress" && e.Subagent.Title != "" {
				started++
			}
			if strings.Contains(e.Subagent.Detail, "test.txt") {
				toolProgress = true
			}
		}
	})
	if err != nil || text != "combined reply" || plans != 1 || started != 2 || done != 2 || input != 18 || output != 6 || !toolProgress {
		t.Fatalf("request %q: %v; plans %d, started %d, done %d, tokens %d/%d, tool progress %v", text, err, plans, started, done, input, output, toolProgress)
	}
}

func TestDirectDelegationNotAvailableOutsideChat(t *testing.T) {
	now := time.Now()
	for _, req := range []TurnRequest{
		{Mode: ModeAsk, interactiveAt: now}, {Mode: ModePlan, interactiveAt: now},
		{Mode: ModeAgent, interactiveAt: now, schedulePermission: ScheduleReadOnly},
		{Mode: ModeAgent, interactiveAt: now, DisableTools: true}, {Mode: ModeAgent},
	} {
		b := delegateTestBackend(func(_ *http.Request, p delegateTestPayload) (*http.Response, error) {
			if p.offers("delegate_task") {
				t.Errorf("unexpected delegation for %v", req)
			}
			return sseResponse(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"bad","function":{"name":"delegate_task","arguments":"{}"}}]}}]}`), nil
		})
		if err := b.RunTurn(context.Background(), req, func(e Event) {
			if e.Subagent != nil {
				t.Error("unexpected subagent started")
			}
		}); err == nil {
			t.Fatal("provider invoked an unavailable tool")
		}
	}
}

func TestDirectDelegationRejectsUnadvertisedTools(t *testing.T) {
	for _, tool := range []string{"delegate_task", "editor_edit", "ask_user_question", "update_plan", "mcp__gode__workspace_delete_path"} {
		t.Run(tool, func(t *testing.T) {
			var calls atomic.Int32
			b := delegateTestBackend(func(_ *http.Request, p delegateTestPayload) (*http.Response, error) {
				if p.offers("delegate_task") {
					if p.Messages[len(p.Messages)-1].Role == "user" {
						return sseResponse(delegatePair), nil
					}
					return sseResponse(`{"choices":[{"delta":{"content":"main handles failed delegations"}}]}`), nil
				}
				calls.Add(1)
				return sseResponse(fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"bad","function":{"name":%q,"arguments":"{}"}}]}}]}`, tool)), nil
			})
			var failed int
			err := b.RunTurn(context.Background(), TurnRequest{Mode: ModeAgent, Approval: ApprovalBypass, interactiveAt: time.Now()}, func(e Event) {
				if e.Subagent != nil && e.Subagent.Status == "failed" {
					failed++
				}
				if e.Kind == EventToolStart && e.ToolName != "update_plan" {
					t.Errorf("child tool reached parent: %s", e.ToolName)
				}
			})
			if err != nil || calls.Load() != 2 || failed != 2 {
				t.Fatalf("unexpected result: %v, calls %d, failed %d", err, calls.Load(), failed)
			}
		})
	}
}

func TestDirectDelegationBoundedAcrossBatches(t *testing.T) {
	var childCalls atomic.Int32
	round := 0
	b := delegateTestBackend(func(_ *http.Request, p delegateTestPayload) (*http.Response, error) {
		if p.offers("delegate_task") {
			round++
			if round <= 2 {
				return sseResponse(delegatePair), nil
			}
			if !strings.Contains(fmt.Sprint(p.Messages[len(p.Messages)-1].Content), "limit") {
				t.Error("missing budget result")
			}
		} else {
			childCalls.Add(1)
		}
		return sseResponse(`{"choices":[{"delta":{"content":"ok"}}]}`), nil
	})
	err := b.RunTurn(context.Background(), TurnRequest{Mode: ModeAgent, interactiveAt: time.Now()}, func(Event) {})
	if err != nil || childCalls.Load() != maxDirectDelegates {
		t.Fatalf("delegated %d tasks: %v", childCalls.Load(), err)
	}
}

func TestDirectDelegationBoundsChildWork(t *testing.T) {
	for _, tc := range []struct{ reads, rounds int }{{1, maxDelegateSteps}, {maxDelegateTools + 1, 1}} {
		var tools []string
		for i := range tc.reads {
			tools = append(tools, fmt.Sprintf(`{"index":%d,"id":"read%d","function":{"name":"editor_read","arguments":"{}"}}`, i, i))
		}
		n := 0
		b := delegateTestBackend(func(_ *http.Request, p delegateTestPayload) (*http.Response, error) {
			n++
			return sseResponse(`{"choices":[{"delta":{"tool_calls":[` + strings.Join(tools, ",") + `]}}]}`), nil
		})
		var status string
		b.runDirectDelegate(context.Background(), TurnRequest{}, "", "model", "test", "inspect", false, func(e Event) { status = e.Subagent.Status })
		if n != tc.rounds || status != "failed" {
			t.Fatalf("%d reads per completion: got %d requests, %s", tc.reads, n, status)
		}
	}
}

func TestDirectDelegationCancel(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	b := delegateTestBackend(func(r *http.Request, p delegateTestPayload) (*http.Response, error) {
		if p.offers("delegate_task") {
			return sseResponse(delegatePair), nil
		}
		cancel()
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	var cancelled bool
	err := b.RunTurn(ctx, TurnRequest{Mode: ModeAgent, interactiveAt: time.Now()}, func(e Event) {
		if e.Kind == EventSubagentUpdate && e.Subagent.Status == "cancelled" {
			cancelled = true
		}
	})
	if !errors.Is(err, context.Canceled) || !cancelled {
		t.Fatalf("missing cancellation %v %v", err, cancelled)
	}
}
