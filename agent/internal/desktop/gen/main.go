//go:build ignore

// Command gen renders the foxsync icons (an original design, the same fox mark as ui/public/favicon.svg)
// into ../icons: app icons at three sizes and the tray icons with a status badge.
//
//	go run internal/desktop/gen/main.go   (from agent/)
package main

import (
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

type pt struct{ x, y float64 }

func bez(p0, p1, p2, p3 pt, n int) []pt {
	var out []pt
	for i := 1; i <= n; i++ {
		t := float64(i) / float64(n)
		u := 1 - t
		out = append(out, pt{
			u*u*u*p0.x + 3*u*u*t*p1.x + 3*u*t*t*p2.x + t*t*t*p3.x,
			u*u*u*p0.y + 3*u*u*t*p1.y + 3*u*t*t*p2.y + t*t*t*p3.y,
		})
	}
	return out
}

// the fox face of favicon.svg, in a 32x32 box
func face() []pt {
	poly := []pt{{7, 9}, {12, 13}, {20, 13}, {25, 9}, {25, 18}}
	poly = append(poly, bez(pt{25, 18}, pt{25, 22}, pt{21, 25}, pt{16, 25}, 12)...)
	poly = append(poly, bez(pt{16, 25}, pt{11, 25}, pt{7, 22}, pt{7, 18}, 12)...)
	return poly
}

func inPoly(p pt, poly []pt) bool {
	in := false
	for i, j := 0, len(poly)-1; i < len(poly); j, i = i, i+1 {
		a, b := poly[i], poly[j]
		if (a.y > p.y) != (b.y > p.y) && p.x < (b.x-a.x)*(p.y-a.y)/(b.y-a.y)+a.x {
			in = !in
		}
	}
	return in
}

func inRound(p pt, w, r float64) bool {
	cx := math.Min(math.Max(p.x, r), w-r)
	cy := math.Min(math.Max(p.y, r), w-r)
	return math.Hypot(p.x-cx, p.y-cy) <= r
}

func inCircle(p pt, cx, cy, r float64) bool { return math.Hypot(p.x-cx, p.y-cy) <= r }

var (
	orange = color.NRGBA{0xc2, 0x41, 0x0c, 255}
	white  = color.NRGBA{255, 255, 255, 255}
)

// render draws the mark at size px; badge (nil = none) is a status dot at the bottom right.
func render(size int, badge *color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	f := face()
	const ss = 4 // supersampling per axis
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			var r, g, b, a float64
			for sy := 0; sy < ss; sy++ {
				for sx := 0; sx < ss; sx++ {
					p := pt{(float64(x) + (float64(sx)+0.5)/ss) * 32 / float64(size), (float64(y) + (float64(sy)+0.5)/ss) * 32 / float64(size)}
					var c color.NRGBA
					ok := true
					switch {
					case badge != nil && inCircle(p, 23.5, 23.5, 6.2):
						c = *badge
					case badge != nil && inCircle(p, 23.5, 23.5, 8.2):
						c = white // ring that separates the badge from the mark
					case !inRound(p, 32, 7):
						ok = false
					case inPoly(p, f) && !inCircle(p, 12.5, 17, 1.4) && !inCircle(p, 19.5, 17, 1.4):
						c = white
					default:
						c = orange
					}
					if ok {
						r += float64(c.R)
						g += float64(c.G)
						b += float64(c.B)
						a += 255
					}
				}
			}
			n := float64(ss * ss)
			if a > 0 {
				img.SetNRGBA(x, y, color.NRGBA{uint8(r * 255 / a), uint8(g * 255 / a), uint8(b * 255 / a), uint8(a / n)})
			}
		}
	}
	return img
}

func save(name string, img image.Image) {
	f, err := os.Create(name)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		panic(err)
	}
}

func main() {
	dir := "internal/desktop/icons"
	if len(os.Args) > 1 {
		dir = os.Args[1]
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		panic(err)
	}
	for _, s := range []int{48, 128, 256} {
		save(filepath.Join(dir, "foxsync-"+itoa(s)+".png"), render(s, nil))
	}
	badges := map[string]color.NRGBA{
		"ok":        {0x16, 0xa3, 0x4a, 255},
		"syncing":   {0x25, 0x63, 0xeb, 255},
		"attention": {0xdc, 0x26, 0x26, 255},
		"paused":    {0x6b, 0x72, 0x80, 255},
		"setup":     {0xf5, 0x9e, 0x0b, 255},
	}
	for k, c := range badges {
		c := c
		save(filepath.Join(dir, "tray-"+k+".png"), render(64, &c))
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	s := ""
	for ; n > 0; n /= 10 {
		s = string(rune('0'+n%10)) + s
	}
	return s
}
