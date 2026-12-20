package screen

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"strings"
	"time"
)

// Options configures a Pipeline. Every zero value has a safe default.
type Options struct {
	// Cache remembers the last frame of each device. A nil cache makes a
	// private one.
	Cache *Cache
	// Redactor hides secret fields and denied applications. A nil one
	// hides nothing.
	Redactor *Redactor
	// TileSize is the delta tile edge; 0 is DefaultTile.
	TileSize int
	// MaxPixels refuses a capture larger than this before decoding; 0 is
	// MaxPixels.
	MaxPixels int
	// MaxBytes bounds one answer; 0 is MaxBytes.
	MaxBytes int
	// Now is the clock, for tests.
	Now func() time.Time
}

// Pipeline turns captures into frames. It is safe for concurrent use: the
// cache is locked and the rest is read-only.
type Pipeline struct {
	cache     *Cache
	redactor  *Redactor
	tileSize  int
	maxPixels int
	maxBytes  int
	now       func() time.Time
}

// NewPipeline builds a pipeline from options.
func NewPipeline(o Options) *Pipeline {
	if o.Cache == nil {
		o.Cache = NewCache(DefaultCacheSize, DefaultCacheTTL)
	}
	if o.TileSize <= 0 {
		o.TileSize = DefaultTile
	}
	if o.MaxPixels <= 0 {
		o.MaxPixels = MaxPixels
	}
	if o.MaxBytes <= 0 || o.MaxBytes > MaxBytes {
		o.MaxBytes = MaxBytes
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Pipeline{
		cache:     o.Cache,
		redactor:  o.Redactor,
		tileSize:  o.TileSize,
		maxPixels: o.MaxPixels,
		maxBytes:  o.MaxBytes,
		now:       o.Now,
	}
}

// Latest returns the last frame of a device, for binding a gesture.
func (p *Pipeline) Latest(scope string) (Frame, bool) { return p.cache.Latest(scope) }

// CheckHints reports a denied application before anything is captured. When
// the redactor only masks, it returns nil: the picture is still taken, with the
// whole screen hidden.
func (p *Pipeline) CheckHints(h Hints) error {
	if p.redactor == nil {
		return nil
	}
	_, err := p.redactor.Check(h.Package)
	return err
}

// Result is one answer: the header, the bytes that follow it (none when the
// screen is unchanged), and the frame that was stored.
type Result struct {
	Response Response
	Data     []byte
	Frame    Frame
}

// Render turns a raw capture into the answer to req. scope names the device
// (and display) whose last frame is remembered; hints come from the UI tree
// and are used only for masking.
//
// The order matters: hints are masked in the coordinate space of the capture,
// then the region is cropped, then the picture is scaled and encoded. A frame
// is identified by its final bytes, so "unchanged" is a fact about what the
// client would see, not a guess.
func (p *Pipeline) Render(scope string, req Request, raw []byte, hints Hints) (Result, error) {
	if len(raw) == 0 {
		return Result{}, fmt.Errorf("the capture is empty")
	}
	if err := req.Validate(); err != nil {
		return Result{}, err
	}
	spec, err := resolveSpec(req)
	if err != nil {
		return Result{}, err
	}
	rawHash := Hash(raw)
	renderKey := renderKey(spec, req, hints)

	// Nothing changed: answer before decoding or encoding anything.
	if req.LastFrameID != "" && !req.Full {
		if prev, ok := p.cache.Latest(scope); ok && prev.ID == req.LastFrameID &&
			prev.RawHash == rawHash && prev.RenderKey == renderKey {
			return Result{Response: unchangedResponse(prev), Frame: prev}, nil
		}
	}

	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return Result{}, fmt.Errorf("the capture is not an image: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > p.maxPixels {
		return Result{}, fmt.Errorf("the capture is %dx%d, too large to decode", cfg.Width, cfg.Height)
	}
	srcW, srcH := cfg.Width, cfg.Height
	orientation := OrientationOf(srcW, srcH)
	if want := NormalizeOrientation(req.Orientation); want != "" && want != orientation {
		return Result{}, fmt.Errorf("%w (the capture is %s, the request says %s)", ErrOrientation, orientation, want)
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return Result{}, fmt.Errorf("decode the capture: %w", err)
	}

	redacted := 0
	if p.redactor != nil {
		denied, err := p.redactor.Check(hints.Package)
		if err != nil {
			return Result{}, err
		}
		regions := hints.scaledTo(srcW, srcH)
		if denied {
			regions = []Region{{W: srcW, H: srcH}}
		}
		if len(regions) > 0 {
			img, redacted = p.redactor.Mask(img, regions)
		}
	}

	region := Region{W: srcW, H: srcH}
	if req.Region != nil {
		clipped, ok := req.Region.Intersect(image.Rect(0, 0, srcW, srcH))
		if !ok {
			return Result{}, fmt.Errorf("region %s is outside the %dx%d screen", req.Region, srcW, srcH)
		}
		img = cropImage(img, clipped.Rect())
		region = clipped
	}
	if !region.Valid() {
		return Result{}, fmt.Errorf("region %s is empty", region)
	}

	imgW, imgH := img.Bounds().Dx(), img.Bounds().Dy()
	scale := 1.0
	if spec.MaxWidth > 0 {
		scale = min(scale, float64(spec.MaxWidth)/float64(imgW))
	}
	if spec.MaxHeight > 0 {
		scale = min(scale, float64(spec.MaxHeight)/float64(imgH))
	}
	scale = min(scale, 1)
	width := max(1, int(math.Round(float64(imgW)*scale)))
	height := max(1, int(math.Round(float64(imgH)*scale)))
	if scale < 1 {
		img = scaleImage(img, width, height)
	}

	format := spec.Format
	quality := spec.Quality
	if format == "jpeg" && quality <= 0 {
		quality = 80
	}
	limit := min(spec.MaxBytes, p.maxBytes)
	data, err := encodeImage(img, format, quality)
	if err != nil {
		return Result{}, err
	}
	for attempt := 0; len(data) > limit && attempt < 12; attempt++ {
		if format == "jpeg" && quality > 25 {
			quality = max(25, quality*4/5)
		} else if width > 64 && height > 32 {
			width = max(64, width*3/4)
			height = max(32, height*3/4)
			img = scaleImage(img, width, height)
		} else {
			break
		}
		if data, err = encodeImage(img, format, quality); err != nil {
			return Result{}, err
		}
	}
	if len(data) > limit {
		return Result{}, fmt.Errorf("the capture is %d bytes as %s; the limit is %d bytes", len(data), format, limit)
	}

	at := p.now()
	frame := Frame{
		ID:           FrameID(data),
		Data:         data,
		Width:        width,
		Height:       height,
		SourceWidth:  srcW,
		SourceHeight: srcH,
		Orientation:  orientation,
		Hash:         Hash(data),
		RawHash:      rawHash,
		RenderKey:    renderKey,
		At:           at,
		DisplayID:    req.DisplayID,
		Profile:      spec.Name,
		Region:       region,
		Redacted:     redacted,
		Format:       format,
	}
	resp := Response{
		Width:        width,
		Height:       height,
		Bytes:        len(data),
		Format:       format,
		FrameID:      frame.ID,
		Hash:         frame.Hash,
		Orientation:  string(orientation),
		Profile:      string(spec.Name),
		SourceWidth:  srcW,
		SourceHeight: srcH,
		Full:         true,
		Redacted:     redacted,
		DisplayID:    req.DisplayID,
		At:           at.UTC().Format(time.RFC3339Nano),
	}
	if req.Region != nil {
		r := region
		resp.Region = &r
	}

	// A delta only makes sense against the frame the client says it has.
	if req.Tiles && !req.Full && req.LastFrameID != "" {
		if prev, ok := p.cache.Latest(scope); ok && prev.ID == req.LastFrameID && prev.Width == width && prev.Height == height {
			if fullImg, _, err := image.Decode(bytes.NewReader(data)); err == nil {
				data, resp = p.delta(prev, fullImg, resp, data)
			}
		}
	}

	// The same picture can come from a differently encoded capture: the raw
	// hash missed it, the content address does not.
	if req.LastFrameID != "" && req.LastFrameID == frame.ID && !req.Full {
		p.cache.Put(scope, frame)
		return Result{Response: unchangedResponse(frame), Frame: frame}, nil
	}

	p.cache.Put(scope, frame)
	return Result{Response: resp, Data: data, Frame: frame}, nil
}

// delta replaces a full picture with changed tiles when that is smaller. It
// returns the payload to send and the header that describes it.
//
// It compares the picture the client would have (the decoded previous frame)
// with the picture it would get (the decoded new frame), not with the lossless
// intermediate: a JPEG round trip changes every pixel a little, and a plain
// pixel diff would call every tile changed. Tiles are PNG so that applying
// them rebuilds the full frame exactly; when they are not smaller, the full
// frame is sent instead.
func (p *Pipeline) delta(prev Frame, full image.Image, resp Response, fullData []byte) ([]byte, Response) {
	prevImg, _, err := image.Decode(bytes.NewReader(prev.Data))
	if err != nil {
		return fullData, resp
	}
	changed, needsFull := DiffTiles(prevImg, full, p.tileSize)
	if needsFull || len(changed) == 0 {
		return fullData, resp
	}
	tiles, payload, err := EncodeTiles(full, changed, "png", 0)
	if err != nil || len(payload) >= len(fullData) {
		return fullData, resp
	}
	resp.Format = "tiles"
	resp.Bytes = len(payload)
	resp.Tiles = tiles
	resp.Full = false
	return payload, resp
}

// unchangedResponse describes a frame the client already has: no bytes, the
// same identity and geometry.
func unchangedResponse(f Frame) Response {
	format := f.Format
	if format == "" {
		format = "jpeg"
	}
	return Response{
		Width:        f.Width,
		Height:       f.Height,
		Bytes:        0,
		Format:       format,
		FrameID:      f.ID,
		Unchanged:    true,
		Hash:         f.Hash,
		Orientation:  string(f.Orientation),
		Profile:      string(f.Profile),
		SourceWidth:  f.SourceWidth,
		SourceHeight: f.SourceHeight,
		Full:         false,
		Redacted:     f.Redacted,
		DisplayID:    f.DisplayID,
		At:           f.At.UTC().Format(time.RFC3339Nano),
	}
}

// resolveSpec combines a profile with the explicit fields of a request. A
// profile is a ceiling: explicit fields may tighten it, never loosen it. A
// request without a profile keeps the old defaults exactly.
func resolveSpec(req Request) (Spec, error) {
	legacy := strings.TrimSpace(req.Profile) == ""
	var spec Spec
	if legacy {
		spec = Legacy()
	} else {
		named, err := Resolve(req.Profile)
		if err != nil {
			return Spec{}, err
		}
		spec = named
	}
	if req.MaxWidth > 0 {
		if legacy {
			spec.MaxWidth = min(req.MaxWidth, 1920)
		} else if spec.MaxWidth == 0 || req.MaxWidth < spec.MaxWidth {
			spec.MaxWidth = req.MaxWidth
		}
	}
	if req.MaxHeight > 0 {
		if legacy {
			spec.MaxHeight = min(req.MaxHeight, 1200)
		} else if spec.MaxHeight == 0 || req.MaxHeight < spec.MaxHeight {
			spec.MaxHeight = req.MaxHeight
		}
	}
	if req.MaxBytes > 0 {
		spec.MaxBytes = min(req.MaxBytes, MaxBytes)
	}
	if req.Quality > 0 {
		if legacy {
			spec.Quality = req.Quality
		} else {
			spec.Quality = min(spec.Quality, req.Quality)
		}
	}
	if req.Format != "" {
		spec.Format = NormalizeFormat(req.Format)
	}
	if spec.Name == ProfileRaw {
		// raw is exact pixels: a lossy format or a scale would contradict it.
		spec.Format = "png"
		spec.MaxWidth, spec.MaxHeight, spec.Quality = 0, 0, 0
	}
	if spec.Format != "png" && spec.Format != "jpeg" {
		return Spec{}, fmt.Errorf("unknown picture format %q (want png or jpeg)", spec.Format)
	}
	if spec.MaxBytes <= 0 || spec.MaxBytes > MaxBytes {
		spec.MaxBytes = MaxBytes
	}
	return spec, nil
}

// renderKey names everything besides the pixels that changes the answer.
func renderKey(spec Spec, req Request, hints Hints) string {
	region := ""
	if req.Region != nil {
		region = req.Region.String()
	}
	return fmt.Sprintf("%s|%s|%d|%d|%d|%d|%s|%s|%d",
		spec.Name, spec.Format, spec.MaxWidth, spec.MaxHeight, spec.Quality, spec.MaxBytes,
		region, hints.Hash(), req.DisplayID)
}

// encodeImage writes img in format.
func encodeImage(img image.Image, format string, quality int) ([]byte, error) {
	var buf bytes.Buffer
	var err error
	switch format {
	case "png":
		err = png.Encode(&buf, img)
	case "jpeg":
		err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: min(max(quality, 1), 100)})
	default:
		return nil, fmt.Errorf("unknown picture format %q (want png or jpeg)", format)
	}
	if err != nil {
		return nil, fmt.Errorf("encode the capture: %w", err)
	}
	return buf.Bytes(), nil
}

// scaleImage averages the source pixels each target pixel covers, which keeps
// small text readable instead of dropping every other row.
func scaleImage(img image.Image, width, height int) image.Image {
	b := img.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if width == sw && height == sh {
		return img
	}
	dst := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		y0 := b.Min.Y + y*sh/height
		y1 := b.Min.Y + (y+1)*sh/height
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for x := 0; x < width; x++ {
			x0 := b.Min.X + x*sw/width
			x1 := b.Min.X + (x+1)*sw/width
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var rr, gg, bb, aa, n uint32
			for py := y0; py < y1; py++ {
				for px := x0; px < x1; px++ {
					r, g, bl, a := img.At(px, py).RGBA()
					rr += r
					gg += g
					bb += bl
					aa += a
					n++
				}
			}
			if n == 0 {
				continue
			}
			dst.SetRGBA(x, y, color.RGBA{R: uint8(rr / n >> 8), G: uint8(gg / n >> 8), B: uint8(bb / n >> 8), A: uint8(aa / n >> 8)})
		}
	}
	return dst
}
