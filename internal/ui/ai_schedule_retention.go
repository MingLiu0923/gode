package ui

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"gode/internal/ai"
	"gode/internal/theme"
)

func (a *App) scheduleHistoryRetentionView(c *ui.Context, p theme.Palette) {
	v := &a.ai.schedules
	label := func(n int) string {
		if n == 0 {
			return a.tr("全部保留", "Keep all")
		}
		return fmt.Sprintf(a.tr("%d 天", "%d days"), n)
	}
	if !v.retentionEdit {
		if scheduleSettingRow(c, p, "schedule-history-retention", a.tr("历史保留期限", "History retention"), label(v.retentionDays), false) {
			v.retentionEdit = true
			v.retentionDraft = v.retentionDays
		}
		return
	}
	ui.Text(c, a.tr("选择此工作区的历史保留期限", "Choose this workspace’s history retention")).Bold().FontSize(11).TextColor(p.Text)
	ui.Row(c).FillWidth().Wrap().Gap(4).Children(func() {
		for _, days := range []int{0, 7, 30, 90, 365} {
			if wincPillBtn(c, p, fmt.Sprintf("schedule-retention-%d", days), label(days), v.retentionDraft == days) {
				v.retentionDraft = days
			}
		}
	})
	ui.Text(c, a.tr("应用后会清理过期的本地执行记录。正在运行的任务、对话、工作树和来源数据均保留。", "Applying removes expired local run records. Active runs, conversations, worktrees and provider data are kept.")).FillWidth().Wrap().FontSize(11).TextColor(p.TextMuted)
	ui.Row(c).FillWidth().Gap(5).Children(func() {
		if wincPillBtn(c, p, "schedule-history-apply", a.tr("应用保留期限", "Apply retention"), true) {
			days := v.retentionDraft
			a.changeSchedule(func(store *ai.ScheduledStore) error { return store.SetHistoryRetention(days) }, func(err error) {
				if err != nil {
					v.message = scheduleErrorText(err)
					return
				}
				v.retentionEdit = false
			})
		}
		if wincPillBtn(c, p, "schedule-history-cancel", a.tr("取消", "Cancel"), false) {
			v.retentionEdit = false
		}
	})
}
