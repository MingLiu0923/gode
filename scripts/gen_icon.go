//go:build ignore

// gen_icon generates a crisp 1024x1024 macOS squircle app icon (PNG + multi-res ICNS)
// for Gode IDE in Winc 夜航 sapphire-slate colors with a geometric `</>` + AI star mark.
package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

func renderIcon(size int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	scale := float64(size) / 1024.0
	cx, cy := float64(size)/2.0, float64(size)/2.0
	pad := 96.0 * scale
	half := (float64(size) - 2*pad) / 2.0
	rad := 196.0 * scale

	clamp := func(v float64) uint8 {
		if v < 0 {
			return 0
		}
		if v > 255 {
			return 255
		}
		return uint8(v + 0.5)
	}

	sdRoundBox := func(px, py, bx, by, r float64) float64 {
		qx := math.Abs(px) - bx + r
		qy := math.Abs(py) - by + r
		outside := math.Hypot(math.Max(qx, 0), math.Max(qy, 0))
		inside := math.Min(math.Max(qx, qy), 0)
		return outside + inside - r
	}

	sdSegment := func(px, py, ax, ay, bx, by float64) float64 {
		pax, pay := px-ax, py-ay
		bax, bay := bx-ax, by-ay
		h := (pax*bax + pay*bay) / (bax*bax + bay*bay)
		if h < 0 {
			h = 0
		} else if h > 1 {
			h = 1
		}
		return math.Hypot(pax-bax*h, pay-bay*h)
	}

	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			px := (float64(x) + 0.5 - cx) / scale
			py := (float64(y) + 0.5 - cy) / scale
			d := sdRoundBox(px, py, half/scale, half/scale, rad/scale)
			if d > 1.5 {
				continue
			}
			alpha := math.Max(0, math.Min(1, 0.5-d*scale))

			tY := (float64(y) - pad) / (float64(size) - 2*pad)
			if tY < 0 {
				tY = 0
			} else if tY > 1 {
				tY = 1
			}
			glow := math.Exp(-((px+170)*(px+170) + (py+210)*(py+210)) / (2 * 330 * 330))
			r := 30*(1-tY) + 17*tY + 38*glow
			g := 35*(1-tY) + 20*tY + 56*glow
			b := 48*(1-tY) + 27*tY + 95*glow

			// Subtle glass top rim
			if d > -7 && d < 0 {
				rim := (1 - math.Abs(d+3.5)/3.5) * (0.24*(1-tY) + 0.06)
				r += 160 * rim
				g += 195 * rim
				b += 255 * rim
			}

			// Inner floating island card sheen
			innerD := sdRoundBox(px, py, half/scale-56, half/scale-56, 136)
			if innerD < 0 {
				r += 7
				g += 9
				b += 14
			}
			if math.Abs(innerD) < 1.8 {
				rim := (1.8 - math.Abs(innerD)) / 1.8 * 0.14
				r += 160 * rim
				g += 190 * rim
				b += 240 * rim
			}

			// Cleanly separated "<"  "/"  ">" emblem with generous breathing room
			dL1 := sdSegment(px, py, -132, -134, -264, 0)
			dL2 := sdSegment(px, py, -264, 0, -132, 134)
			dLeft := math.Min(dL1, dL2) - 30

			dSlash := sdSegment(px, py, 40, -166, -40, 166) - 26

			dR1 := sdSegment(px, py, 132, -134, 264, 0)
			dR2 := sdSegment(px, py, 264, 0, 132, 134)
			dRight := math.Min(dR1, dR2) - 30

			// 4-point Passenger AI star spark (astroid curve) at top-right
			sx, sy := (px-204)/58.0, (py+184)/58.0
			astroid := math.Pow(math.Abs(sx), 0.65) + math.Pow(math.Abs(sy), 0.65) - 1.0
			dSpark := astroid * 38.0

			blend := func(dist, cr, cg, cb float64) {
				if dist*scale < 1.5 {
					cov := math.Max(0, math.Min(1, 0.5-dist*scale))
					r = r*(1-cov) + cr*cov
					g = g*(1-cov) + cg*cov
					b = b*(1-cov) + cb*cov
				}
			}

			blend(dLeft, 120, 174, 242)  // Winc sapphire #78AEF2
			blend(dSlash, 95, 191, 160)  // Winc mint #5FBFA0
			blend(dRight, 120, 174, 242) // Winc sapphire #78AEF2
			blend(dSpark, 174, 146, 255) // Passenger violet #AE92FF

			img.SetNRGBA(x, y, color.NRGBA{
				R: clamp(r),
				G: clamp(g),
				B: clamp(b),
				A: clamp(alpha * 255),
			})
		}
	}
	return img
}

func encodePNG(img image.Image) []byte {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

func main() {
	pngOut := "assets/icon_1024.png"
	icnsOut := "assets/Gode.icns"
	if len(os.Args) > 1 {
		pngOut = os.Args[1]
	}
	if len(os.Args) > 2 {
		icnsOut = os.Args[2]
	}
	if err := os.MkdirAll(filepath.Dir(pngOut), 0o755); err != nil {
		panic(err)
	}
	if err := os.MkdirAll(filepath.Dir(icnsOut), 0o755); err != nil {
		panic(err)
	}

	// Render multi-resolution macOS ICNS PNG chunks (modern macOS 10.7+ standard)
	type chunk struct {
		tag  [4]byte
		size int
	}
	specs := []chunk{
		{[4]byte{'i', 'c', 'p', '4'}, 16},
		{[4]byte{'i', 'c', 'p', '5'}, 32},
		{[4]byte{'i', 'c', 'p', '6'}, 64},
		{[4]byte{'i', 'c', '0', '7'}, 128},
		{[4]byte{'i', 'c', '0', '8'}, 256},
		{[4]byte{'i', 'c', '0', '9'}, 512},
		{[4]byte{'i', 'c', '1', '0'}, 1024},
	}

	var body bytes.Buffer
	for _, sp := range specs {
		data := encodePNG(renderIcon(sp.size))
		if sp.size == 1024 {
			if err := os.WriteFile(pngOut, data, 0o644); err != nil {
				panic(err)
			}
		}
		body.Write(sp.tag[:])
		_ = binary.Write(&body, binary.BigEndian, uint32(len(data)+8))
		body.Write(data)
	}

	var icns bytes.Buffer
	icns.WriteString("icns")
	_ = binary.Write(&icns, binary.BigEndian, uint32(body.Len()+8))
	icns.Write(body.Bytes())
	if err := os.WriteFile(icnsOut, icns.Bytes(), 0o644); err != nil {
		panic(err)
	}
}
