package core

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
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

// The stream services of a perekat link. task.run is built in; compute.v1 is
// installed by the daemon assembly; fs.v1 and screen.v1 are served here.
const (
	taskService    = "task.run"
	computeService = compute.ServiceCompute
	fsService      = "fs.v1"
	screenService  = "screen.v1"
)

// streamLink feeds the mux the perekat.stream packets forwarded by the link's
// read loop, while leaving ordinary packets to the core.
type streamLink struct {
	l  *link.Link
	in <-chan protocol.Packet
}

func (s streamLink) Send(p protocol.Packet) error { return s.l.Send(p) }

func (s streamLink) Receive() (protocol.Packet, error) {
	select {
	case p, ok := <-s.in:
		if !ok {
			return protocol.Packet{}, io.EOF
		}
		return p, nil
	case <-s.l.Done():
		return protocol.Packet{}, io.EOF
	}
}

func (s streamLink) Done() <-chan struct{} { return s.l.Done() }

// Close does nothing: the link is shared with the core, which closes it.
func (s streamLink) Close() error { return nil }

func (s streamLink) SetWriteDeadline(t time.Time) error { return s.l.SetWriteDeadline(t) }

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
		Link:       streamLink{l: l, in: in},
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
		fsService: c.fsStreamHandler(l),
	}
	if svc := c.streamServicesFor(); svc != nil {
		if svc.Compute != nil {
			handlers[computeService] = svc.Compute(l.Peer)
		}
		if svc.Screen != nil {
			handlers[screenService] = svc.Screen(l.Peer)
		}
	}
	for name, h := range handlers {
		if err := m.Handle(name, h); err != nil {
			c.log.Debug("stream service not registered", "device", l.Peer.DeviceName, "service", name, "err", err)
			go m.Close()
			return nil, nil
		}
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
	case computeService, screenService:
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

// --- fs.v1: whole files over a mux stream -----------------------------------

// fsStreamChunk is how many bytes one stream frame carries.
const fsStreamChunk = 64 << 10

// fsStreamRequest is the header line of an fs.v1 stream.
type fsStreamRequest struct {
	// Op is "put" (the sender writes a file here) or "get" (the sender reads
	// one from here). After the header a put carries the raw bytes.
	Op     string `json:"op"`
	Path   string `json:"path"`
	Offset int64  `json:"offset,omitempty"`
}

// fsStreamHandler serves fs.v1 for one link. Every operation goes through
// serveFS, so the file access settings, the shares and the path sandbox apply
// exactly as they do to perekat.fs packets.
func (c *Core) fsStreamHandler(l *link.Link) stream.ServiceHandler {
	return func(ctx context.Context, s stream.Stream) error {
		br := bufio.NewReaderSize(s, fsStreamChunk)
		line, err := br.ReadBytes('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("fs stream: read request: %w", err)
		}
		var req fsStreamRequest
		if err := json.Unmarshal(line, &req); err != nil {
			return fmt.Errorf("fs stream: decode request: %w", err)
		}
		switch req.Op {
		case "put":
			return c.fsStreamPut(ctx, l, br, req)
		case "get":
			return c.fsStreamGet(ctx, l, s, req)
		default:
			return fmt.Errorf("fs stream: unknown operation %q", req.Op)
		}
	}
}

// fsStreamPut writes the bytes of a stream into a file, chunk by chunk: the
// whole file is never held in memory.
func (c *Core) fsStreamPut(ctx context.Context, l *link.Link, r io.Reader, req fsStreamRequest) error {
	offset := max(req.Offset, 0)
	if offset == 0 {
		if _, err := c.serveFS(ctx, l, FSRequest{Op: "create", Path: req.Path}, false); err != nil {
			return err
		}
	}
	buf := make([]byte, fsStreamChunk)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := r.Read(buf)
		if n > 0 {
			if _, werr := c.serveFS(ctx, l, FSRequest{Op: "write", Path: req.Path, Offset: offset, Data: buf[:n]}, false); werr != nil {
				return werr
			}
			offset += int64(n)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
	}
	// A shorter file written over a longer one leaves no stale tail.
	_, err := c.serveFS(ctx, l, FSRequest{Op: "truncate", Path: req.Path, Size: offset}, false)
	return err
}

// fsStreamGet sends a file as raw bytes, chunk by chunk.
func (c *Core) fsStreamGet(ctx context.Context, l *link.Link, s stream.Stream, req fsStreamRequest) error {
	offset := max(req.Offset, 0)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		res, err := c.serveFS(ctx, l, FSRequest{Op: "read", Path: req.Path, Offset: offset, Length: fsStreamChunk}, false)
		if err != nil {
			return err
		}
		if len(res.Data) == 0 {
			break
		}
		if _, err := s.Write(res.Data); err != nil {
			return err
		}
		offset += int64(len(res.Data))
		if len(res.Data) < fsStreamChunk {
			break
		}
	}
	return s.CloseWrite()
}

// --- screen.v1: a bounded screenshot ----------------------------------------

// Hard caps of a remote screenshot. A request may ask for less, never more.
const (
	MaxScreenWidth  = 1920
	MaxScreenHeight = 1080
	MaxScreenBytes  = 4 << 20
)

// screenRequest is the header line of a screen.v1 stream.
type screenRequest struct {
	MaxWidth  int `json:"maxWidth,omitempty"`
	MaxHeight int `json:"maxHeight,omitempty"`
	MaxBytes  int `json:"maxBytes,omitempty"`
}

// screenHeader is the answer line; the PNG follows when Error is empty.
type screenHeader struct {
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Bytes  int    `json:"bytes"`
	Error  string `json:"error,omitempty"`
}

// ScreenHandler serves screen.v1: it asks authorize, captures the screen with
// capture and sends a PNG that fits the requested and hard limits. A capture
// that is too large is refused rather than scaled, so a remote peer never
// chooses how much memory the picture costs.
func ScreenHandler(authorize func(context.Context) error, capture func() ([]byte, error)) stream.ServiceHandler {
	return func(ctx context.Context, s stream.Stream) error {
		br := bufio.NewReaderSize(s, 4096)
		line, err := br.ReadBytes('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("screen stream: read request: %w", err)
		}
		var req screenRequest
		if len(bytes.TrimSpace(line)) > 0 {
			if err := json.Unmarshal(line, &req); err != nil {
				return fmt.Errorf("screen stream: decode request: %w", err)
			}
		}
		maxW := clampScreenLimit(req.MaxWidth, MaxScreenWidth)
		maxH := clampScreenLimit(req.MaxHeight, MaxScreenHeight)
		maxB := clampScreenLimit(req.MaxBytes, MaxScreenBytes)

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
		data, err := capture()
		if err != nil {
			return fail(err)
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return fail(fmt.Errorf("not a PNG: %w", err))
		}
		if cfg.Width > maxW || cfg.Height > maxH || len(data) > maxB {
			return fail(fmt.Errorf("capture is %dx%d, %d bytes; the limit is %dx%d, %d bytes",
				cfg.Width, cfg.Height, len(data), maxW, maxH, maxB))
		}
		if err := json.NewEncoder(s).Encode(screenHeader{Width: cfg.Width, Height: cfg.Height, Bytes: len(data)}); err != nil {
			return err
		}
		if _, err := s.Write(data); err != nil {
			return err
		}
		return s.CloseWrite()
	}
}

// clampLimit bounds a requested limit: zero or negative means the hard cap.
func clampScreenLimit(want, hard int) int {
	if want <= 0 || want > hard {
		return hard
	}
	return want
}

// CaptureScreen is the platform capture the daemon passes to ScreenHandler.
func CaptureScreen() ([]byte, error) { return desktop.Capture() }
