package ui

import (
	"sync"
	"time"
)

const terminalInactiveInterval = time.Second / 10

// Both panes of a terminal panel share the window's frame budget. Only
// requests from the emulator go through here. Input, focus and layout changes
// still draw immediately, and the PTY reader never waits for a frame.
type terminalRefresh struct {
	mu         sync.Mutex
	invalidate func()
	active     bool
	hidden     bool
	next       time.Time
	queued     bool
	timer      *time.Timer
}

// frame runs before building the terminal views. This frame will already
// include any output waiting for a timer or a previously requested redraw.
func (r *terminalRefresh) frame(active, hidden bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
	r.active, r.hidden, r.queued = active, hidden, false
	if active || hidden {
		r.next = time.Time{}
	}
}

// request can run on any terminal reader goroutine. The first update is
// immediate, and a burst schedules at most one trailing wakeup.
func (r *terminalRefresh) request() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.hidden || r.queued || r.timer != nil {
		return
	}
	// Let the display clock pace the foreground. A second clock here can
	// miss the next vsync even when the UI is keeping up.
	if !r.active && time.Now().Before(r.next) {
		var timer *time.Timer
		timer = time.AfterFunc(time.Until(r.next), func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.timer == timer {
				r.timer = nil
				r.wake()
			}
		})
		r.timer = timer
		return
	}
	r.wake()
}

func (r *terminalRefresh) wake() {
	r.queued = true
	if !r.active {
		r.next = time.Now().Add(terminalInactiveInterval)
	}
	r.invalidate()
}

// Close is called by ui.Local when the panel leaves the window.
func (r *terminalRefresh) Close() error {
	r.frame(false, true)
	return nil
}
