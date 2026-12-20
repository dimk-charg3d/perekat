package core

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/charg3d/perekat/internal/compute"
	"github.com/charg3d/perekat/internal/desktop"
	"github.com/charg3d/perekat/internal/event"
	"github.com/charg3d/perekat/internal/link"
	"github.com/charg3d/perekat/internal/protocol"
	"github.com/charg3d/perekat/internal/stream"
	"github.com/charg3d/perekat/internal/task"
)

// The stream services of a perekat link. task.run is built in; compute.v1,
// screen.v1 and input.v1 are installed by the daemon assembly.
const (
	taskService    = "task.run"
	computeService = compute.ServiceCompute
	screenService  = "screen.v1"
	inputService   = "input.v1"
)

// maxStreamHeader bounds the one JSON line a stream service reads before it
// knows what to do. A stream has no packet limit, so without it a peer could
// grow the reader's buffer until memory runs out.
const maxStreamHeader = 4 << 20

// errStreamHeaderTooLarge is returned for a request line above
// maxStreamHeader.
var errStreamHeaderTooLarge = errors.New("stream request is too large")

// readStreamLine reads one line of at most limit bytes. Like
// bufio.Reader.ReadBytes it returns a last line at EOF together with io.EOF,
// but it never buffers more than limit bytes.
func readStreamLine(br *bufio.Reader, limit int) ([]byte, error) {
	return readStreamLineInto(br, limit, nil)
}

// readStreamLineInto is readStreamLine with a caller-owned buffer: the line is
// appended to reuse and the same slice is returned, so a stream that serves
// many requests in a row allocates only while the line grows. The returned
// bytes are valid until reuse is written to again; the caller must not keep
// them past that point.
func readStreamLineInto(br *bufio.Reader, limit int, reuse []byte) ([]byte, error) {
	line := reuse[:0]
	for {
		chunk, err := br.ReadSlice('\n')
		if len(line)+len(chunk) > limit {
			return nil, errStreamHeaderTooLarge
		}
		line = append(line, chunk...)
		switch err {
		case bufio.ErrBufferFull:
			continue
		case nil:
			return line, nil
		default:
			return line, err
		}
	}
}

// streamLink feeds the mux the perekat.stream packets forwarded by the link's
// read loop, while leaving ordinary packets to the core.
type streamLink struct {
	l      *link.Link
	in     <-chan protocol.Packet
	closed chan struct{}
	once   sync.Once
}

func newStreamLink(l *link.Link, in <-chan protocol.Packet) *streamLink {
	return &streamLink{l: l, in: in, closed: make(chan struct{})}
}

func (s *streamLink) Send(p protocol.Packet) error {
	select {
	case <-s.closed:
		return io.EOF
	default:
		return s.l.Send(p)
	}
}

func (s *streamLink) Receive() (protocol.Packet, error) {
	select {
	case p, ok := <-s.in:
		if !ok {
			return protocol.Packet{}, io.EOF
		}
		return p, nil
	case <-s.l.Done():
		return protocol.Packet{}, io.EOF
	case <-s.closed:
		return protocol.Packet{}, io.EOF
	}
}

func (s *streamLink) Done() <-chan struct{} { return s.l.Done() }

// Close stops the mux side of the link. The link itself belongs to the core,
// which closes it, so the read loop of the mux is ended through closed.
func (s *streamLink) Close() error {
	s.once.Do(func() { close(s.closed) })
	return nil
}

func (s *streamLink) SetWriteDeadline(t time.Time) error { return s.l.SetWriteDeadline(t) }

// StreamServices are the stream services a daemon installs on a core besides
// the built-in ones. A nil factory leaves that service off, and a peer opening
// it is rejected.
//
// The factories receive the peer, so a handler can bind its policy checks and
// its audit trail to the device that made the request.
type StreamServices struct {
	// Compute serves compute.v1. The daemon builds it from the compute
	// manager and the permission broker.
	Compute func(peer protocol.Identity) stream.ServiceHandler
	// Screen serves screen.v1. The daemon builds it from the broker and the
	// platform capture.
	Screen func(peer protocol.Identity) stream.ServiceHandler
	// Input serves input.v1. The daemon binds it to the broker and the
	// platform gesture injector.
	Input func(peer protocol.Identity) stream.ServiceHandler
}

// streamServicesFor holds the services of each core. It lives here, next to
// the mux, because Core has no field for them; a daemon installs one entry and
// keeps it for the life of the process.
var (
	streamServicesMu sync.Mutex
	streamServices   = map[*Core]*StreamServices{}
)

// SetStreamServices installs the extra stream services; nil removes them.
func (c *Core) SetStreamServices(s *StreamServices) {
	streamServicesMu.Lock()
	defer streamServicesMu.Unlock()
	if s == nil {
		delete(streamServices, c)
		return
	}
	streamServices[c] = s
}

// streamServicesFor returns the installed services, or nil.
func (c *Core) streamServicesFor() *StreamServices {
	streamServicesMu.Lock()
	defer streamServicesMu.Unlock()
	return streamServices[c]
}

// hasStreamService reports whether the named service is installed.
func (c *Core) hasStreamService(service string) bool {
	svc := c.streamServicesFor()
	if svc == nil {
		return false
	}
	switch service {
	case computeService:
		return svc.Compute != nil
	case screenService:
		return svc.Screen != nil
	case inputService:
		return svc.Input != nil
	}
	return false
}

// startMux creates the multiplexed stream layer for a paired link when both
// sides support it. It returns the mux and the channel the read loop must feed
// with perekat.stream packets, or nils when the old payload path is used.
func (c *Core) startMux(l *link.Link) (*stream.Mux, chan protocol.Packet) {
	id := l.Peer.DeviceID
	paired := c.trust.Matches(id, l.Cert.Raw)

	c.mu.Lock()
	defer c.mu.Unlock()
	d := c.devices[id]
	if d == nil || d.link != l || d.mux != nil || !paired ||
		!speaksPerekat(l.Peer) || !accepts(l.Peer, protocol.TypeStream) || !d.caps.Supports("stream", 1) {
		return nil, nil
	}

	in := make(chan protocol.Packet, 64)
	m, err := stream.New(stream.Config{
		Link:       newStreamLink(l, in),
		Peer:       l.Peer,
		Self:       c.links.Self,
		MaxStreams: d.caps.Limits.MaxStreams,
		Window:     d.caps.Limits.StreamWindow,
		FrameData:  stream.MaxFrameData,
		Authorize:  c.authorizeStream,
	})
	if err != nil {
		c.log.Debug("stream layer not started", "device", l.Peer.DeviceName, "err", err)
		return nil, nil
	}
	handlers := map[string]stream.ServiceHandler{
		taskService: func(ctx context.Context, s stream.Stream) error {
			return c.tasks.DispatchObserved(ctx, s, func(u task.Update) {
				c.bus.PublishTopic(event.TopicTaskState, u)
			})
		},
	}
	if svc := c.streamServicesFor(); svc != nil {
		if svc.Compute != nil {
			handlers[computeService] = svc.Compute(l.Peer)
		}
		if svc.Screen != nil {
			handlers[screenService] = svc.Screen(l.Peer)
		}
		if svc.Input != nil {
			handlers[inputService] = svc.Input(l.Peer)
		}
	}
	for name, h := range handlers {
		if err := m.Handle(name, h); err != nil {
			c.log.Debug("stream service not registered", "device", l.Peer.DeviceName, "service", name, "err", err)
			go m.Close()
			return nil, nil
		}
	}
	if err := c.registerFSStream(l, m); err != nil {
		c.log.Debug("file service not registered", "device", l.Peer.DeviceName, "err", err)
		go m.Close()
		return nil, nil
	}
	d.mux = m
	return m, in
}

// authorizeStream is the allowlist of stream services. A service is reachable
// only when a handler is installed for it, so a peer cannot open a service the
// daemon does not serve.
func (c *Core) authorizeStream(peer protocol.Identity, service string) error {
	switch service {
	case taskService, fsService:
		return nil
	case computeService, screenService, inputService:
		if c.hasStreamService(service) {
			return nil
		}
	}
	return fmt.Errorf("stream service %q is not allowed", service)
}

// taskHealth is the task service that reports the link health of this device.
// It is the first tenant of the task layer and proves the lifecycle end to end.
func (c *Core) taskHealth(ctx context.Context, req task.Request, emit func(task.Update)) (json.RawMessage, error) {
	emit(task.Update{State: task.StateRunning, Progress: 0.5, Message: "collecting link health"})
	c.mu.Lock()
	out := make([]LinkHealth, 0, len(c.devices))
	for _, d := range c.devices {
		if d.link != nil {
			out = append(out, *health(d))
		}
	}
	c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	emit(task.Update{State: task.StateRunning, Progress: 1, Message: "done"})
	return json.Marshal(out)
}

// --- screen.v1: a bounded screenshot ----------------------------------------

// Bounds of a remote screenshot. A request may ask for less, never more.
const (
	// DefaultScreenWidth is the widest picture sent when none is asked.
	DefaultScreenWidth = 1600
	MaxScreenWidth     = 1920
	MaxScreenHeight    = 1200
	MaxScreenBytes     = 4 << 20
	// MaxScreenPixels refuses to decode a picture larger than this: a broken
	// or hostile capture must not exhaust the daemon's memory.
	MaxScreenPixels = 40 << 20
	// DefaultScreenQuality is the JPEG quality when none is asked.
	DefaultScreenQuality = 80
	DefaultScreenTimeout = 15 * time.Second
	MaxScreenTimeout     = 60 * time.Second
	MinScreenTimeout     = time.Second
)

// screenReaders reuses the buffered reader of screen.v1 streams. A screen
// request is a single small header line, but every capture would otherwise
// allocate a fresh 4 KiB buffer for it.
var screenReaders = sync.Pool{New: func() any { return bufio.NewReaderSize(emptyReader{}, 4096) }}

// emptyReader is the idle source of a pooled buffered reader: Reset needs some
// reader, and this one holds nothing, so the pool does not keep a stream alive.
type emptyReader struct{}

func (emptyReader) Read([]byte) (int, error) { return 0, io.EOF }

// screenRequest is the header line of a screen.v1 stream.
type screenRequest struct {
	MaxWidth  int    `json:"maxWidth,omitempty"`
	MaxHeight int    `json:"maxHeight,omitempty"`
	MaxBytes  int    `json:"maxBytes,omitempty"`
	Format    string `json:"format,omitempty"` // png or jpeg
	Quality   int    `json:"quality,omitempty"`
	TimeoutMs int    `json:"timeoutMs,omitempty"`
}

// screenHeader is the answer line; the picture follows when Error is empty.
type screenHeader struct {
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Bytes  int    `json:"bytes"`
	Format string `json:"format,omitempty"`
	Error  string `json:"error,omitempty"`
}

// ScreenHandler serves screen.v1: it asks authorize, captures the screen with
// capture and sends a picture that fits the requested and hard bounds. The
// format is png or jpeg (quality 80 by default), and the capture is bounded by
// a timeout so a stuck platform tool cannot hold the stream forever.
func ScreenHandler(authorize func(context.Context) error, capture func(context.Context) ([]byte, error)) stream.ServiceHandler {
	return func(ctx context.Context, s stream.Stream) error {
		br := screenReaders.Get().(*bufio.Reader)
		br.Reset(s)
		defer func() {
			br.Reset(emptyReader{})
			screenReaders.Put(br)
		}()
		line, err := readStreamLine(br, maxStreamHeader)
		if err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("screen stream: read request: %w", err)
		}
		var req screenRequest
		if len(bytes.TrimSpace(line)) > 0 {
			if err := json.Unmarshal(line, &req); err != nil {
				return fmt.Errorf("screen stream: decode request: %w", err)
			}
		}
		maxW := screenWidth(req.MaxWidth)
		maxH := clampScreenLimit(req.MaxHeight, MaxScreenHeight)
		maxB := clampScreenLimit(req.MaxBytes, MaxScreenBytes)
		format := screenFormat(req.Format)
		quality := req.Quality
		if quality <= 0 {
			quality = DefaultScreenQuality
		}
		timeout := screenTimeout(req.TimeoutMs)

		fail := func(err error) error {
			_ = json.NewEncoder(s).Encode(screenHeader{Error: err.Error()})
			return nil
		}
		if authorize != nil {
			if err := authorize(ctx); err != nil {
				return fail(err)
			}
		}
		if capture == nil {
			return fail(errors.New("screen capture is not available on this device"))
		}
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		raw, err := capture(ctx)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return fail(fmt.Errorf("screen capture took longer than %s", timeout))
			}
			return fail(err)
		}
		data, width, height, err := EncodeScreen(raw, maxW, maxH, maxB, format, quality)
		if err != nil {
			return fail(err)
		}
		if err := json.NewEncoder(s).Encode(screenHeader{Width: width, Height: height, Bytes: len(data), Format: format}); err != nil {
			return err
		}
		if _, err := s.Write(data); err != nil {
			return err
		}
		return s.CloseWrite()
	}
}

// screenWidth bounds a requested width: zero means 1600 and anything wider is
// cut to the hard cap.
func screenWidth(want int) int {
	if want <= 0 {
		return DefaultScreenWidth
	}
	return min(want, MaxScreenWidth)
}

// screenFormat normalizes the picture format; an unknown name is refused by
// EncodeScreen rather than silently replaced.
func screenFormat(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return "jpeg"
	}
	return name
}

// screenTimeout bounds a capture: one second to a minute, 15 seconds by
// default.
func screenTimeout(ms int) time.Duration {
	if ms <= 0 {
		return DefaultScreenTimeout
	}
	d := time.Duration(ms) * time.Millisecond
	return min(max(d, MinScreenTimeout), MaxScreenTimeout)
}

// clampScreenLimit bounds a requested limit: zero or negative means the hard
// cap.
func clampScreenLimit(want, hard int) int {
	if want <= 0 || want > hard {
		return hard
	}
	return want
}

// EncodeScreen turns a captured picture (PNG or JPEG) into one that fits the
// bounds: it is scaled down to maxW x maxH, then encoded as format (png or
// jpeg at quality). A picture that is already a small enough PNG is returned
// untouched.
func EncodeScreen(raw []byte, maxW, maxH, maxBytes int, format string, quality int) ([]byte, int, int, error) {
	if format != "png" && format != "jpeg" {
		return nil, 0, 0, fmt.Errorf("unknown picture format %q (want png or jpeg)", format)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("the capture is not an image: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > MaxScreenPixels {
		return nil, 0, 0, fmt.Errorf("the capture is %dx%d, too large to decode", cfg.Width, cfg.Height)
	}
	scale := float64(maxW) / float64(cfg.Width)
	if maxH > 0 {
		scale = min(scale, float64(maxH)/float64(cfg.Height))
	}
	scale = min(scale, 1)
	isPNG := bytes.HasPrefix(raw, []byte("\x89PNG\r\n\x1a\n"))
	if scale >= 1 && format == "png" && isPNG {
		if len(raw) > maxBytes {
			return nil, 0, 0, fmt.Errorf("the capture is %d bytes; the limit is %d bytes", len(raw), maxBytes)
		}
		return raw, cfg.Width, cfg.Height, nil
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("decode the capture: %w", err)
	}
	width, height := cfg.Width, cfg.Height
	if scale < 1 {
		width = max(1, int(float64(cfg.Width)*scale))
		height = max(1, int(float64(cfg.Height)*scale))
		img = scaleImage(img, width, height)
	}
	var out bytes.Buffer
	// The re-encoded picture is usually smaller than the capture it came
	// from; growing once up front avoids the repeated doubling of Buffer.
	out.Grow(min(maxBytes, len(raw)))
	if format == "png" {
		err = png.Encode(&out, img)
	} else {
		err = jpeg.Encode(&out, img, &jpeg.Options{Quality: min(max(quality, 1), 100)})
	}
	if err != nil {
		return nil, 0, 0, fmt.Errorf("encode the capture: %w", err)
	}
	if out.Len() > maxBytes {
		return nil, 0, 0, fmt.Errorf("the capture is %d bytes as %s; the limit is %d bytes", out.Len(), format, maxBytes)
	}
	return out.Bytes(), width, height, nil
}

// scaleImage resizes with four samples per pixel, which softens what plain
// skipping would alias.
func scaleImage(img image.Image, w, h int) image.Image {
	b := img.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	if src, ok := img.(*image.RGBA); ok {
		scaleRGBA(src, dst, b, w, h)
		return dst
	}
	sw, sh := b.Dx(), b.Dy()
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var r, g, bl, a uint32
			for _, o := range [4][2]float64{{0.25, 0.25}, {0.75, 0.25}, {0.25, 0.75}, {0.75, 0.75}} {
				sx := b.Min.X + int((float64(x)+o[0])*float64(sw)/float64(w))
				sy := b.Min.Y + int((float64(y)+o[1])*float64(sh)/float64(h))
				pr, pg, pb, pa := img.At(min(sx, b.Max.X-1), min(sy, b.Max.Y-1)).RGBA()
				r, g, bl, a = r+pr, g+pg, bl+pb, a+pa
			}
			dst.SetRGBA(x, y, color.RGBA{R: uint8(r >> 10), G: uint8(g >> 10), B: uint8(bl >> 10), A: uint8(a >> 10)})
		}
	}
	return dst
}

// scaleRGBA is scaleImage for an *image.RGBA source. It reads the four samples
// straight from Pix: going through image.Image.At boxes every sample in a
// color.Color interface, which was millions of allocations per capture.
func scaleRGBA(src, dst *image.RGBA, b image.Rectangle, w, h int) {
	sw, sh := b.Dx(), b.Dy()
	offsets := [4][2]float64{{0.25, 0.25}, {0.75, 0.25}, {0.25, 0.75}, {0.75, 0.75}}
	// A sample position depends on one axis only, so the columns and rows are
	// worked out once instead of four times per output pixel.
	xs := make([][4]int, w)
	ys := make([][4]int, h)
	for x := range xs {
		for k, o := range offsets {
			xs[x][k] = min(b.Min.X+int((float64(x)+o[0])*float64(sw)/float64(w)), b.Max.X-1)
		}
	}
	for y := range ys {
		for k, o := range offsets {
			ys[y][k] = min(b.Min.Y+int((float64(y)+o[1])*float64(sh)/float64(h)), b.Max.Y-1)
		}
	}
	for y := 0; y < h; y++ {
		row := ys[y]
		for x := 0; x < w; x++ {
			col := xs[x]
			var r, g, bl, a uint32
			for k := 0; k < 4; k++ {
				i := src.PixOffset(col[k], row[k])
				r += uint32(src.Pix[i])
				g += uint32(src.Pix[i+1])
				bl += uint32(src.Pix[i+2])
				a += uint32(src.Pix[i+3])
			}
			j := dst.PixOffset(x, y)
			dst.Pix[j+0] = uint8(r >> 2)
			dst.Pix[j+1] = uint8(g >> 2)
			dst.Pix[j+2] = uint8(bl >> 2)
			dst.Pix[j+3] = uint8(a >> 2)
		}
	}
}

// ScreenOptions bounds a screenshot a client asks for.
type ScreenOptions struct {
	MaxWidth  int
	MaxHeight int
	MaxBytes  int
	Format    string
	Quality   int
	Timeout   time.Duration
}

// ScreenInfo is the header of a screenshot answer.
type ScreenInfo struct {
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Bytes  int    `json:"bytes"`
	Format string `json:"format,omitempty"`
}

// RequestScreen asks for a screenshot over an open screen.v1 stream and reads
// the whole answer.
func RequestScreen(ctx context.Context, s stream.Stream, opts ScreenOptions) (ScreenInfo, []byte, error) {
	req := screenRequest{
		MaxWidth:  opts.MaxWidth,
		MaxHeight: opts.MaxHeight,
		MaxBytes:  opts.MaxBytes,
		Format:    opts.Format,
		Quality:   opts.Quality,
	}
	if opts.Timeout > 0 {
		req.TimeoutMs = int(opts.Timeout / time.Millisecond)
	}
	if err := json.NewEncoder(s).Encode(req); err != nil {
		return ScreenInfo{}, nil, fmt.Errorf("screen: send request: %w", err)
	}
	br := bufio.NewReaderSize(s, 64<<10)
	line, err := readStreamLine(br, maxStreamHeader)
	if err != nil && !errors.Is(err, io.EOF) {
		return ScreenInfo{}, nil, fmt.Errorf("screen: read answer: %w", err)
	}
	var head screenHeader
	if err := json.Unmarshal(line, &head); err != nil {
		return ScreenInfo{}, nil, fmt.Errorf("screen: decode answer: %w", err)
	}
	if head.Error != "" {
		return ScreenInfo{}, nil, errors.New(head.Error)
	}
	if head.Bytes < 0 || head.Bytes > MaxScreenBytes {
		return ScreenInfo{}, nil, fmt.Errorf("screen: the answer claims %d bytes", head.Bytes)
	}
	data := make([]byte, head.Bytes)
	if _, err := io.ReadFull(br, data); err != nil {
		return ScreenInfo{}, nil, fmt.Errorf("screen: read picture: %w", err)
	}
	return ScreenInfo{Width: head.Width, Height: head.Height, Bytes: head.Bytes, Format: head.Format}, data, nil
}

// CaptureScreen is the platform capture the daemon passes to ScreenHandler.
func CaptureScreen(context.Context) ([]byte, error) { return desktop.Capture() }

// --- opening streams to another device --------------------------------------

// OpenStream opens a stream service on a paired device named by query.
func (c *Core) OpenStream(ctx context.Context, query, service string) (stream.Stream, error) {
	c.mu.Lock()
	id, err := c.find(query)
	if err != nil {
		c.mu.Unlock()
		return nil, err
	}
	d := c.devices[id]
	if d == nil || d.link == nil {
		c.mu.Unlock()
		return nil, errors.New("device is not connected")
	}
	if !c.trust.Matches(id, d.link.Cert.Raw) {
		c.mu.Unlock()
		return nil, errors.New("device is not paired")
	}
	m := d.mux
	c.mu.Unlock()
	if m == nil {
		return nil, fmt.Errorf("streams are not available on %s", query)
	}
	return m.Open(ctx, stream.OpenOptions{Service: service})
}

// streamOpener opens services of one device; it satisfies the mux interface
// the compute client expects.
type streamOpener struct {
	core   *Core
	device string
}

// StreamOpener returns an opener for the device named by query.
func (c *Core) StreamOpener(query string) streamOpener {
	return streamOpener{core: c, device: query}
}

func (o streamOpener) Open(ctx context.Context, opts stream.OpenOptions) (stream.Stream, error) {
	return o.core.OpenStream(ctx, o.device, opts.Service)
}
