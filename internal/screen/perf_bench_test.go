package screen

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"strconv"
	"testing"
)

// benchFrame draws a w x h screen with a deterministic pattern. It is the
// realistic input of the delta path: every tile has content, so a hash is
// computed for every one of them.
func benchFrame(w, h int, shift int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8((x + shift) % 256),
				G: uint8((y * 3) % 256),
				B: uint8((x ^ y) % 256),
				A: 255,
			})
		}
	}
	return img
}

// BenchmarkDiffTiles measures the per-frame delta check on a tablet-sized
// picture: unchanged is the common case (no tiles to send), a small change is
// one edited field.
func BenchmarkDiffTiles(b *testing.B) {
	const w, h = 1600, 1000
	prev := benchFrame(w, h, 0)
	cases := map[string]image.Image{
		"unchanged": benchFrame(w, h, 0),
		"small": func() image.Image {
			next := benchFrame(w, h, 0)
			for y := 100; y < 160; y++ {
				for x := 300; x < 360; x++ {
					next.SetRGBA(x, y, color.RGBA{255, 255, 255, 255})
				}
			}
			return next
		}(),
	}
	for name, next := range cases {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				if _, full := DiffTiles(prev, next, DefaultTile); full {
					b.Fatal("unexpected full frame")
				}
			}
		})
	}
}

// BenchmarkEncodeTiles measures the cost of encoding the changed tiles of one
// frame, which is what a delta answer actually carries.
func BenchmarkEncodeTiles(b *testing.B) {
	img := benchFrame(1600, 1000, 0)
	grid := Grid(img.Bounds(), DefaultTile)
	changed := grid[:8]
	for name, format := range map[string]string{"jpeg": "jpeg", "png": "png"} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				if _, _, err := EncodeTiles(img, changed, format, 80); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkApplyTiles measures the client side of a delta: decode the changed
// tiles and paste them onto the previous frame.
func BenchmarkApplyTiles(b *testing.B) {
	base := benchFrame(1600, 1000, 0)
	next := benchFrame(1600, 1000, 7)
	changed, _ := DiffTiles(base, next, DefaultTile)
	tiles, payload, err := EncodeTiles(next, changed, "jpeg", 80)
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, err := ApplyTiles(base, tiles, payload); err != nil {
			b.Fatal(err)
		}
	}
}

// benchUITreeXML builds the uiautomator XML of a tree with n nodes. Every
// tenth node is a password field, so the parser also collects regions.
func benchUITreeXML(n int) []byte {
	var buf bytes.Buffer
	buf.WriteString(`<?xml version='1.0' encoding='UTF-8'?><hierarchy rotation="0">`)
	for i := 0; i < n; i++ {
		pkg := "com.example.app"
		if i == 0 {
			pkg = "com.android.settings"
		}
		password := i%10 == 0
		fmt.Fprintf(&buf,
			`<node index="%d" text="Item %d" resource-id="id/%d" class="android.widget.LinearLayout" package="%s" password="%t" bounds="[%d,%d][%d,%d]">`,
			i, i, i, pkg, password, (i%40)*40, (i/40)*40, (i%40)*40+38, (i/40)*40+38)
	}
	for i := 0; i < n; i++ {
		buf.WriteString(`</node>`)
	}
	buf.WriteString(`</hierarchy>`)
	return buf.Bytes()
}

// benchUITreeJSON builds the compact JSON the accessibility service writes,
// with the same node count and shape.
func benchUITreeJSON(n int) []byte {
	var buf bytes.Buffer
	buf.WriteByte('[')
	for i := 0; i < n; i++ {
		if i > 0 {
			buf.WriteByte(',')
		}
		pkg := "com.example.app"
		if i == 0 {
			pkg = "com.android.settings"
		}
		fmt.Fprintf(&buf,
			`{"package":%q,"password":%t,"bounds":[%d,%d,%d,%d],"children":[{"class":"android.widget.TextView","text":"Item %d"}]}`,
			pkg, i%10 == 0, (i%40)*40, (i/40)*40, (i%40)*40+38, (i/40)*40+38, i)
	}
	buf.WriteByte(']')
	return buf.Bytes()
}

// BenchmarkParseUITree measures the privacy parser on a 1000+ node tree in
// both formats the daemon receives.
func BenchmarkParseUITree(b *testing.B) {
	const nodes = 1200
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"xml/" + strconv.Itoa(nodes), benchUITreeXML(nodes)},
		{"json/" + strconv.Itoa(nodes), benchUITreeJSON(nodes)},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.SetBytes(int64(len(tc.data)))
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				h, err := ParseUITree(tc.data)
				if err != nil {
					b.Fatal(err)
				}
				if len(h.Regions) == 0 {
					b.Fatal("no secret regions found")
				}
			}
		})
	}
}
