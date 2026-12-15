package ui

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gode/internal/ai"
	"gode/internal/config"
)

// Reproduce sending from the composer while a write-capable scheduled
// workspace turn is waiting for its backend. No external model is used.
func TestSendChatDuringScheduledTask(t *testing.T) {
	a := chatTestApp(t)
	taskStarted := make(chan struct{})
	finishTask := make(chan struct{})
	b := &ai.OpenAICompatBackend{
		Preset:  config.AIProviderPreset{ID: "task-and-chat", BaseURL: "https://mock.invalid/v1", Model: "fixture"},
		Service: a.eng, Broker: a.ai.mgr.Broker(),
		HTTPClient: &http.Client{Transport: uiRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				return nil, err
			}
			if strings.Contains(string(body), "scheduled-marker") {
				close(taskStarted)
				select {
				case <-finishTask:
				case <-r.Context().Done():
					return nil, r.Context().Err()
				}
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("data: " + `{"choices":[{"delta":{"content":"response"},"finish_reason":"stop"}]}` + "\n\ndata: [DONE]\n\n"))}, nil
		})},
	}
	a.ai.mgr.RegisterBackend(b)
	s := a.ensureActiveAISession()
	s.BackendID, s.BackendKind, s.Model = b.ID(), b.Kind(), "fixture"
	s.Mode, s.Approval = ai.ModeAgent, ai.ApprovalAuto
	root := a.eng.RootDir()
	store := ai.NewScheduledStore(t.TempDir(), root)
	_, err := store.SaveTask(ai.ScheduledTask{Name: "Scheduled test", Prompt: "scheduled-marker", BackendID: b.ID(), Model: "fixture", Mode: ai.ModeAgent, Approval: ai.ApprovalAuto, Permission: ai.ScheduleAutomatic, ExecutionTarget: ai.ScheduleWorkspace, Frequency: ai.ScheduleOnce, FirstAt: time.Now().Add(-time.Minute), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	runner := ai.StartScheduledRunner(a.ai.mgr, store, root, nil)
	defer runner.Close()
	select {
	case <-taskStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("task did not start")
	}
	_, runs, err := store.Snapshot()
	if err != nil || len(runs) != 1 || runs[0].Status != ai.RunRunning {
		t.Fatalf("failed to observe active task: %+v %v", runs, err)
	}
	a.ai.schedules.running = runs
	// Opening the task through history must not take over the composer.
	a.ai.input = "draft"
	a.openSavedAISession(ai.SessionSummary{ID: runs[0].SessionID, WorkspaceRoot: root})
	if a.ai.activeID != s.ID || a.ai.input != "draft" || a.ai.popover != "schedules" || a.ai.schedules.transcriptID != runs[0].SessionID {
		t.Fatal("task history took over the foreground conversation")
	}
	a.ai.popover = ""
	a.ai.input = ""
	tt := ui.NewTester(a.view, 1440, 900)
	tt.Frame()
	for i, q := range []string{"Wire 依赖注入是怎么组织的？", "新增服务要改哪些文件？"} {
		a.ai.input = q
		tt.Frame()
		if i == 0 {
			chatClick(t, tt, "发送消息")
		} else {
			a.ai.composer.Focus()
			tt.Frame()
			tt.Key(0, ui.KeyEnter)
			tt.Frame()
		}
		if a.ai.input != "" || a.ai.activeID != s.ID {
			t.Fatalf("composer blocked during task: %q", a.ai.input)
		}
		saved := waitForSavedChat(t, a, s, 2*(i+1))
		if saved.Messages[2*i].Text != q || saved.Messages[2*i+1].PlainText() != "response" || !a.ai.mgr.IsRunning(runs[0].SessionID) {
			t.Fatal("chat did not finish independently of scheduled task")
		}
	}
	close(finishTask)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_, history, err := store.Snapshot()
		if err == nil && len(history) == 1 && history[0].Status == ai.RunSucceeded {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("task failed to finish after foreground replies")
}
