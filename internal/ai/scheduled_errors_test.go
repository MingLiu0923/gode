package ai

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func TestScheduleErrorTextPreservesCauseAndProviderContent(t *testing.T) {
	store := NewScheduledStore(t.TempDir(), t.TempDir())
	_, err := store.SaveTask(ScheduledTask{})
	if err == nil || ScheduleErrorText(err, true) != "task name, prompt and backend are required" || ScheduleErrorText(err, false) != "请填写任务名称、指令并选择 AI 后端" {
		t.Fatalf("localized validation error: %v", err)
	}
	// A provider may send exactly the same text as an internal validation error.
	raw := errors.New(err.Error())
	if got := ScheduleErrorText(raw, false); got != raw.Error() {
		t.Fatalf("rewrote provider text: %q", got)
	}
	failure := scheduleErrorf("create worktree from HEAD: %w", "基于 HEAD 创建工作树失败：%w", raw)
	wrapped := fmt.Errorf("Codex: %w", errors.Join(failure, context.Canceled))
	if !errors.Is(wrapped, raw) || ScheduleErrorText(wrapped, false) != "Codex: 基于 HEAD 创建工作树失败："+raw.Error()+"\n操作已取消" {
		t.Fatalf("did not preserve cause, operation or provenance: %q", ScheduleErrorText(wrapped, false))
	}
	if got := ScheduleErrorText(wrapped, true); got != wrapped.Error() {
		t.Fatalf("changed original English: %q", got)
	}
}
