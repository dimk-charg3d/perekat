package stream

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/charg3d/perekat/internal/protocol"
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

	mu       sync.Mutex
	streams  map[uint64]*streamImpl
	handlers map[string]ServiceHandler
	accept   chan *streamImpl
	nextID   uint64

	writer *writer
	wg     sync.WaitGroup
}

// New starts a mux on cfg.Link. The mux owns the link and closes it on Close.
func New(cfg Config) (*Mux, error) {
	if cfg.Link == nil {
		return nil, errors.New("stream: nil link")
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
	ctx, cancel := context.WithCancel(context.Background())
	m := &Mux{
		cfg:      cfg,
		link:     cfg.Link,
		ctx:      ctx,
		cancel:   cancel,
		done:     make(chan struct{}),
		streams:  make(map[uint64]*streamImpl),
		handlers: make(map[string]ServiceHandler),
		accept:   make(chan *streamImpl, cfg.MaxStreams),
		nextID:   localFirstID(cfg),
	}
	m.writer = &writer{
		q:        make(chan Frame, cfg.MaxStreams*2+64),
		link:     cfg.Link,
		done:     m.done,
		deadline: cfg.WriteTimeout,
		fail:     m.fail,
	}
	m.wg.Add(2)
	go func() { defer m.wg.Done(); m.writer.run() }()
	go func() { defer m.wg.Done(); m.readLoop() }()
	return m, nil
}

func localFirstID(cfg Config) uint64 {
	if cfg.Self.DeviceID != "" && cfg.Peer.DeviceID != "" {
		if cfg.Self.DeviceID < cfg.Peer.DeviceID {
			return 1 // odd
		}
		return 2 // even
	}
	return 1
}

// Done is closed when the mux stops.
func (m *Mux) Done() <-chan struct{} { return m.done }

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
	case s := <-m.accept:
		return s, nil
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
		mux:        m,
		id:         id,
		service:    service,
		ctx:        ctx,
		cancel:     cancel,
		notify:     make(chan struct{}),
		recvSeq:    1,
		recvCredit: window,
		window:     window,
		sendCredit: sendCredit,
	}
}

func (m *Mux) sendFrame(ctx context.Context, f Frame) error {
	return m.writer.enqueue(ctx, f)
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
			m.fail(fmt.Errorf("%w: %v", ErrProtocol, err))
			return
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
	if _, ok := m.streams[f.Stream]; ok {
		m.mu.Unlock()
		m.sendReset(f.Stream, "protocol", ErrProtocol)
		return
	}
	if len(m.streams) >= m.cfg.MaxStreams {
		m.mu.Unlock()
		m.sendReset(f.Stream, "too_many_streams", ErrTooManyStreams)
		return
	}
	if m.cfg.Authorize != nil {
		if err := m.cfg.Authorize(m.cfg.Peer, f.Service); err != nil {
			m.mu.Unlock()
			m.sendReset(f.Stream, "unauthorized", err)
			return
		}
	}
	s := m.newStream(f.Stream, f.Service, f.Credit, m.cfg.Window)
	m.streams[f.Stream] = s
	h := m.handlers[f.Service]
	m.mu.Unlock()

	if m.cfg.OnOpen != nil {
		m.cfg.OnOpen(StreamInfo{Peer: m.cfg.Peer, Stream: f.Stream, Service: f.Service})
	}
	// Grant the opener the window it may use to send to us.
	_ = s.sendWindow(m.cfg.Window)
	if h != nil {
		go func() {
			if err := h(s.ctx, s); err != nil {
				_ = s.Reset(err)
			} else {
				_ = s.CloseWrite()
			}
		}()
		return
	}
	select {
	case m.accept <- s:
	case <-m.done:
		s.abort(ErrClosed)
	default:
		s.Reset(ErrTooManyStreams)
	}
}

func (m *Mux) handleData(f Frame) {
	s := m.lookup(f.Stream)
	if s == nil {
		m.sendReset(f.Stream, "protocol", ErrProtocol)
		return
	}
	s.mu.Lock()
	switch {
	case s.resetErr != nil:
		s.mu.Unlock()
	case s.peerClosed:
		s.mu.Unlock()
		s.protocolReset("data after close")
	case f.Seq != s.recvSeq:
		s.mu.Unlock()
		s.protocolReset("sequence mismatch")
	case len(f.Data) > s.recvCredit:
		s.mu.Unlock()
		s.protocolReset("window exceeded")
	default:
		s.recvSeq++
		s.recvCredit -= len(f.Data)
		s.rbuf = append(s.rbuf, f.Data...)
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
	if s.resetErr == nil && !s.localClosed {
		s.sendCredit += f.Credit
		s.signal()
	}
	s.mu.Unlock()
}

func (m *Mux) handleClose(f Frame) {
	s := m.lookup(f.Stream)
	if s == nil {
		return
	}
	s.mu.Lock()
	if f.Seq != s.recvSeq {
		s.mu.Unlock()
		s.protocolReset("close sequence mismatch")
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

func (m *Mux) sendReset(id uint64, code string, err error) {
	_ = m.writer.tryEnqueue(Frame{Stream: id, Kind: KindReset, Error: code})
	_ = err
}

// writer serialises all link writes. link.Send holds a single mutex with no
// deadline, so a bounded queue keeps a slow peer from blocking every stream.
type writer struct {
	q        chan Frame
	link     Link
	done     <-chan struct{}
	deadline time.Duration
	fail     func(error)
}

func (w *writer) run() {
	for {
		select {
		case <-w.done:
			return
		case f := <-w.q:
			if d, ok := w.link.(interface{ SetWriteDeadline(time.Time) error }); ok && w.deadline > 0 {
				_ = d.SetWriteDeadline(time.Now().Add(w.deadline))
			}
			err := w.link.Send(framePacket(f))
			if d, ok := w.link.(interface{ SetWriteDeadline(time.Time) error }); ok {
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
	select {
	case <-w.done:
		return ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	select {
	case w.q <- f:
		return nil
	case <-w.done:
		return ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (w *writer) tryEnqueue(f Frame) bool {
	select {
	case w.q <- f:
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

	rbuf       []byte
	rerr       error // io.EOF or a reset error, returned after rbuf drains
	recvSeq    uint64
	recvCredit int
	consumed   int
	window     int
	peerClosed bool

	wmu         sync.Mutex
	sendCredit  int
	sendSeq     uint64
	localClosed bool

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
			n := copy(p, s.rbuf)
			s.rbuf = s.rbuf[n:]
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
		chunk := append([]byte(nil), p[:n]...)
		s.sendCredit -= n
		s.sendSeq++
		seq := s.sendSeq
		s.mu.Unlock()

		if err := s.mux.sendFrame(ctx, Frame{Stream: s.id, Kind: KindData, Seq: seq, Data: chunk}); err != nil {
			return total, err
		}
		total += n
		p = p[n:]
	}
	return total, nil
}

func (s *streamImpl) CloseWrite() error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	s.mu.Lock()
	if s.localClosed {
		s.mu.Unlock()
		return nil
	}
	s.localClosed = true
	s.sendSeq++
	seq := s.sendSeq
	both := s.peerClosed
	s.signal()
	s.mu.Unlock()
	err := s.mux.sendFrame(s.mux.ctx, Frame{Stream: s.id, Kind: KindClose, Seq: seq})
	if both {
		s.mux.remove(s.id, s)
	}
	return err
}

func (s *streamImpl) Close() error {
	err := s.CloseWrite()
	s.mu.Lock()
	if s.rerr == nil {
		s.rerr = io.EOF
	}
	s.signal()
	s.mu.Unlock()
	s.cancel()
	return err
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

func (s *streamImpl) protocolReset(reason string) {
	_ = s.Reset(&StreamError{Stream: s.id, Code: "protocol", Err: fmt.Errorf("%w: %s", ErrProtocol, reason)})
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
