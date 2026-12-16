//go:build darwin && !ios

// Installed in MyGo's temporary internal/darwin package by go-macos.py.
package darwin

import (
	"runtime"
	"testing"
	"time"

	"github.com/egoist/mygo/internal/platform"
)

type scrollHandler struct {
	frameHandler
	accept bool
}

func (h *scrollHandler) SurfaceEvent(ev platform.SurfaceEvent) bool {
	if ev.Kind == platform.PointerScroll {
		return h.accept
	}
	return h.frameHandler.SurfaceEvent(ev)
}

// Exercise MyGo's real display-link callback on an unattached view. A nil
// link accepts setPaused: without starting a timer or needing a screen.
func TestGodeScrollLink(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	load()
	if !hasClass("MyGoSurfaceView") {
		registerSurfaceClass()
	}
	previous := theBackend
	defer func() { theBackend = previous }()
	b := &Backend{bySurface: map[id]*surface{}}
	theBackend = b
	withPool(func() {
		view := send(send(class("MyGoSurfaceView"), "alloc"), "init")
		defer release(view)
		h := &scrollHandler{accept: true}
		s := &surface{view: view, w: &window{b: b, h: h}, linkRunning: true}
		b.bySurface[view] = s
		defer delete(b.bySurface, view)
		tick := func() { send(view, "mygoTick:", 0) }
		ev := platform.SurfaceEvent{Kind: platform.PointerScroll, Precise: true, DY: 117}
		before := time.Now()
		if !s.send(ev) {
			t.Fatal("scroll not handled")
		}
		if s.scrollUntil.Before(before.Add(17*time.Millisecond)) || s.scrollUntil.After(time.Now().Add(30*time.Millisecond)) {
			t.Fatal("scroll grace period must bridge a 60 Hz interval and end within 30 ms")
		}
		// Control the deadline instead of depending on test machine speed.
		s.scrollUntil = time.Now().Add(time.Minute)
		s.due = true
		tick()
		if len(h.paced) != 1 || !h.paced[0] || s.due {
			t.Fatal("expected one paced frame")
		}
		tick()
		if !s.linkRunning || len(h.paced) != 1 {
			t.Fatalf("idle tick between scrolls: running=%v, frames=%d, want true, 1", s.linkRunning, len(h.paced))
		}

		s.scrollUntil = time.Now().Add(-time.Second)
		s.deferred = true
		tick()
		if len(h.paced) != 2 || !h.paced[1] || s.deferred || !s.linkRunning {
			t.Fatal("pending frame was lost when the grace period expired")
		}
		tick()
		if s.linkRunning || len(h.paced) != 2 {
			t.Fatal("finished scroll must pause without another frame")
		}

		for _, tc := range []struct {
			name            string
			accept, running bool
			event           platform.SurfaceEvent
			keep            bool
		}{
			{"ignored", false, true, ev, false},
			{"paused", true, false, ev, false},
			{"line wheel", true, true, platform.SurfaceEvent{Kind: platform.PointerScroll, DY: 1}, false},
			{"end marker", true, true, platform.SurfaceEvent{Kind: platform.PointerScroll, Precise: true}, false},
			{"horizontal momentum", true, true, platform.SurfaceEvent{Kind: platform.PointerScroll, Precise: true, DX: -4, Momentum: true}, true},
		} {
			h.accept = tc.accept
			s.scrollUntil, s.linkRunning = time.Time{}, tc.running
			accepted := s.send(tc.event)
			kept := !s.scrollUntil.IsZero()
			if accepted != tc.accept || kept != tc.keep || s.linkRunning != tc.running || s.due {
				t.Errorf("%s: accepted=%v kept=%v running=%v due=%v", tc.name, accepted, kept, s.linkRunning, s.due)
			}
		}
	})
}
