package screen

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"sync"
	"testing"
	"time"
)

func decode(t *testing.T, data []byte) image.Image {
	t.Helper()
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("decode answer: %v", err)
	}
	return img
}

func newTestPipeline() *Pipeline {
	return NewPipeline(Options{Redactor: &Redactor{Denied: []string{"com.bitwarden"}, BlockDenied: true}})
}

func TestPipelineFullFrame(t *testing.T) {
	p := newTestPipeline()
	raw := encodePNG(t, testImage(1600, 1200, gradient))
	res, err := p.Render("dev", Request{}, raw, Hints{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Response.Error != "" || !res.Response.Full || res.Response.Unchanged {
		t.Fatalf("response = %+v", res.Response)
	}
	if res.Response.Width != 1600 || res.Response.Height != 1200 || res.Response.SourceWidth != 1600 || res.Response.SourceHeight != 1200 {
		t.Fatalf("geometry = %+v", res.Response)
	}
	if res.Response.Orientation != "landscape" || res.Response.Format != "jpeg" {
		t.Fatalf("orientation/format = %+v", res.Response)
	}
	if res.Response.FrameID == "" || res.Response.Hash == "" || len(res.Data) != res.Response.Bytes {
		t.Fatalf("identity = %+v, %d bytes", res.Response, len(res.Data))
	}
	if res.Frame.ID != res.Response.FrameID || res.Frame.Region != (Region{W: 1600, H: 1200}) {
		t.Fatalf("frame = %+v", res.Frame)
	}
}

func TestPipelineUnchanged(t *testing.T) {
	p := newTestPipeline()
	raw := encodePNG(t, testImage(400, 300, gradient))
	first, err := p.Render("dev", Request{}, raw, Hints{})
	if err != nil {
		t.Fatal(err)
	}
	second, err := p.Render("dev", Request{LastFrameID: first.Response.FrameID}, raw, Hints{})
	if err != nil {
		t.Fatal(err)
	}
	if !second.Response.Unchanged || second.Response.Bytes != 0 || second.Data != nil {
		t.Fatalf("unchanged = %+v, %d bytes", second.Response, len(second.Data))
	}
	if second.Response.FrameID != first.Response.FrameID || second.Response.Width != first.Response.Width {
		t.Fatalf("unchanged lost the identity: %+v", second.Response)
	}

	// Another profile is another picture even when the pixels are the same.
	other, err := p.Render("dev", Request{LastFrameID: first.Response.FrameID, Profile: "tiny"}, raw, Hints{})
	if err != nil {
		t.Fatal(err)
	}
	if other.Response.Unchanged || len(other.Data) == 0 {
		t.Fatalf("a profile change answered unchanged: %+v", other.Response)
	}
}

func TestPipelineUnchangedByContent(t *testing.T) {
	p := newTestPipeline()
	img := testImage(200, 100, gradient)
	first, err := p.Render("dev", Request{}, encodePNG(t, img), Hints{})
	if err != nil {
		t.Fatal(err)
	}
	// The same pixels, encoded from a different color model: the raw hash
	// differs, the final picture does not.
	nrgba := image.NewNRGBA(img.Bounds())
	draw.Draw(nrgba, nrgba.Bounds(), img, image.Point{}, draw.Src)
	second, err := p.Render("dev", Request{LastFrameID: first.Response.FrameID}, encodePNG(t, nrgba), Hints{})
	if err != nil {
		t.Fatal(err)
	}
	if !second.Response.Unchanged {
		t.Fatalf("the same picture was sent again: %+v", second.Response)
	}
}

func TestPipelineProfiles(t *testing.T) {
	p := newTestPipeline()
	raw := encodePNG(t, testImage(1600, 1200, gradient))
	tiny, err := p.Render("dev", Request{Profile: "tiny"}, raw, Hints{})
	if err != nil {
		t.Fatal(err)
	}
	if tiny.Response.Width != 720 || tiny.Response.Height != 540 || tiny.Response.Profile != "tiny" {
		t.Fatalf("tiny = %+v", tiny.Response)
	}
	rawSmall := encodePNG(t, testImage(300, 200, gradient))
	exact, err := p.Render("dev", Request{Profile: "raw"}, rawSmall, Hints{})
	if err != nil {
		t.Fatal(err)
	}
	if exact.Response.Width != 300 || exact.Response.Height != 200 || exact.Response.Format != "png" {
		t.Fatalf("raw = %+v", exact.Response)
	}
}

func TestPipelineRegion(t *testing.T) {
	p := newTestPipeline()
	raw := encodePNG(t, testImage(400, 300, gradient))
	region := Region{X: 50, Y: 60, W: 100, H: 80}
	res, err := p.Render("dev", Request{Region: &region}, raw, Hints{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Response.Width != 100 || res.Response.Height != 80 {
		t.Fatalf("region size = %+v", res.Response)
	}
	if res.Response.Region == nil || *res.Response.Region != region {
		t.Fatalf("region = %+v", res.Response.Region)
	}
	if res.Response.SourceWidth != 400 || res.Response.SourceHeight != 300 {
		t.Fatalf("source = %+v", res.Response)
	}
	if got := decode(t, res.Data).Bounds(); got.Dx() != 100 || got.Dy() != 80 {
		t.Fatalf("decoded region = %v", got)
	}

	outside := Region{X: 390, Y: 290, W: 100, H: 100}
	res, err = p.Render("dev", Request{Region: &outside}, raw, Hints{})
	if err != nil {
		t.Fatal(err)
	}
	if *res.Response.Region != (Region{X: 390, Y: 290, W: 10, H: 10}) {
		t.Fatalf("clipped region = %+v", res.Response.Region)
	}

	nowhere := Region{X: 500, Y: 500, W: 10, H: 10}
	if _, err := p.Render("dev", Request{Region: &nowhere}, raw, Hints{}); err == nil {
		t.Fatal("a region outside the screen was accepted")
	}
}

func TestPipelineRedaction(t *testing.T) {
	p := newTestPipeline()
	raw := encodePNG(t, testImage(100, 100, func(x, y int) color.RGBA {
		return color.RGBA{255, 255, 255, 255}
	}))
	hints := Hints{Package: "com.example", Regions: []Region{{X: 10, Y: 10, W: 20, H: 20}}}
	res, err := p.Render("dev", Request{Profile: "raw"}, raw, hints)
	if err != nil {
		t.Fatal(err)
	}
	if res.Response.Redacted != 1 {
		t.Fatalf("redacted = %d", res.Response.Redacted)
	}
	img := decode(t, res.Data)
	if c := img.At(15, 15); c != (color.RGBA{0, 0, 0, 255}) {
		t.Fatalf("password field = %v", c)
	}
	if c := img.At(60, 60); c == (color.RGBA{0, 0, 0, 255}) {
		t.Fatal("a visible area was masked")
	}
}

func TestPipelineDeniedApp(t *testing.T) {
	p := newTestPipeline()
	raw := encodePNG(t, testImage(50, 50, gradient))
	if _, err := p.Render("dev", Request{}, raw, Hints{Package: "com.bitwarden"}); !errors.Is(err, ErrBlockedApp) {
		t.Fatalf("blocked app = %v", err)
	}

	p = NewPipeline(Options{Redactor: &Redactor{Denied: []string{"com.bitwarden"}, BlockDenied: false}})
	res, err := p.Render("dev", Request{Profile: "raw"}, raw, Hints{Package: "com.bitwarden"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Response.Redacted != 1 {
		t.Fatalf("masked app redacted = %d", res.Response.Redacted)
	}
	if c := decode(t, res.Data).At(10, 10); c != (color.RGBA{0, 0, 0, 255}) {
		t.Fatalf("denied app pixel = %v", c)
	}
}

func TestPipelineOrientationMismatch(t *testing.T) {
	p := newTestPipeline()
	raw := encodePNG(t, testImage(100, 200, gradient))
	if _, err := p.Render("dev", Request{Orientation: "landscape"}, raw, Hints{}); !errors.Is(err, ErrOrientation) {
		t.Fatalf("mismatch = %v", err)
	}
	if _, err := p.Render("dev", Request{Orientation: "portrait"}, raw, Hints{}); err != nil {
		t.Fatalf("matching orientation: %v", err)
	}
}

func TestPipelineTiles(t *testing.T) {
	p := newTestPipeline()
	// A UI-like picture: flat areas compress well, so a handful of changed
	// PNG tiles is genuinely smaller than the whole JPEG.
	base := testImage(640, 480, func(x, y int) color.RGBA {
		return color.RGBA{R: uint8(x/40%2)*200 + 30, G: uint8(y/40%2)*100 + 20, B: 60, A: 255}
	})
	changed := testImage(640, 480, func(x, y int) color.RGBA {
		if x >= 70 && x < 90 && y >= 70 && y < 90 {
			return color.RGBA{255, 0, 0, 255}
		}
		return base.RGBAAt(x, y)
	})
	first, err := p.Render("dev", Request{Tiles: true}, encodePNG(t, base), Hints{})
	if err != nil {
		t.Fatal(err)
	}
	if first.Response.Format != "jpeg" || !first.Response.Full {
		t.Fatalf("the first frame is not a full one: %+v", first.Response)
	}
	second, err := p.Render("dev", Request{Tiles: true, LastFrameID: first.Response.FrameID}, encodePNG(t, changed), Hints{})
	if err != nil {
		t.Fatal(err)
	}
	if second.Response.Format != "tiles" || second.Response.Full || len(second.Response.Tiles) == 0 {
		t.Fatalf("delta = %+v", second.Response)
	}
	if len(second.Data) >= len(second.Frame.Data) {
		t.Fatalf("delta is %d bytes, full is %d", len(second.Data), len(second.Frame.Data))
	}
	rebuilt, err := ApplyTiles(decode(t, first.Frame.Data), second.Response.Tiles, second.Data)
	if err != nil {
		t.Fatal(err)
	}
	if PixelHash(rebuilt) != PixelHash(decode(t, second.Frame.Data)) {
		t.Fatal("the delta does not rebuild the full frame")
	}

	// full=true always sends the whole picture.
	full, err := p.Render("dev", Request{Tiles: true, Full: true, LastFrameID: first.Response.FrameID}, encodePNG(t, changed), Hints{})
	if err != nil {
		t.Fatal(err)
	}
	if full.Response.Format == "tiles" {
		t.Fatalf("full=true sent a delta: %+v", full.Response)
	}
}

func TestPipelineMaxBytes(t *testing.T) {
	p := newTestPipeline()
	noise := testImage(720, 400, func(x, y int) color.RGBA {
		return color.RGBA{uint8(x * 7 % 256), uint8(y * 13 % 256), uint8((x*y + 3) % 256), 255}
	})
	res, err := p.Render("dev", Request{Profile: "tiny", MaxBytes: 4000}, encodePNG(t, noise), Hints{})
	if err != nil {
		t.Fatalf("the encoder did not fit the picture: %v", err)
	}
	if len(res.Data) > 4000 {
		t.Fatalf("answer is %d bytes, limit was 4000", len(res.Data))
	}
}

func TestPipelineDisplayScopes(t *testing.T) {
	p := newTestPipeline()
	raw := encodePNG(t, testImage(100, 100, gradient))
	a, err := p.Render("dev|0", Request{DisplayID: 0}, raw, Hints{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := p.Render("dev|1", Request{DisplayID: 1}, raw, Hints{})
	if err != nil {
		t.Fatal(err)
	}
	if b.Response.DisplayID != 1 || b.Response.Unchanged {
		t.Fatalf("display 1 = %+v", b.Response)
	}
	if f, ok := p.Latest("dev|0"); !ok || f.ID != a.Response.FrameID {
		t.Fatalf("display 0 was overwritten: %+v, %v", f, ok)
	}
}

func TestPipelineConcurrent(t *testing.T) {
	p := NewPipeline(Options{})
	raw := encodePNG(t, testImage(320, 200, gradient))
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			scope := "dev"
			if i%3 == 0 {
				scope = "other"
			}
			if _, err := p.Render(scope, Request{Profile: "tiny"}, raw, Hints{}); err != nil {
				t.Error(err)
			}
			p.Latest(scope)
		}(i)
	}
	wg.Wait()
}

func TestPipelineEmptyCapture(t *testing.T) {
	p := newTestPipeline()
	if _, err := p.Render("dev", Request{}, nil, Hints{}); err == nil {
		t.Fatal("an empty capture was rendered")
	}
	if _, err := p.Render("dev", Request{}, []byte("not an image"), Hints{}); err == nil {
		t.Fatal("junk was rendered")
	}
}

func TestPipelineFrameAge(t *testing.T) {
	now := time.Unix(1000, 0)
	p := NewPipeline(Options{Now: func() time.Time { return now }})
	raw := encodePNG(t, testImage(10, 10, gradient))
	res, err := p.Render("dev", Request{}, raw, Hints{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Frame.At.Equal(now) || res.Response.At == "" {
		t.Fatalf("frame time = %v, %q", res.Frame.At, res.Response.At)
	}
}
