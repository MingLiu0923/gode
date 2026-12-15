package ui

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gode/internal/ai"
)

func TestAgentProgressCard(t *testing.T) {
	app := chatTestApp(t)
	s := app.ensureActiveAISession()
	s.Messages = []ai.Message{
		{Role: "user", Text: "排查缓存", Done: true},
		{ID: "first", Role: "assistant", Done: true, PlanSteps: []ai.PlanStep{{Title: "梳理调用链", Status: "done"}}},
		{Role: "user", Text: "修复缓存", Done: true},
		{ID: "second", Role: "assistant", PlanSteps: []ai.PlanStep{{Title: "读取缓存逻辑", Status: "done"}, {Title: "定位失效原因", Status: "in_progress"}, {Title: "验证修复", Status: "pending"}}, Subagents: []ai.SubagentRun{
			{ID: "a", Title: "排查缓存写入", Status: "done", Result: "已确认写入点"},
			{ID: "b", Title: "核对并发测试", Status: "in_progress", Detail: "Grep"},
		}},
	}
	rt := app.ai.mgr.GetRuntime(s.WorkspaceRoot, s.ID)
	rt.Running = true
	app.ai.width = 300
	tt := ui.NewTester(app.view, 1360, 920)
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	for _, txt := range []string{"计划 1/3", "读取缓存逻辑", "定位失效原因", "验证修复", "排查缓存写入", "核对并发测试"} {
		if !tt.HasText(txt) {
			t.Fatalf("missing %s in %v", txt, tt.Texts())
		}
	}
	if tt.HasText("已确认写入点") || slices.Contains(tt.Texts(), "停止") {
		t.Fatal("results should collapse and stop should only be an icon")
	}
	chatClick(t, tt, "排查缓存写入")
	if !tt.HasText("已确认写入点") {
		t.Fatal("missing child result")
	}
	chatClick(t, tt, "计划 1/3")
	if tt.HasText("验证修复") || !tt.HasText("定位失效原因") {
		t.Fatal("collapsing the active plan should keep its current step")
	}
	chatClick(t, tt, "计划 1/1")
	if tt.HasText("验证修复") || !tt.HasText("梳理调用链") {
		t.Fatal("expansion leaked between turns")
	}
	if _, ok := tt.Find("停止当前任务"); !ok {
		t.Fatal("missing accessible stop")
	}
	rt.Running = false
}

type delegatedUIBackend struct {
	scriptedCapBackend
	started chan ai.TurnRequest
}

func (b *delegatedUIBackend) RunTurn(ctx context.Context, r ai.TurnRequest, emit func(ai.Event)) error {
	emit(ai.Event{Kind: ai.EventPlanUpdate, PlanSteps: []ai.PlanStep{{Title: "检查加载路径", Status: "in_progress"}}})
	emit(ai.Event{Kind: ai.EventSubagentUpdate, Subagent: &ai.SubagentRun{ID: "child", Title: "检查并发读取", Status: "in_progress", Kind: "Explore"}})
	b.started <- r
	<-ctx.Done()
	return ctx.Err()
}

func TestAgentDelegateAndStop(t *testing.T) {
	app := chatTestApp(t)
	s := app.ensureActiveAISession()
	b := &delegatedUIBackend{scriptedCapBackend: scriptedCapBackend{id: "delegate-test"}, started: make(chan ai.TurnRequest, 1)}
	app.ai.mgr.RegisterBackend(b)
	s.BackendID = b.ID()
	s.Mode = ai.ModeAsk
	app.ai.input = "/delegate 检查并发读取"
	app.submitAIComposer()
	if app.ai.input == "" || s.Mode != ai.ModeAsk || app.ai.mgr.IsRunning(s.ID) {
		t.Fatal("delegate changed mode or bypassed ask restrictions")
	}
	s.Mode = ai.ModeAgent
	s.Approval = ai.ApprovalReview
	app.ai.input = "/delegate"
	app.submitAIComposer()
	if app.ai.input != "/delegate " || len(s.Messages) != 0 {
		t.Fatal("empty delegation was sent")
	}
	app.ai.input += "检查并发读取\n核对写入路径"
	app.submitAIComposer()
	defer app.ai.mgr.Cancel(s.ID)
	select {
	case req := <-b.started:
		if !strings.Contains(req.Prompt, "检查并发读取\n核对写入路径") || strings.HasPrefix(req.Prompt, "/") || req.Approval != ai.ApprovalReview {
			t.Fatalf("incorrect delegated prompt: %q", req.Prompt)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no delegated turn")
	}
	tt := ui.NewTester(app.view, 1280, 850)
	tt.Frame()
	chatClick(t, tt, "停止当前任务")
	last := waitForSavedChat(t, app, s, 2).Messages[1]
	if len(last.PlanSteps) != 1 || last.PlanSteps[0].Status != "cancelled" || len(last.Subagents) != 1 || last.Subagents[0].Status != "cancelled" {
		t.Fatalf("incomplete cancellation: %+v", last)
	}
}
