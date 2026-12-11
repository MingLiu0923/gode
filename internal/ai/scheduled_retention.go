package ai

import (
	"slices"
	"time"
)

// Zero retains all history, including history written before the setting existed.
func historyCutoff(now time.Time, days int) time.Time {
	switch days {
	case 7, 30, 90, 365:
		return now.AddDate(0, 0, -days)
	default:
		return time.Time{}
	}
}

func expiredHistory(run ScheduledRun, cutoff time.Time) bool {
	if cutoff.IsZero() || run.Status == RunRunning {
		return false
	}
	at := run.FinishedAt
	if at.IsZero() {
		at = runTime(run)
	}
	return !at.IsZero() && at.Before(cutoff)
}

func (state *scheduleState) pruneHistory(now time.Time) bool {
	cutoff := historyCutoff(now, state.RetentionDays)
	if cutoff.IsZero() {
		return false
	}
	before := len(state.Runs)
	state.Runs = slices.DeleteFunc(state.Runs, func(run ScheduledRun) bool { return expiredHistory(run, cutoff) })
	return before != len(state.Runs)
}

// SetHistoryRetention changes only this workspace's run index. Conversations,
// worktrees and the provider's original records have separate lifecycles.
func (s *ScheduledStore) SetHistoryRetention(days int) error {
	if days != 0 && historyCutoff(time.Now(), days).IsZero() {
		return scheduleErrorf("unsupported history retention period", "不支持所选的历史保留期限")
	}
	return s.update(func(state *scheduleState) (bool, error) {
		changed := state.RetentionDays != days
		state.RetentionDays = days
		return changed, nil
	})
}
