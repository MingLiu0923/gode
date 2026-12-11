package ai

import (
	"strconv"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
)

// SupportsSourceSchedule describes the latest provider rule offered in the editor.
// A running local copy retains the rule the user enabled.
func (t ScheduledTask) SupportsSourceSchedule() bool {
	return sourceCalendar(t.Source, t.SourceSchedule) != nil
}

func nextSourceOccurrence(task ScheduledTask, after time.Time) time.Time {
	rule := task.LocalSourceRule
	if rule == "" {
		rule = task.SourceSchedule
	}
	cal := sourceCalendar(task.Source, rule)
	if cal == nil {
		return time.Time{}
	}
	return cal.Next(after.In(time.Local))
}

func sourceCalendar(source, raw string) cron.Schedule {
	raw = strings.TrimSpace(raw)
	switch source {
	case ExternalSourceClaude:
		// Desktop schedules use five-field local cron expressions.
		if len(strings.Fields(raw)) != 5 {
			return nil
		}
	case ExternalSourceCodex:
		raw = codexCalendarCron(raw)
		if raw == "" {
			return nil
		}
	default:
		return nil
	}
	schedule, err := cron.ParseStandard(raw)
	if err != nil {
		return nil
	}
	return schedule
}

// Convert only calendar rules with an explicit wall-clock time. Anchored
// intervals, timezones and finite rules stay visible in their original form.
func codexCalendarCron(raw string) string {
	fields := map[string]string{}
	for _, part := range strings.Split(strings.TrimPrefix(strings.ToUpper(raw), "RRULE:"), ";") {
		k, v, ok := strings.Cut(part, "=")
		if !ok || v == "" || fields[k] != "" {
			return ""
		}
		switch k {
		case "FREQ", "BYMINUTE", "BYHOUR", "BYDAY", "INTERVAL", "BYSECOND", "WKST":
			fields[k] = v
		default:
			return ""
		}
	}
	if fields["INTERVAL"] != "" && fields["INTERVAL"] != "1" || fields["BYSECOND"] != "" && fields["BYSECOND"] != "0" {
		return ""
	}
	days := map[string]string{"MO": "MON", "TU": "TUE", "WE": "WED", "TH": "THU", "FR": "FRI", "SA": "SAT", "SU": "SUN"}
	if wk := fields["WKST"]; wk != "" && days[wk] == "" {
		return ""
	}
	freq := fields["FREQ"]
	switch freq {
	case "DAILY", "WEEKLY", "HOURLY":
	default:
		return ""
	}
	hour := fields["BYHOUR"]
	if freq == "HOURLY" && hour == "" {
		hour = "*"
	} else if !scheduleNumbers(hour, 23) {
		return ""
	}
	minute := fields["BYMINUTE"]
	if !scheduleNumbers(minute, 59) {
		return ""
	}
	dow := "*"
	if rule := fields["BYDAY"]; rule != "" {
		var names []string
		for _, d := range strings.Split(rule, ",") {
			if days[d] == "" {
				return ""
			}
			names = append(names, days[d])
		}
		dow = strings.Join(names, ",")
	} else if freq == "WEEKLY" {
		return ""
	}
	return strings.Join([]string{minute, hour, "*", "*", dow}, " ")
}
func scheduleNumbers(list string, max int) bool {
	for _, v := range strings.Split(list, ",") {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > max || strings.HasPrefix(v, "+") {
			return false
		}
	}
	return true
}
