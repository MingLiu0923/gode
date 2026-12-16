package ui

import (
	"fmt"
	"math"

	"github.com/egoist/mygo/ui"

	"gode/internal/diagram"
	"gode/internal/theme"
)

// A viewport belongs to one code block. Scene coordinates never contain the
// scroll position, zoom or pan of the containing document.
type diagramViewport struct {
	scale, x, y                float32
	w, h                       float32
	limit                      float32
	inline, expanded           bool
	viewer                     bool
	headerY, toolbarBottom     float32
	scroll                     ui.ScrollState
	scene                      *diagram.Scene
	down, moved                bool
	startX, startY, panX, panY float32
}

func (v *diagramViewport) project(x, y float32) (float32, float32) {
	return v.x + x*v.scale, v.y + y*v.scale
}

func (v *diagramViewport) hit(x, y float32) diagram.Item {
	if v.scene == nil || v.scale <= 0 {
		return diagram.Item{}
	}
	if height := v.pinnedHeight(); height > 0 && y >= v.headerY && y < v.headerY+height {
		head := v.header()
		return head.Hit((x-v.x)/v.scale, (y-v.headerY)/v.scale)
	}
	return v.scene.Hit((x-v.x)/v.scale, (y-v.y)/v.scale)
}

func (v *diagramViewport) header() diagram.Scene {
	head := *v.scene
	head.Items = head.Items[:head.HeaderItems]
	return head
}

func (v *diagramViewport) pinnedHeight() float32 {
	h := v.scene.HeaderHeight * v.scale
	// Leave space to read the data when a pinch makes the heading large.
	if v.headerY <= v.y || h > v.limit/3 || v.headerY+h >= v.h {
		return 0
	}
	return h
}

func (v *diagramViewport) clamp() {
	bound := func(offset, free float32) float32 {
		if free >= 0 {
			return free / 2
		}
		return min(0, max(free, offset))
	}
	v.x = bound(v.x, v.w-v.scale*v.scene.Width)
	v.y = bound(v.y, v.h-v.scale*v.scene.Height)
	v.scroll.X = max(0, -v.x)
	if !v.inline {
		v.scroll.Y = max(0, -v.y)
	}
}

func (v *diagramViewport) zoom(factor, x, y float32) {
	if v.scene == nil || v.scene.Width <= 0 || v.scene.Height <= 0 {
		return
	}
	if factor == 0 {
		v.scale = min(1, v.w/v.scene.Width)
		if v.scale <= 0 {
			v.scale = 1
		}
		v.x, v.y = 0, 0
	} else {
		if v.scale <= 0 {
			v.scale = 1
		}
		next := min(6, max(min(.2, v.overviewScale()), v.scale*factor))
		v.x, v.y = x-(x-v.x)*next/v.scale, y-(y-v.y)*next/v.scale
		v.scale = next
	}
	v.clamp()
}

func (v *diagramViewport) overviewScale() float32 {
	if v.scene == nil || v.scene.Width <= 0 || v.scene.Height <= 0 || v.w <= 0 || v.h <= 0 {
		return 1
	}
	return min(1, v.w/v.scene.Width, v.h/v.scene.Height)
}

func (v *diagramViewport) fitAll() {
	if v.scene == nil {
		return
	}
	v.scale = v.overviewScale()
	v.x, v.y = 0, 0
	v.clamp()
}

func (v *diagramViewport) input(e ui.InputEvent, jump func(int)) bool {
	switch e.Kind {
	case ui.InputZoom:
		if e.Scale <= 0 {
			return false
		}
		v.zoom(e.Scale, e.X, e.Y)
	case ui.InputScroll:
		// MyGo handles regular scrolling and hands it to the outer document
		// when the canvas has no scroll range on that axis.
		if e.Mods&ui.Ctrl == 0 || e.DY == 0 {
			return false
		}
		v.zoom(float32(math.Exp(float64(-e.DY)*.01)), e.X, e.Y)
	case ui.InputPointerDown:
		if e.Button != 0 {
			return false
		}
		v.down, v.moved = true, false
		v.startX, v.startY, v.panX, v.panY = e.X, e.Y, v.x, v.y
	case ui.InputPointerMove, ui.InputPointerUp:
		if !v.down {
			return false
		}
		dx, dy := e.X-v.startX, e.Y-v.startY
		if !e.Canceled && (v.moved || dx*dx+dy*dy > 16) {
			v.moved = true
			v.x, v.y = v.panX+dx, v.panY+dy
			v.clamp()
		}
		if e.Kind == ui.InputPointerUp {
			v.down = false
			if !e.Canceled && !v.moved {
				if it := v.hit(e.X, e.Y); it.Line > 0 {
					jump(it.Line)
				}
			}
		}
	default:
		return false
	}
	return true
}

func (v *diagramViewport) canvas(c *ui.Context, pal theme.Palette, scene *diagram.Scene, jump func(int)) {
	if scene == nil {
		return
	}
	box := ui.ScrollBoth(c.Key("native-canvas")).FillWidth().Shrink(0).Clip().KeepScrollbars(true).Background(pal.CardBg)
	if v.viewer {
		box.Label(tr("Mermaid 大图", "Mermaid viewer")).Focusable().AutoFocus()
	} else {
		box.Label(tr("Mermaid 原生图表", "Native Mermaid diagram"))
	}
	width := box.Bounds().W
	if width <= 0 {
		width = scene.Width
		c.Invalidate()
	}
	fit := float32(1)
	if scene.Width > 0 && scene.Height > 0 && width > 0 {
		fit = min(1, max(.8, width/scene.Width))
	}
	if v.scene != scene || v.w != width {
		v.scene, v.w, v.scale = scene, width, fit
		v.scroll.X, v.scroll.Y, v.y = 0, 0, 0
		v.down = false
	}
	if v.limit <= 0 {
		v.limit = 640
	}
	v.h = min(v.limit, max(144, scene.Height*fit))
	if v.viewer {
		v.h = v.limit
	}
	v.x = -v.scroll.X
	if !v.inline {
		v.y = -v.scroll.Y
	}
	if v.inline && v.expanded {
		v.h = max(144, scene.Height*v.scale)
		v.headerY = max(0, v.toolbarBottom-box.Bounds().Y)
	} else {
		v.headerY = 0
	}
	v.clamp()
	box.Height(v.h).TrackScroll(&v.scroll).HandleInput(func(e ui.InputEvent) bool { return v.input(e, jump) })
	// Only the scroll extent needs a child. Draw in viewport coordinates so
	// a very tall diagram never needs a full-size backing image.
	contentH := v.h
	if !v.inline {
		contentH = max(v.h, scene.Height*v.scale)
	}
	box.Children(func() {
		ui.Box(c).Size(max(v.w, scene.Width*v.scale), contentH).Shrink(0)
	})
	hover := ""
	x, y, over := box.PointerPosition()
	if v.down {
		box.Cursor(ui.CursorGrabbing)
	} else if over {
		it := v.hit(x, y)
		tip := it.Tip
		if it.Line > 0 {
			if tip == "" {
				tip = it.Text
			}
			if tip != "" {
				tip += "\n"
			}
			tip += fmt.Sprintf(tr("定位到图表源码第 %d 行", "Go to diagram line %d"), it.Line)
			box.Cursor(ui.CursorPointer)
			hover = it.ID
		} else if v.w < scene.Width*v.scale || v.h < scene.Height*v.scale {
			box.Cursor(ui.CursorGrab)
		}
		if tip != "" {
			box.Tooltip(tip)
		}
	}
	box.Draw(func(p *ui.Painter, r ui.Rect) {
		drawDiagramScene(p, r, pal, *v, hover)
	})
}

func diagramPalette(p theme.Palette) [diagram.PurpleSoft + 1]ui.Color {
	fill := func(c ui.Color) ui.Color {
		if p.Dark {
			return p.CardBg.Mix(c, .23)
		}
		return p.CardBg.Mix(c, .12)
	}
	return [...]ui.Color{
		diagram.Background: p.CardBg, diagram.Surface: p.GroupBg,
		diagram.Subtle: p.CardBg.Mix(p.Text, .055), diagram.Border: p.CardBg.Mix(p.Text, .16),
		diagram.Ink: p.Text, diagram.Muted: p.TextMuted, diagram.Accent: p.AccentFill,
		diagram.OnAccent: p.OnAccent, diagram.AccentSoft: fill(p.Accent),
		diagram.Success: p.Success, diagram.SuccessSoft: fill(p.Success), diagram.Warning: p.Warning,
		diagram.WarningSoft: fill(p.Warning), diagram.Danger: p.Error, diagram.DangerSoft: fill(p.Error),
		diagram.Purple: p.AIViolet, diagram.PurpleSoft: fill(p.AIViolet),
	}
}

func drawDiagramScene(p *ui.Painter, r ui.Rect, pal theme.Palette, v diagramViewport, hover string) {
	colors := diagramPalette(pal)
	pinned := v.pinnedHeight()
	v.x += r.X
	v.y += r.Y
	drawDiagramLayer(p, r, colors, pal.Accent, v, hover)
	if pinned > 0 {
		head := v.header()
		r.Y += v.headerY
		r.H = pinned
		v.scene, v.y = &head, r.Y
		p.Fill(r, pal.CardBg, 0)
		drawDiagramLayer(p, r, colors, pal.Accent, v, hover)
		p.Fill(ui.Rect{X: r.X, Y: r.Y + r.H - 1, W: r.W, H: 1}, colors[diagram.Border], 0)
	}
}

func drawDiagramLayer(p *ui.Painter, r ui.Rect, colors [diagram.PurpleSoft + 1]ui.Color, accent ui.Color, v diagramViewport, hover string) {
	k := v.scale
	if k <= 0 || v.scene == nil {
		return
	}
	p.Clip(r, 0, func() {
		visible := p.Visible()
		left, top := (visible.X-v.x)/k, (visible.Y-v.y)/k
		right, bottom := left+visible.W/k, top+visible.H/k
		for i := range v.scene.Items {
			it := &v.scene.Items[i]
			if !intersectsDiagram(it, left, top, right, bottom) {
				continue
			}
			x, y := v.project(it.Bounds.X, it.Bounds.Y)
			b := ui.Rect{X: x, Y: y, W: it.Bounds.W * k, H: it.Bounds.H * k}
			fill, stroke := colors[it.Fill], colors[it.Stroke]
			sw := max(.75, it.StrokeWidth*k)
			if hover != "" && hover == it.ID && it.Shape != diagram.Label {
				stroke = accent
				sw = max(2, sw+1)
			}
			switch it.Shape {
			case diagram.Box:
				if fill.A > 0 {
					p.Fill(b, fill, it.Radius*k)
				}
				if stroke.A > 0 {
					if it.Dashed {
						p.StrokeDashed(b, stroke, it.Radius*k, sw)
					} else {
						p.Stroke(b, stroke, it.Radius*k, sw)
					}
				}
			case diagram.Label:
				if it.FontSize*k < 2 {
					continue
				}
				sp := ui.Span{Text: it.Text, Size: it.FontSize * k, Color: fill}
				if it.Fill == diagram.Accent {
					sp.Color = accent
				}
				if it.Bold {
					sp.Weight = 600
				}
				tw, th := p.MeasureText(0, sp)
				switch it.Align {
				case diagram.Center:
					x += (b.W - tw) / 2
				case diagram.Right:
					x += b.W - tw
				}
				p.RichText(x, y+(b.H-th)/2, 0, sp)
			default:
				var path ui.Path
				switch it.Shape {
				case diagram.Diamond:
					path.MoveTo(x+b.W/2, y).LineTo(x+b.W, y+b.H/2).LineTo(x+b.W/2, y+b.H).LineTo(x, y+b.H/2).Close()
				case diagram.Ellipse:
					rx, ry := b.W/2, b.H/2
					cx, cy := x+rx, y+ry
					dx, dy := rx*.55228475, ry*.55228475
					path.MoveTo(cx+rx, cy).CubeTo(cx+rx, cy+dy, cx+dx, cy+ry, cx, cy+ry).
						CubeTo(cx-dx, cy+ry, cx-rx, cy+dy, cx-rx, cy).
						CubeTo(cx-rx, cy-dy, cx-dx, cy-ry, cx, cy-ry).
						CubeTo(cx+dx, cy-ry, cx+rx, cy-dy, cx+rx, cy).Close()
				case diagram.Polyline, diagram.Polygon:
					if len(it.Points) < 2 {
						continue
					}
					for j, pt := range it.Points {
						px, py := v.project(pt.X, pt.Y)
						if j == 0 {
							path.MoveTo(px, py)
						} else {
							path.LineTo(px, py)
						}
					}
					if it.Shape == diagram.Polygon {
						path.Close()
					}
					if it.Arrow {
						n := len(it.Points)
						v.drawArrow(p, it.Points[n-2], it.Points[n-1], stroke, sw)
					}
					if it.StartArrow {
						v.drawArrow(p, it.Points[1], it.Points[0], stroke, sw)
					}
				}
				if fill.A > 0 {
					p.FillPath(&path, fill)
				}
				if stroke.A > 0 {
					if it.Dashed {
						path.Dash(0, 5*k, 4*k)
					}
					p.StrokePath(&path, sw, stroke)
				}
			}
		}
	})
}

// Connections may have no Bounds and both ends may lie outside the clip.
// Test their extent before building or rasterizing paths.
func intersectsDiagram(it *diagram.Item, left, top, right, bottom float32) bool {
	if len(it.Points) == 0 {
		b := it.Bounds
		return b.X+b.W >= left && b.Y+b.H >= top && b.X <= right && b.Y <= bottom
	}
	a := it.Points[0]
	minX, maxX, minY, maxY := a.X, a.X, a.Y, a.Y
	for _, pt := range it.Points[1:] {
		minX, maxX = min(minX, pt.X), max(maxX, pt.X)
		minY, maxY = min(minY, pt.Y), max(maxY, pt.Y)
	}
	return maxX+10 >= left && maxY+10 >= top && minX-10 <= right && minY-10 <= bottom
}

func (v diagramViewport) drawArrow(p *ui.Painter, from, to diagram.Point, color ui.Color, sw float32) {
	dx, dy := to.X-from.X, to.Y-from.Y
	length := float32(math.Hypot(float64(dx), float64(dy)))
	if length == 0 {
		return
	}
	scale := max(7*v.scale, sw*3) / length
	dx, dy = dx*scale, dy*scale
	x, y := v.project(to.X, to.Y)
	var arrow ui.Path
	arrow.MoveTo(x, y).LineTo(x-dx-dy*.48, y-dy+dx*.48).LineTo(x-dx+dy*.48, y-dy-dx*.48).Close()
	p.FillPath(&arrow, color)
}
