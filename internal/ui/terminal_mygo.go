package ui

import (
	"reflect"
	"sync/atomic"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// MyGo v0.11.1 binds Terminal.draw to the first window in terminal.View and
// has no public way to detach it (egoist/mygo#2800). Keep this adapter local
// to the pinned API. Check the field type before accessing it, use only its
// atomic operations and leave MyGo's own redraw intact on an unknown layout.
// Revisit on the 1.0 UI migration, which includes unmount cleanup (#2972).
type terminalDrawBinding struct {
	slot *atomic.Pointer[func()]
	draw *func()
}

func bindTerminalDraw(view ui.Element, term *terminal.Terminal, refresh *terminalRefresh) {
	ui.Local(view, term, func() terminalDrawBinding {
		field := reflect.ValueOf(term).Elem().FieldByName("draw")
		if !field.IsValid() || !field.CanAddr() || field.Type() != reflect.TypeFor[atomic.Pointer[func()]]() {
			return terminalDrawBinding{}
		}
		slot := (*atomic.Pointer[func()])(field.Addr().UnsafePointer())
		draw := refresh.request
		slot.Store(&draw)
		return terminalDrawBinding{slot: slot, draw: &draw}
	})
}

func (b *terminalDrawBinding) Close() error {
	if b.slot != nil {
		// A new split layout may already have remounted the same terminal.
		b.slot.CompareAndSwap(b.draw, nil)
	}
	return nil
}
