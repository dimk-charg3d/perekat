package stream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/charg3d/perekat/internal/protocol"
)

const (
	// openRate is the sustained number of incoming opens per second per peer.
	openRate = 10.0
	// openBurst is the number of incoming opens a peer may make back to back.
	openBurst = 10.0
	// maxQueuedSegments bounds the slice headers kept for received payloads.
	// Past it, payloads are coalesced into the last segment, so a peer sending
	// tiny frames cannot multiply the receive window's memory by a per-frame
	// header.
	maxQueuedSegments = 64
)

var (
	ErrClosed         = errors.New("mux closed")
	ErrPeerGone       = errors.New("peer disconnected")
	ErrTooManyStreams = errors.New("too many streams")
	ErrWindowExceeded = errors.New("peer exceeded window")
	ErrStreamReset    = errors.New("stream reset")
)

// Mux multiplexes streams over one link. It is safe for concurrent use.
type Mux struct {
	cfg  Config
	link Link

	ctx    context.Context
	cancel context.CancelFunc

	done chan struct{}
	once sync.Once

	errMu sync.Mutex
	err   error

	mu          sync.Mutex
	streams     map[uint64]*streamImpl
	handlers    map[string]ServiceHandler
	accept      chan *streamImpl
	nextID      uint64
	lastPeer    uint64
	vmu         sync.Mutex
	violations  int
	violationAt time.Time

	openMu     sync.Mutex
	openTokens float64
	openLast   time.Time

	writer *writer
	wg     sync.WaitGroup
}

// New starts a mux on cfg.Link. The mux owns the link and closes it on Close.
func New(cfg Config) (*Mux, error) {
	if cfg.Link == nil {
		return nil, errors.New("stream: nil link")
	}
	if cfg.Self.DeviceID == "" || cfg.Peer.DeviceID == "" {
		return nil, errors.New("stream: Self and Peer device ids are required")
	}
	if cfg.Self.DeviceID == cfg.Peer.DeviceID {
		return nil, errors.New("stream: Self and Peer must be different devices")
	}
	if cfg.Window <= 0 {
		cfg.Window = DefaultWindow
	}
	if cfg.MaxStreams <= 0 {
		cfg.MaxStreams = DefaultMaxStreams
	}
	if cfg.FrameData <= 0 || cfg.FrameData > MaxFrameData {
		cfg.FrameData = MaxFrameData
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = 10 * time.Second
	}
	switch {
	case cfg.IdleTimeout < 0:
		cfg.IdleTimeout = 0 // explicitly disabled
	case cfg.IdleTimeout == 0:
		cfg.IdleTimeout = DefaultIdleTimeout
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &Mux{
		cfg:        cfg,
		link:       cfg.Link,
		ctx:        ctx,
		cancel:     cancel,
		done:       make(chan struct{}),
		streams:    make(map[uint64]*streamImpl),
		handlers:   make(map[string]ServiceHandler),
		accept:     make(chan *streamImpl, cfg.MaxStreams),
		nextID:     localFirstID(cfg),
		openTokens: openBurst,
		openLast:   time.Now(),
	}
	m.writer = &writer{
		q:        make(chan outbound, cfg.MaxStreams*2+64),
		link:     cfg.Link,
		done:     m.done,
		deadline: cfg.WriteTimeout,
		fail:     m.fail,
	}
	m.wg.Add(2)
	go func() { defer m.wg.Done(); m.writer.run() }()
	go func() { defer m.wg.Done(); m.readLoop() }()
	if cfg.IdleTimeout > 0 {
		m.wg.Add(1)
		go func() { defer m.wg.Done(); m.reapLoop() }()
	}
	return m, nil
}

func localFirstID(cfg Config) uint64 {
	if cfg.Self.DeviceID < cfg.Peer.DeviceID {
		return 1 // odd
	}
	return 2 // even
}

func (m *Mux) peerOdd() bool {
	return m.cfg.Self.DeviceID > m.cfg.Peer.DeviceID
}

// Done is closed when the mux stops.
func (m *Mux) Done() <-chan struct{} { return m.done }

// ActiveStreams is the number of streams currently open.
func (m *Mux) ActiveStreams() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.streams)
}

// Err reports why the mux stopped, or nil while it runs.
func (m *Mux) Err() error {
	m.errMu.Lock()
	err := m.err
	m.errMu.Unlock()
	if err != nil {
		return err
	}
	select {
	case <-m.done:
		return ErrClosed
	default:
		return nil
	}
}

// Handle registers the handler for a service. Registering twice is an error.
func (m *Mux) Handle(service string, h ServiceHandler) error {
	if !validService(service) {
		return fmt.Errorf("%w: invalid service %q", ErrProtocol, service)
	}
	if h == nil {
		return errors.New("stream: nil handler")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.handlers[service]; ok {
		return fmt.Errorf("stream: handler for %s already registered", service)
	}
	m.handlers[service] = h
	return nil
}

// Open starts a stream to the peer and waits for the service name to be sent.
func (m *Mux) Open(ctx context.Context, opts OpenOptions) (Stream, error) {
	if !validService(opts.Service) {
		return nil, fmt.Errorf("%w: invalid service %q", ErrProtocol, opts.Service)
	}
	select {
	case <-m.done:
		return nil, m.Err()
	default:
	}
	window := opts.Window
	if window <= 0 {
		window = m.cfg.Window
	}
	m.mu.Lock()
	if len(m.streams) >= m.cfg.MaxStreams {
		m.mu.Unlock()
		return nil, ErrTooManyStreams
	}
	id := m.nextID
	m.nextID += 2
	s := m.newStream(id, opts.Service, 0, window)
	m.streams[id] = s
	m.mu.Unlock()

	if err := m.sendFrame(ctx, Frame{Stream: id, Kind: KindOpen, Service: opts.Service, Credit: window}); err != nil {
		s.Reset(err)
		return nil, err
	}
	if len(opts.Header) > 0 {
		if _, err := s.write(ctx, opts.Header); err != nil {
			s.Reset(err)
			return nil, err
		}
	}
	return s, nil
}

// Accept returns the next stream opened by the peer that has no handler.
func (m *Mux) Accept() (Stream, error) {
	select {
	case <-m.done:
		return nil, m.Err()
	default:
	}
	select {
	case s := <-m.accept:
		select {
		case <-m.done:
			s.abort(m.Err())
			return nil, m.Err()
		default:
			return s, nil
		}
	case <-m.done:
		return nil, m.Err()
	}
}

// Close stops the mux, resets open streams and closes the link.
func (m *Mux) Close() error {
	m.shutdown(ErrClosed)
	m.wg.Wait()
	return nil
}

func (m *Mux) newStream(id uint64, service string, sendCredit, window int) *streamImpl {
	ctx, cancel := context.WithCancel(m.ctx)
	return &streamImpl{
		mux:          m,
		id:           id,
		service:      service,
		ctx:          ctx,
		cancel:       cancel,
		notify:       make(chan struct{}),
		lastActivity: time.Now(),
		recvSeq:      1,
		recvCredit:   window,
		window:       window,
		sendCredit:   sendCredit,
		sendLimit:    sendCredit,
	}
}

func (m *Mux) sendFrame(ctx context.Context, f Frame) error {
	return m.writer.enqueue(ctx, f)
}

func (m *Mux) sendReset(id uint64, code string) {
	_ = m.writer.tryEnqueue(Frame{Stream: id, Kind: KindReset, Error: code})
}

func (m *Mux) remove(id uint64, s *streamImpl) {
	m.mu.Lock()
	if cur, ok := m.streams[id]; ok && cur == s {
		delete(m.streams, id)
	}
	m.mu.Unlock()
}

func (m *Mux) shutdown(err error) {
	m.once.Do(func() {
		m.errMu.Lock()
		m.err = err
		m.errMu.Unlock()
		close(m.done)
		m.cancel()
		m.mu.Lock()
		streams := make([]*streamImpl, 0, len(m.streams))
		for _, s := range m.streams {
			streams = append(streams, s)
		}
		m.streams = make(map[uint64]*streamImpl)
		m.mu.Unlock()
		for _, s := range streams {
			s.abort(err)
		}
		m.link.Close()
	})
}

func (m *Mux) fail(err error) {
	if errors.Is(err, ErrClosed) {
		m.shutdown(err)
		return
	}
	select {
	case <-m.link.Done():
		m.shutdown(ErrPeerGone)
	default:
		m.shutdown(err)
	}
}

// noteViolation records a protocol violation and reports whether the peer has
// crossed the limit of three per minute.
func (m *Mux) noteViolation() bool {
	m.vmu.Lock()
	defer m.vmu.Unlock()
	now := time.Now()
	if m.violationAt.IsZero() || now.Sub(m.violationAt) > time.Minute {
		m.violationAt = now
		m.violations = 0
	}
	m.violations++
	return m.violations >= 3
}

func (m *Mux) protocolViolation(s *streamImpl, code string, err error) {
	if err == nil {
		err = fmt.Errorf("%w: %s", ErrProtocol, code)
	}
	if s != nil {
		_ = s.Reset(&StreamError{Stream: s.id, Code: code, Err: err})
	}
	if m.noteViolation() {
		m.fail(err)
	}
}

func (m *Mux) readLoop() {
	for {
		p, err := m.link.Receive()
		if err != nil {
			m.fail(err)
			return
		}
		if p.Type != TypeStream {
			continue
		}
		f, err := DecodeFrame(p.Body)
		if err != nil {
			var partial struct {
				Stream uint64 `json:"stream"`
			}
			_ = json.Unmarshal(p.Body, &partial)
			if partial.Stream != 0 {
				m.protocolViolation(m.lookup(partial.Stream), "protocol", fmt.Errorf("%w: %v", ErrProtocol, err))
			} else if m.noteViolation() {
				m.fail(fmt.Errorf("%w: %v", ErrProtocol, err))
				return
			}
			continue
		}
		m.handleFrame(f)
	}
}

func (m *Mux) handleFrame(f Frame) {
	switch f.Kind {
	case KindOpen:
		m.handleOpen(f)
	case KindData:
		m.handleData(f)
	case KindWindow:
		m.handleWindow(f)
	case KindClose:
		m.handleClose(f)
	case KindReset:
		m.handleReset(f)
	}
}

func (m *Mux) handleOpen(f Frame) {
	m.mu.Lock()
	if f.Stream <= m.lastPeer || (f.Stream%2 == 1) != m.peerOdd() {
		m.mu.Unlock()
		m.sendReset(f.Stream, "protocol")
		m.protocolViolation(nil, "protocol", fmt.Errorf("%w: invalid stream id %d", ErrProtocol, f.Stream))
		return
	}
	if _, ok := m.streams[f.Stream]; ok {
		m.mu.Unlock()
		m.sendReset(f.Stream, "protocol")
		m.protocolViolation(nil, "protocol", fmt.Errorf("%w: duplicate stream %d", ErrProtocol, f.Stream))
		return
	}
	m.lastPeer = f.Stream
	m.mu.Unlock()

	// Bound the open rate before allocating anything or spawning a goroutine.
	if !m.allowOpen() {
		m.sendReset(f.Stream, "rate_limited")
		return
	}

	m.mu.Lock()
	select {
	case <-m.done:
		m.mu.Unlock()
		return
	default:
	}
	if len(m.streams) >= m.cfg.MaxStreams {
		m.mu.Unlock()
		m.sendReset(f.Stream, "too_many_streams")
		return
	}
	s := m.newStream(f.Stream, f.Service, f.Credit, m.cfg.Window)
	m.streams[f.Stream] = s
	h := m.handlers[f.Service]
	m.mu.Unlock()

	// Authorize, audit and the handler all run off the read loop so a slow
	// hook or handler cannot stall frames of other streams.
	go m.serve(s, h)
}

// allowOpen takes one token from the per-peer open bucket.
func (m *Mux) allowOpen() bool {
	m.openMu.Lock()
	defer m.openMu.Unlock()
	now := time.Now()
	m.openTokens += now.Sub(m.openLast).Seconds() * openRate
	if m.openTokens > openBurst {
		m.openTokens = openBurst
	}
	m.openLast = now
	if m.openTokens < 1 {
		return false
	}
	m.openTokens--
	return true
}

// serve runs the accepted-stream path for one open. Authorize always completes
// before the handler starts.
func (m *Mux) serve(s *streamImpl, h ServiceHandler) {
	if m.cfg.Authorize != nil {
		// Called without m.mu so the hook may use the mux itself.
		if err := m.cfg.Authorize(m.cfg.Peer, s.service); err != nil {
			_ = s.Reset(&StreamError{Stream: s.id, Code: "unauthorized", Err: err})
			return
		}
	}
	// The stream may have been reset or the mux closed while Authorize ran.
	select {
	case <-s.ctx.Done():
		return
	default:
	}

	if m.cfg.OnOpen != nil {
		m.cfg.OnOpen(StreamInfo{Peer: m.cfg.Peer, Stream: s.id, Service: s.service})
	}
	// Grant the opener the window it may use to send to us.
	if err := s.sendWindow(m.cfg.Window); err != nil {
		return
	}
	if h != nil {
		if err := h(s.ctx, s); err != nil {
			_ = s.Reset(err)
		} else {
			_ = s.CloseWrite()
		}
		return
	}
	select {
	case m.accept <- s:
	case <-m.done:
		s.abort(ErrClosed)
	default:
		_ = s.Reset(ErrTooManyStreams)
	}
}

func (m *Mux) handleData(f Frame) {
	s := m.lookup(f.Stream)
	if s == nil {
		m.mu.Lock()
		last := m.lastPeer
		m.mu.Unlock()
		// A peer-parity id above every id seen so far was never opened:
		// that is data before open. Anything else is a late frame for a
		// stream that is already removed, and is ignored.
		if (f.Stream%2 == 1) == m.peerOdd() && f.Stream > last {
			m.sendReset(f.Stream, "protocol")
			m.protocolViolation(nil, "protocol", fmt.Errorf("%w: data before open", ErrProtocol))
		}
		return
	}
	s.mu.Lock()
	switch {
	case s.resetErr != nil:
		s.mu.Unlock()
	case s.peerClosed:
		s.mu.Unlock()
		m.protocolViolation(s, "protocol", fmt.Errorf("%w: data after close", ErrProtocol))
	case f.Seq != s.recvSeq:
		want := s.recvSeq
		s.mu.Unlock()
		m.protocolViolation(s, "protocol", fmt.Errorf("%w: sequence %d, want %d", ErrProtocol, f.Seq, want))
	case len(f.Data) > s.recvCredit:
		s.mu.Unlock()
		m.protocolViolation(s, "window", ErrWindowExceeded)
	default:
		s.recvSeq++
		s.recvCredit -= len(f.Data)
		s.lastActivity = time.Now()
		s.enqueueLocked(f.Data)
		s.signal()
		s.mu.Unlock()
	}
}

func (m *Mux) handleWindow(f Frame) {
	s := m.lookup(f.Stream)
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.resetErr != nil || s.localClosed || f.Credit == 0 {
		s.mu.Unlock()
		return
	}
	if s.sendLimit == 0 {
		s.sendLimit = f.Credit
	}
	if s.sendCredit < 0 || s.sendCredit > s.sendLimit || f.Credit > s.sendLimit-s.sendCredit {
		s.mu.Unlock()
		m.protocolViolation(s, "window", ErrWindowExceeded)
		return
	}
	s.sendCredit += f.Credit
	s.lastActivity = time.Now()
	s.signal()
	s.mu.Unlock()
}

func (m *Mux) handleClose(f Frame) {
	s := m.lookup(f.Stream)
	if s == nil {
		return
	}
	s.mu.Lock()
	if f.Seq != s.recvSeq {
		want := s.recvSeq
		s.mu.Unlock()
		m.protocolViolation(s, "protocol", fmt.Errorf("%w: close sequence %d, want %d", ErrProtocol, f.Seq, want))
		return
	}
	if s.rerr == nil {
		if f.Error != "" {
			s.rerr = &StreamError{Stream: s.id, Code: f.Error, Err: ErrStreamReset}
		} else {
			s.rerr = io.EOF
		}
	}
	s.peerClosed = true
	both := s.localClosed
	s.signal()
	s.mu.Unlock()
	if both {
		m.remove(s.id, s)
	}
}

func (m *Mux) handleReset(f Frame) {
	s := m.lookup(f.Stream)
	if s == nil {
		return
	}
	code := f.Error
	if code == "" {
		code = "reset"
	}
	s.abort(&StreamError{Stream: s.id, Code: code, Err: ErrStreamReset})
	m.remove(s.id, s)
}

func (m *Mux) lookup(id uint64) *streamImpl {
	m.mu.Lock()
	s := m.streams[id]
	m.mu.Unlock()
	return s
}

func (m *Mux) reapLoop() {
	every := m.cfg.IdleTimeout / 2
	if every < 10*time.Millisecond {
		every = 10 * time.Millisecond
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-m.done:
			return
		case now := <-t.C:
			var idle []*streamImpl
			m.mu.Lock()
			for _, s := range m.streams {
				s.mu.Lock()
				last := s.lastActivity
				s.mu.Unlock()
				if now.Sub(last) >= m.cfg.IdleTimeout {
					idle = append(idle, s)
				}
			}
			m.mu.Unlock()
			for _, s := range idle {
				_ = s.Reset(&StreamError{Stream: s.id, Code: "timeout", Err: context.DeadlineExceeded})
			}
		}
	}
}

// outbound is one queued link write: either a frame for the writer to encode,
// or the body of a frame that the caller already encoded (the data path, where
// encoding from the caller's buffer avoids copying the payload first).
type outbound struct {
	frame Frame
	body  []byte
}

// writer serialises all link writes. link.Send holds a single mutex with no
// deadline, so a bounded queue keeps a slow peer from blocking every stream.
type writer struct {
	q        chan outbound
	link     Link
	done     <-chan struct{}
	deadline time.Duration
	fail     func(error)
}

type writeDeadliner interface {
	SetWriteDeadline(time.Time) error
}

func (w *writer) run() {
	for {
		select {
		case <-w.done:
			return
		case o := <-w.q:
			d, hasDeadline := w.link.(writeDeadliner)
			if hasDeadline && w.deadline > 0 {
				_ = d.SetWriteDeadline(time.Now().Add(w.deadline))
			}
			var p protocol.Packet
			if o.body != nil {
				p = protocol.Packet{ID: time.Now().UnixMilli(), Type: TypeStream, Body: o.body}
			} else {
				p = framePacket(o.frame)
			}
			err := w.link.Send(p)
			if hasDeadline {
				_ = d.SetWriteDeadline(time.Time{})
			}
			if err != nil {
				w.fail(err)
				return
			}
		}
	}
}

func (w *writer) enqueue(ctx context.Context, f Frame) error {
	return w.enqueueOut(ctx, outbound{frame: f})
}

// enqueueBody queues an already encoded frame body.
func (w *writer) enqueueBody(ctx context.Context, body []byte) error {
	return w.enqueueOut(ctx, outbound{body: body})
}

func (w *writer) enqueueOut(ctx context.Context, o outbound) error {
	select {
	case <-w.done:
		return ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	select {
	case w.q <- o:
		return nil
	case <-w.done:
		return ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (w *writer) tryEnqueue(f Frame) bool {
	select {
	case w.q <- outbound{frame: f}:
		return true
	default:
		return false
	}
}

func framePacket(f Frame) protocol.Packet {
	body, err := EncodeFrame(f)
	if err != nil {
		// Frames are validated before they reach the writer; this only guards
		// against a programming error.
		panic("stream: invalid outgoing frame: " + err.Error())
	}
	return protocol.Packet{ID: time.Now().UnixMilli(), Type: TypeStream, Body: body}
}

// streamImpl is the Stream implementation.
type streamImpl struct {
	mux     *Mux
	id      uint64
	service string
	ctx     context.Context
	cancel  context.CancelFunc

	mu     sync.Mutex
	notify chan struct{}

	rbuf         [][]byte // received payloads, oldest first, consumed without copying
	rerr         error    // io.EOF or a reset error, returned after rbuf drains
	recvSeq      uint64
	recvCredit   int
	consumed     int
	window       int
	peerClosed   bool
	lastActivity time.Time

	wmu         sync.Mutex
	sendCredit  int
	sendLimit   int
	sendSeq     uint64
	localClosed bool
	fullClosed  bool

	resetErr error
}

func (s *streamImpl) ID() uint64               { return s.id }
func (s *streamImpl) Service() string          { return s.service }
func (s *streamImpl) Context() context.Context { return s.ctx }

func (s *streamImpl) signal() {
	close(s.notify)
	s.notify = make(chan struct{})
}

func (s *streamImpl) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		s.mu.Lock()
		if len(s.rbuf) > 0 {
			n := 0
			for n < len(p) && len(s.rbuf) > 0 {
				c := copy(p[n:], s.rbuf[0])
				n += c
				if c == len(s.rbuf[0]) {
					s.rbuf[0] = nil
					s.rbuf = s.rbuf[1:]
				} else {
					s.rbuf[0] = s.rbuf[0][c:]
				}
			}
			if len(s.rbuf) == 0 {
				s.rbuf = nil
			}
			s.consumed += n
			s.maybeWindowLocked()
			s.mu.Unlock()
			return n, nil
		}
		if s.rerr != nil {
			err := s.rerr
			s.mu.Unlock()
			return 0, err
		}
		if s.resetErr != nil {
			err := s.resetErr
			s.mu.Unlock()
			return 0, err
		}
		if err := s.ctx.Err(); err != nil {
			s.mu.Unlock()
			return 0, err
		}
		ch := s.notify
		s.mu.Unlock()
		select {
		case <-ch:
		case <-s.ctx.Done():
		}
	}
}

// enqueueLocked appends a received payload to the read queue. The caller holds
// s.mu. Payloads are queued as they arrived, so Read serves them without a
// copy; only past maxQueuedSegments are they merged into the last segment.
func (s *streamImpl) enqueueLocked(p []byte) {
	if len(p) == 0 {
		return
	}
	if len(s.rbuf) >= maxQueuedSegments {
		last := len(s.rbuf) - 1
		s.rbuf[last] = append(s.rbuf[last], p...)
		return
	}
	s.rbuf = append(s.rbuf, p)
}

// maybeWindowLocked returns read credit to the peer, batched at half a window
// or immediately when the window is exhausted. It may block on the writer
// queue, which is the intended backpressure; the context bounds the wait.
func (s *streamImpl) maybeWindowLocked() {
	if s.consumed == 0 {
		return
	}
	if s.consumed < s.window/2 && s.recvCredit > 0 {
		return
	}
	credit := s.consumed
	s.consumed = 0
	s.recvCredit += credit
	_ = s.mux.sendFrame(s.ctx, Frame{Stream: s.id, Kind: KindWindow, Credit: credit})
}

func (s *streamImpl) Write(p []byte) (int, error) {
	return s.write(s.ctx, p)
}

func (s *streamImpl) write(ctx context.Context, p []byte) (int, error) {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	total := 0
	for len(p) > 0 {
		s.mu.Lock()
		if s.resetErr != nil {
			err := s.resetErr
			s.mu.Unlock()
			return total, err
		}
		if s.localClosed {
			s.mu.Unlock()
			return total, io.ErrClosedPipe
		}
		if s.sendCredit <= 0 {
			ch := s.notify
			s.mu.Unlock()
			select {
			case <-ch:
			case <-ctx.Done():
				// abort cancels the context and signals the stream, so both
				// cases may be ready at once. The peer's reset reason is the
				// real cause; report it instead of the bare cancellation.
				s.mu.Lock()
				err := s.resetErr
				s.mu.Unlock()
				if err != nil {
					return total, err
				}
				return total, ctx.Err()
			case <-s.mux.done:
				return total, s.mux.Err()
			}
			continue
		}
		n := len(p)
		if n > s.sendCredit {
			n = s.sendCredit
		}
		if n > s.mux.cfg.FrameData {
			n = s.mux.cfg.FrameData
		}
		// Encode straight from p while the caller still owns it, so the
		// payload is not copied into the frame before the writer runs.
		seq := s.sendSeq + 1
		body := encodeDataFrame(s.id, seq, p[:n])
		// Reserve credit before queueing so a fast peer window cannot look
		// like an overrun, but only advance the sequence once the frame is in.
		s.sendCredit -= n
		s.mu.Unlock()

		if err := s.mux.writer.enqueueBody(ctx, body); err != nil {
			s.mu.Lock()
			s.sendCredit += n
			s.mu.Unlock()
			return total, err
		}
		s.mu.Lock()
		s.sendSeq = seq
		s.mu.Unlock()
		total += n
		p = p[n:]
	}
	return total, nil
}

func (s *streamImpl) CloseWrite() error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	// Mark the local side closed under the same lock that reads peerClosed,
	// so a concurrent peer close cannot slip between the two and leave the
	// stream in the map forever.
	s.mu.Lock()
	if s.localClosed {
		s.mu.Unlock()
		return nil
	}
	s.localClosed = true
	seq := s.sendSeq + 1
	both := s.peerClosed
	s.signal()
	s.mu.Unlock()

	err := s.mux.sendFrame(s.mux.ctx, Frame{Stream: s.id, Kind: KindClose, Seq: seq})
	if err == nil {
		s.mu.Lock()
		s.sendSeq = seq
		s.mu.Unlock()
	}
	if both {
		s.mux.remove(s.id, s)
	}
	return err
}

// Close ends both directions. A peer that never closes back must not keep the
// stream entry alive, so a full close resets the stream and removes it.
func (s *streamImpl) Close() error {
	s.wmu.Lock()
	s.mu.Lock()
	if s.fullClosed {
		s.mu.Unlock()
		s.wmu.Unlock()
		return nil
	}
	s.fullClosed = true
	s.localClosed = true
	if s.rerr == nil {
		s.rerr = io.EOF
	}
	s.cancel()
	s.signal()
	s.mu.Unlock()
	s.wmu.Unlock()

	s.mux.remove(s.id, s)
	s.mux.writer.tryEnqueue(Frame{Stream: s.id, Kind: KindReset, Error: "closed"})
	return nil
}

func (s *streamImpl) Reset(err error) error {
	code := "reset"
	if se, ok := err.(*StreamError); ok {
		code = se.Code
	}
	s.mu.Lock()
	if s.resetErr != nil {
		s.mu.Unlock()
		return nil
	}
	if err == nil {
		err = ErrStreamReset
	}
	s.resetErr = err
	s.cancel()
	s.signal()
	s.mu.Unlock()
	s.mux.remove(s.id, s)
	s.mux.writer.tryEnqueue(Frame{Stream: s.id, Kind: KindReset, Error: code})
	return nil
}

func (s *streamImpl) sendWindow(credit int) error {
	s.mu.Lock()
	s.recvCredit = credit
	s.mu.Unlock()
	return s.mux.sendFrame(s.ctx, Frame{Stream: s.id, Kind: KindWindow, Credit: credit})
}

// abort tears the stream down because the mux or link died.
func (s *streamImpl) abort(err error) {
	s.mu.Lock()
	if s.resetErr == nil {
		s.resetErr = err
	}
	s.cancel()
	s.signal()
	s.mu.Unlock()
}
