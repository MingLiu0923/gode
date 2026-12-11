package ai

import (
	"testing"
	"time"
)

func TestSourceSchedulesPreserveWallClockAndSkipUnsupportedRules(t *testing.T) {
	monday := time.Date(2026, 12, 7, 12, 0, 0, 0, time.Local)
	for _, tc := range []struct {
		src, rule      string
		hours, minutes int
	}{
		{ExternalSourceClaude, "30 10,17 * * 1-5", 5, 30},
		{ExternalSourceCodex, "RRULE:FREQ=WEEKLY;BYHOUR=10;BYMINUTE=30;BYDAY=TU", 22, 30},
		{ExternalSourceCodex, "FREQ=HOURLY;BYMINUTE=15,45", 0, 15},
	} {
		task := ScheduledTask{Source: tc.src, SourceSchedule: tc.rule}
		want := monday.Add(time.Duration(tc.hours)*time.Hour + time.Duration(tc.minutes)*time.Minute)
		if got := nextSourceOccurrence(task, monday); !task.SupportsSourceSchedule() || !got.Equal(want) {
			t.Errorf("%s -> %s, want %s", tc.rule, got, want)
		}
	}
	for _, rule := range []string{"FREQ=WEEKLY", "FREQ=DAILY;BYHOUR=12;BYMINUTE=0;COUNT=2", "FREQ=DAILY;BYHOUR=9;BYMINUTE=0;INTERVAL=2", "FREQ=DAILY;BYMINUTE=0;BYHOUR=12;BYSECOND=2", "FREQ=DAILY;BYHOUR=10;BYMINUTE=0;BYDAY=2MO", "FREQ=DAILY;BYHOUR=10;BYMINUTE=0;BYMINUTE=9"} {
		if (ScheduledTask{Source: ExternalSourceCodex, SourceSchedule: rule}).SupportsSourceSchedule() {
			t.Errorf("incorrectly adopted %q", rule)
		}
	}
	task := ScheduledTask{Source: ExternalSourceClaude, SourceSchedule: "0 19 * * *", LocalSourceRule: "0 13 * * *"}
	if got := nextSourceOccurrence(task, monday); !got.Equal(monday.Add(time.Hour)) {
		t.Fatalf("edited provider rule changed a local schedule: %v", got)
	}
}
