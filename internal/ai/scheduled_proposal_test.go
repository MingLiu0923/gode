package ai

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

const proposalPayload = `{"name":"项目周报","prompt":"总结本周工作。","frequency":"weekly","first_at":"2026-12-11 09:30"}`

func proposalMarkdown(payload string) string {
	return scheduleProposalOpener + "\n" + payload + "\n```"
}

func TestParseScheduleProposal(t *testing.T) {
	body := "草稿如下。\r\n\r\n```go\ngofmt()\n```"
	first := strings.Replace(proposalPayload, "2026-12-11", "2005-12-09", 1) // historic suggestions can be edited before saving
	visible, p := ParseScheduleProposal(body + "\r\n\r\n" + proposalMarkdown(first) + "\r\n")
	if visible != body || p == nil || p.Frequency != ScheduleWeekly || p.ExecutionTarget != ScheduleWorkspace || p.Name != "项目周报" || p.FirstAt != "2005-12-09 09:30" {
		t.Fatalf("unexpected extraction: %q, %+v", visible, p)
	}

	valid := proposalMarkdown(proposalPayload)
	for _, txt := range []string{
		"\n````markdown\n" + valid + "\n````",
		"~~~example\n" + valid + "\n~~~",
		"    " + strings.ReplaceAll(valid, "\n", "\n    "),
		"> " + strings.ReplaceAll(valid, "\n", "\n> "),
		valid + "\n后面还有示例说明。", valid + "\n\n" + valid,
		proposalMarkdown("null"), proposalMarkdown(proposalPayload + " {}"),
		proposalMarkdown(strings.Replace(proposalPayload, "weekly", "monthly", 1)),
		proposalMarkdown(strings.Replace(proposalPayload, "2026-12-11", "2026-02-31", 1)),
		proposalMarkdown(strings.Replace(proposalPayload, `"项目周报"`, `null`, 1)),
		proposalMarkdown(strings.Replace(proposalPayload, `"name":`, `"name":"duplicate","name":`, 1)),
		proposalMarkdown(strings.Replace(proposalPayload, `"name":`, `"approval":"bypass","name":`, 1)),
		proposalMarkdown(strings.Replace(proposalPayload, `"name":`, `"execution_target":"server","name":`, 1)),
	} {
		got, p := ParseScheduleProposal(txt)
		if p != nil || got != txt {
			t.Errorf("invalid or literal Markdown changed: %q / %+v", txt, p)
		}
	}
	_, p = ParseScheduleProposal(proposalMarkdown(strings.Replace(proposalPayload, `"name":`, `"execution_target":"worktree","name":`, 1)))
	if p == nil || p.ExecutionTarget != ScheduleWorktree {
		t.Fatalf("worktree target: %+v", p)
	}
}

func TestScheduleProposalRetainsOtherContentAndBackendDefaults(t *testing.T) {
	draft := proposalMarkdown(proposalPayload)
	tool := &ToolCallBlock{Output: draft}
	msg := Message{Role: "assistant", Blocks: []ContentBlock{
		{Type: "text", Text: "Prior paragraph"}, {Type: "tool", Tool: tool}, {Type: "thinking", Text: draft}, {Type: "text", Text: "Please review.\n\n" + draft},
	}}
	req := TurnRequest{Model: "model-A", Mode: ModePlan}
	msg.captureScheduleProposal(req, "local-A")
	p := msg.ScheduleProposal
	if p == nil || p.Backend != "local-A" || p.Model != "model-A" || p.Mode != ModePlan || len(msg.Blocks) != 4 || msg.Blocks[1].Tool.Output != draft || msg.Blocks[2].Text != draft || msg.Blocks[3].Text != "Please review." {
		t.Fatalf("bad capture: %+v", msg)
	}
	if !strings.Contains(msg.modelHistoryText(0), p.FirstAt) || strings.Contains(msg.PlainText(), p.FirstAt) {
		t.Fatal("model context and visible content lost separation")
	}

	msg = Message{Role: "assistant", Text: proposalMarkdown(strings.Replace(proposalPayload, `"name":`, `"backend":"local-B","name":`, 1))}
	msg.captureScheduleProposal(req, "local-A")
	if msg.Text != "" || msg.ScheduleProposal.Backend != "local-B" || msg.ScheduleProposal.Model != "" {
		t.Fatalf("new backend inherited an unrelated model: %+v", msg)
	}
	msg = Message{Role: "assistant", Blocks: []ContentBlock{{Type: "tool", Tool: tool}}}
	msg.captureScheduleProposal(req, "local-A")
	if msg.ScheduleProposal != nil {
		t.Fatal("tool output became a schedule")
	}
}

func TestScheduleDraftInstructionsAndContinuation(t *testing.T) {
	local := time.FixedZone("CST", 8*3600)
	req := TurnRequest{interactiveAt: time.Date(2026, 12, 10, 13, 45, 0, 0, local)}
	for _, prompt := range []string{buildGodeSystemPrompt(req), buildDirectSystemPrompt(req), req.scheduleInstructions()} {
		if !strings.Contains(prompt, "gode-schedule") || !strings.Contains(prompt, "2026-12-10 13:45 CST (UTC+08:00)") {
			t.Fatalf("missing protocol reference time: %q", prompt)
		}
	}
	for _, prompt := range []string{buildGodeSystemPrompt(TurnRequest{}), buildDirectSystemPrompt(TurnRequest{}), (TurnRequest{}).scheduleInstructions()} {
		if strings.Contains(prompt, "gode-schedule") {
			t.Fatal("unattended turn received scheduling protocol")
		}
	}
	req.Prompt = "改成周三"
	req.History = []Message{{Role: "assistant", Text: strings.Repeat("草稿", 600), ScheduleProposal: &ScheduleProposal{Name: "weekly", FirstAt: "2026-12-11 09:30"}}}
	b := OpenAICompatBackend{}
	messages := b.buildInitialMessages(req)
	if !strings.Contains(messages[1].Content.(string), "2026-12-11 09:30") || !strings.Contains(buildPromptWithAttachments(req), "2026-12-11 09:30") {
		t.Fatal("prior suggestion not available to a follow-up turn")
	}
}

func TestManagerFinalizesOnlyInteractiveScheduleProposals(t *testing.T) {
	draft := proposalMarkdown(proposalPayload)
	for _, tc := range []struct {
		name                         string
		scheduled, failed, cancelled bool
	}{
		{"interactive", false, false, false}, {"scheduled", true, false, false}, {"failed", false, true, false}, {"cancelled", false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager := NewManager(nil, NewSessionStore(t.TempDir()), nil)
			reqs := make(chan TurnRequest, 1)
			b := &scheduledBackend{run: func(_ context.Context, req TurnRequest, emit func(Event)) error {
				reqs <- req
				emit(Event{Kind: EventTextDelta, Text: "草稿如下。\n" + draft})
				if tc.failed {
					return errors.New("network failed")
				}
				if tc.cancelled {
					emit(Event{Kind: EventDone, StopReason: "cancelled"})
				} else {
					emit(Event{Kind: EventDone})
				}
				return nil
			}}
			manager.RegisterBackend(b)
			root := t.TempDir()
			s := NewDraftSession(root, b.ID(), b.Kind(), "model-A", ModePlan, ApprovalReview)
			var done chan error
			var env *scheduledEnvironment
			if tc.scheduled {
				eng := testWorktreeEngine(t)
				env = &scheduledEnvironment{service: newWorkspaceTaskService(eng, manager.broker, TurnRequest{schedulePermission: ScheduleReadOnly}), permission: ScheduleReadOnly}
				defer env.close()
				done = make(chan error, 1)
			}
			if err := manager.sendPrompt(context.Background(), s, b.ID(), "创建一条任务", nil, false, done, env); err != nil {
				t.Fatal(err)
			}
			if req := <-reqs; req.interactiveAt.IsZero() != tc.scheduled {
				t.Fatalf("interactive marker: %v", req.interactiveAt)
			}
			if done != nil {
				<-done
			}
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				snap, err := manager.Store().Load(root, s.ID)
				if err == nil && len(snap.Messages) == 2 && snap.Messages[1].Done {
					got := snap.Messages[1]
					want := !tc.scheduled && !tc.failed && !tc.cancelled
					if (got.ScheduleProposal != nil) != want || strings.Contains(got.PlainText(), scheduleProposalOpener) == want {
						t.Fatalf("wrong persisted proposal: %+v", got)
					}
					return
				}
				time.Sleep(5 * time.Millisecond)
			}
			t.Fatal("manager failed to persist final turn")
		})
	}
}
