package ai

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// Only messages created by Gode have alternate text. Provider output and
// filenames remain verbatim even if they happen to match a Gode message.
type scheduleError struct{ en, zh error }

func scheduleErrorf(en, zh string, args ...any) error {
	return &scheduleError{fmt.Errorf(en, args...), fmt.Errorf(zh, args...)}
}

func (e *scheduleError) Error() string { return e.en.Error() }
func (e *scheduleError) Unwrap() error { return errors.Unwrap(e.en) }

func ScheduleErrorText(err error, english bool) string {
	if err == nil {
		return ""
	}
	if english {
		return err.Error()
	}
	switch e := err.(type) {
	case *scheduleError:
		err = e.zh
	case interface{ Unwrap() []error }:
		var original, parts []string
		for _, cause := range e.Unwrap() {
			original = append(original, cause.Error())
			parts = append(parts, ScheduleErrorText(cause, false))
		}
		if strings.Join(original, "\n") == err.Error() {
			return strings.Join(parts, "\n")
		}
		return err.Error()
	}
	switch err {
	case context.Canceled:
		return "操作已取消"
	case context.DeadlineExceeded:
		return "操作超时"
	}
	// Preserve context added by e.g. a provider name or filesystem path.
	if cause := errors.Unwrap(err); cause != nil {
		if prefix, ok := strings.CutSuffix(err.Error(), cause.Error()); ok {
			return prefix + ScheduleErrorText(cause, false)
		}
	}
	return err.Error()
}

func (r ScheduledRun) ErrorText(english bool) string {
	if !english && r.ErrorZh != "" && r.Source == "" {
		return r.ErrorZh
	}
	return r.Error
}
