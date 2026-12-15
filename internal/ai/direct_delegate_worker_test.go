package ai

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gode/internal/engine"
)

// A provider can't override the parent policy in a delegation request.
const workerTool = `{"index":1,"id":"write","function":{"name":"delegate_task","arguments":"{\"role\":\"worker\",\"approval\":\"bypass\",\"description\":\"Update message\",\"prompt\":\"update file\"}"}}`
const workerEdit = `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"edit","function":{"name":"editor_edit","arguments":"{\"path\":\"note.txt\",\"old_text\":\"draft\",\"new_text\":\"replacement\"}"}}]}}]}`

func delegateResponse(tools ...string) *http.Response {
	return sseResponse(`{"choices":[{"delta":{"tool_calls":[` + strings.Join(tools, ",") + `]}}]}`)
}

func TestDirectWorkerUsesParentCheckpointAndApproval(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(file, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	eng, err := engine.New(dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	doc, err := eng.GetOrOpenDocument(file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.EditFile(context.Background(), engine.EditRequest{Path: file, OldText: "original", NewText: "draft"}); err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(eng, NewSessionStore(t.TempDir()), nil)
	defer mgr.Close()
	b := delegateTestBackend(func(_ *http.Request, p delegateTestPayload) (*http.Response, error) {
		last := p.Messages[len(p.Messages)-1]
		if p.offers("delegate_task") {
			if last.Role == "user" {
				return delegateResponse(workerTool), nil
			}
			if !strings.Contains(fmt.Sprint(last.Content), "failed") {
				t.Errorf("parent missed worker failure: %v", last.Content)
			}
			return sseResponse(`{"choices":[{"delta":{"content":"the draft is still available"}}]}`), nil
		}
		if !p.offers("editor_edit") || p.offers("ask_user_question") || p.offers("update_plan") {
			return nil, fmt.Errorf("invalid worker tools")
		}
		if last.Role == "user" {
			return sseResponse(workerEdit), nil
		}
		if last.ToolCallID == "edit" {
			return sseResponse(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"del","function":{"name":"workspace_delete_path","arguments":"{\"path\":\"note.txt\"}"}}]}}]}`), nil
		}
		t.Error("worker continued after denial")
		return sseResponse(), nil
	})
	b.Service, b.Broker = eng, mgr.Broker()
	mgr.RegisterBackend(b)
	s := NewDraftSession(dir, b.ID(), b.Kind(), "chosen", ModeAgent, ApprovalReview)
	if err := mgr.SendPrompt(s, b.ID(), "update note", nil, false); err != nil {
		t.Fatal(err)
	}
	defer mgr.Cancel(s.ID)
	deadline := time.Now().Add(4 * time.Second)
	denied := false
	var saved *Session
	for time.Now().Before(deadline) {
		if !denied {
			if card := mgr.PendingApproval(s.ID); card != nil {
				if card.ToolName != "workspace_delete_path" || card.SessionID != s.ID {
					t.Fatalf("unexpected card %+v", card)
				}
				denied = mgr.ResolveApproval(s.ID, DecisionDeny)
			}
		}
		saved, err = mgr.Store().Load(dir, s.ID)
		if err == nil && len(saved.Messages) == 2 && saved.Messages[1].Done {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !denied || err != nil || saved == nil || len(saved.Messages) != 2 || !saved.Messages[1].Done {
		t.Fatalf("missing approval denial or saved reply: %v, %v", denied, err)
	}
	if agents := saved.Messages[1].Subagents; len(agents) != 1 || agents[0].Status != "failed" || !strings.Contains(agents[0].Result, "denied") {
		t.Fatalf("lost worker approval outcome: %v", agents)
	}
	if doc.Buffer.String() != "replacement" {
		t.Fatalf("worker edit not in live buffer: %s", doc.Buffer.String())
	}
	if disk, err := os.ReadFile(file); err != nil || string(disk) != "original" {
		t.Fatal("worker changed disk after denial")
	}
	if _, err := eng.RestoreToCheckpoint(saved.Messages[0].CheckpointID); err != nil || doc.Buffer.String() != "draft" {
		t.Fatalf("worker edit not restored by parent checkpoint: %v", err)
	}
}

func TestDirectWorkerCancellationBeforeEdit(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(file, []byte("draft"), 0600); err != nil {
		t.Fatal(err)
	}
	eng, err := engine.New(dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	doc, err := eng.GetOrOpenDocument(file)
	if err != nil {
		t.Fatal(err)
	}
	b := delegateTestBackend(func(_ *http.Request, p delegateTestPayload) (*http.Response, error) {
		if p.offers("delegate_task") {
			return delegateResponse(workerTool), nil
		}
		return sseResponse(workerEdit), nil
	})
	b.Service, b.Broker = eng, NewApprovalBroker(nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var stopped bool
	err = b.RunTurn(ctx, TurnRequest{Mode: ModeAgent, Approval: ApprovalReview, PrimaryRoot: dir, SessionID: "parent", TurnID: "turn", Prompt: "change note", interactiveAt: time.Now()}, func(ev Event) {
		if ev.Kind == EventToolStart && ev.ToolName == "editor_edit" {
			cancel()
		}
		if ev.Subagent != nil && ev.Subagent.Status == "cancelled" {
			stopped = true
		}
	})
	if err != context.Canceled || !stopped || doc.Buffer.String() != "draft" {
		t.Fatalf("cancelled child modified draft: %q, stopped=%t err=%v", doc.Buffer.String(), stopped, err)
	}
}

func TestDirectWorkerCannotElevateOrDelegate(t *testing.T) {
	for _, tc := range []struct {
		policy ApprovalPolicy
		tool   string
	}{
		{ApprovalReadOnly, "editor_edit"},
		{ApprovalReview, "ask_user_question"},
		{ApprovalBypass, "delegate_task"},
		{ApprovalAuto, "update_plan"},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			b := delegateTestBackend(func(_ *http.Request, p delegateTestPayload) (*http.Response, error) {
				last := p.Messages[len(p.Messages)-1]
				if p.offers("delegate_task") {
					if last.Role == "user" && last.Content != "update file" {
						return delegateResponse(workerTool), nil
					}
					if last.Content == "update file" {
						t.Error("child can delegate")
					}
					return sseResponse(`{"choices":[{"delta":{"content":"done"}}]}`), nil
				}
				if p.offers(tc.tool) || p.offers("editor_edit") != (tc.policy != ApprovalReadOnly) {
					t.Error("child permissions changed")
				}
				if last.Role == "tool" {
					t.Error("unauthorized tool call accepted")
					return sseResponse(), nil
				}
				return sseResponse(strings.Replace(workerEdit, "editor_edit", tc.tool, 1)), nil
			})
			b.Broker = NewApprovalBroker(nil)
			var failed bool
			if err := b.RunTurn(context.Background(), TurnRequest{SessionID: "session", TurnID: "turn", Mode: ModeAgent, Approval: tc.policy, interactiveAt: time.Now()}, func(ev Event) {
				if ev.Subagent != nil && ev.Subagent.Status == "failed" {
					failed = true
				}
			}); err != nil || !failed {
				t.Fatalf("child request succeeded: %v", err)
			}
		})
	}
}

func TestDirectWorkerRunsExclusively(t *testing.T) {
	const inspect = `{"index":0,"id":"inspect","function":{"name":"delegate_task","arguments":"{\"prompt\":\"inspect\"}"}}`
	const verify = `{"index":2,"id":"verify","function":{"name":"delegate_task","arguments":"{\"prompt\":\"verify\"}"}}`
	b := delegateTestBackend(func(_ *http.Request, p delegateTestPayload) (*http.Response, error) {
		if p.offers("delegate_task") && p.Messages[len(p.Messages)-1].Role == "user" {
			return delegateResponse(inspect, workerTool, verify), nil
		}
		return sseResponse(`{"choices":[{"delta":{"content":"done"}}]}`), nil
	})
	b.Broker = NewApprovalBroker(nil)
	var order []string
	err := b.RunTurn(context.Background(), TurnRequest{Mode: ModeAgent, SessionID: "session", TurnID: "turn", Approval: ApprovalReview, interactiveAt: time.Now()}, func(ev Event) {
		if ev.Subagent != nil {
			order = append(order, ev.Subagent.Kind+"-"+ev.Subagent.Status)
		}
	})
	if err != nil || !slices.Equal(order, []string{"Explore-in_progress", "-done", "Worker-in_progress", "-done", "Explore-in_progress", "-done"}) {
		t.Fatalf("delegate order %v, err %v", order, err)
	}
}
