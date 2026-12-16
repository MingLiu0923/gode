package pluginweb

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestPageMonitorTimeoutCrashAndTeardown(t *testing.T) {
	for _, outcome := range []string{"finish", "timeout", "closed", "crash"} {
		t.Run(outcome, func(t *testing.T) {
			var failed atomic.Int32
			completed := make(chan struct{}, 2)
			m := &loadMonitor{}
			m.start(30*time.Millisecond, func() { failed.Add(1); completed <- struct{}{} })
			switch outcome {
			case "finish":
				m.loaded()
			case "closed":
				m.close()
				m.fail()
			case "crash":
				m.loaded()
				m.fail()
				m.fail()
			}
			if outcome == "timeout" || outcome == "crash" {
				select {
				case <-completed:
				case <-time.After(time.Second):
					t.Fatal("no failure reported")
				}
				m.loaded()
				if failed.Load() != 1 || m.ready() {
					t.Fatal("failure resurrected")
				}
			} else {
				select {
				case <-completed:
					t.Fatal("unexpected failure")
				case <-time.After(55 * time.Millisecond):
				}
				if (outcome == "finish") != m.ready() {
					t.Fatal("incorrect loading state")
				}
			}
			m.close()
		})
	}
}
