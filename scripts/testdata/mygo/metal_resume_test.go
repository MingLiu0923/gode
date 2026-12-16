//go:build darwin && !ios

// Installed in the temporary MyGo internal/gpu/metal package by go-macos.py.
package metal

import (
	"testing"

	"github.com/egoist/mygo/internal/scene"
)

// An idle trim replaces the spare drawables with a 1x1 texture. Resuming
// at the same geometry must discard that texture and repaint the whole
// layer, but need not wait for the window's Core Animation transaction.
func TestGodeMetalResume(t *testing.T) {
	if err := load(); err != nil {
		unavailable(t, err)
	}
	var layer id
	pool(func() { layer = send(class("CALayer"), "new") })
	if layer == 0 {
		t.Skip("no Core Animation")
	}
	defer pool(func() { release(&layer) })
	r, err := New(uintptr(layer))
	if err != nil {
		unavailable(t, err)
	}
	defer r.Release()

	width, scale := 64, float32(1)
	var color uint8
	draw := func(step string, trim, holes, transaction bool) {
		t.Helper()
		if trim {
			r.trim()
			if !r.trimmed {
				t.Fatal("trim was skipped")
			}
		}
		color++
		s := &scene.Scene{}
		s.Reset(width, 48, scene.Color{R: color, A: 255})
		s.Scale = scale
		if holes {
			s.Ops = append(s.Ops, scene.Op{Kind: scene.OpHole, Rect: scene.Rect{W: 8, H: 8}})
		}
		if err := r.Render(s); err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		r.pre.wait()
		if r.trimmed || trim && r.redrew != redrewWhole {
			t.Fatalf("%s: restore did not repaint the whole layer", step)
		}
		if r.synced != transaction {
			t.Errorf("%s: presentsWithTransaction=%v, want %v", step, r.synced, transaction)
		}
		if !transaction {
			tex := send(r.pre.drawable, "texture")
			if int(send(tex, "width")) != width || int(send(tex, "height")) != 48 {
				t.Errorf("%s: no full-size drawable for the next frame", step)
			}
		}
	}

	draw("initial", false, false, true)
	draw("scroll", false, false, false)
	draw("resume", true, false, false)
	draw("after resume", false, false, false)
	width = 96
	draw("resize", true, false, true)
	draw("stable size", false, false, false)
	scale = 2
	draw("scale", true, false, true)
	draw("stable scale", false, false, false)
	pool(func() { msgSetRect(layer, sel("setBounds:"), cgRect{W: 48, H: 24}) })
	draw("bounds", true, false, true)
	draw("stable bounds", false, false, false)
	draw("show WebView", true, true, true)
	draw("hide WebView", true, false, true)
	draw("after WebView", false, false, false)
	r.SetOccluded(true)
	draw("occluded", true, false, true)
	r.SetOccluded(false)
	draw("visible", false, false, false)
	if r.SetWide(true) {
		draw("wide gamut", true, false, true)
	}
}
