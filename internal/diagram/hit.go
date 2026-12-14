package diagram

import "math"

// Hit walks the display list front to back in unscaled scene coordinates.
func (s *Scene) Hit(x, y float32) Item {
	for i := len(s.Items) - 1; i >= 0; i-- {
		it := &s.Items[i]
		if (it.Line > 0 || it.Tip != "") && it.contains(x, y) {
			return *it
		}
	}
	return Item{}
}

func (it *Item) contains(x, y float32) bool {
	switch it.Shape {
	case Polyline:
		for i := 1; i < len(it.Points); i++ {
			a, b := it.Points[i-1], it.Points[i]
			dx, dy := b.X-a.X, b.Y-a.Y
			if d := dx*dx + dy*dy; d > 0 {
				t := min(1, max(0, ((x-a.X)*dx+(y-a.Y)*dy)/d))
				u, v := x-a.X-t*dx, y-a.Y-t*dy
				if u*u+v*v <= 16 {
					return true
				}
			}
		}
		return false
	case Polygon:
		inside := false
		for i, a := range it.Points {
			b := it.Points[(i+1)%len(it.Points)]
			if (a.Y > y) != (b.Y > y) && x < (b.X-a.X)*(y-a.Y)/(b.Y-a.Y)+a.X {
				inside = !inside
			}
		}
		return inside
	}
	b := it.Bounds
	if b.W <= 0 || b.H <= 0 || x < b.X || x > b.X+b.W || y < b.Y || y > b.Y+b.H {
		return false
	}
	u, v := float64((x-b.X)*2/b.W-1), float64((y-b.Y)*2/b.H-1)
	switch it.Shape {
	case Diamond:
		return math.Abs(u)+math.Abs(v) <= 1
	case Ellipse:
		return u*u+v*v <= 1
	}
	return true
}
