// Package qa holds the cross-package fuzz, chaos and end-to-end tests. They
// live outside the packages they exercise so that a package owner's own tests
// and these never conflict, and they use only exported API.
package qa

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"sync"

	"github.com/charg3d/perekat/internal/agentpolicy"
	"github.com/charg3d/perekat/internal/compute"
	"github.com/charg3d/perekat/internal/ipc"
	"github.com/charg3d/perekat/internal/mcp"
	"github.com/charg3d/perekat/internal/stream"
)

// testTB is the part of *testing.T and *testing.F that the shared helpers
// use, so a server can be started from a test and from a fuzz target alike.
type testTB interface {
	Helper()
	Fatalf(format string, args ...any)
	Cleanup(func())
}

// testStream is a stream.Stream over an in-memory reader and writer. It is
// what a chaos test needs: a readable request, a writable answer and a context
// that can end the handler.
type testStream struct {
	ctx     context.Context
	r       io.Reader
	mu      sync.Mutex
	w       bytes.Buffer
	wErr    error // returned by every Write after wFail bytes
	wFail   int
	service string
	id      uint64
	closed  bool
}

func newTestStream(ctx context.Context, request string) *testStream {
	return &testStream{ctx: ctx, r: bytes.NewBufferString(request), service: "chaos", id: 1, wFail: -1}
}

func (s *testStream) Read(p []byte) (int, error) { return s.r.Read(p) }

func (s *testStream) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.wErr != nil && (s.wFail < 0 || s.w.Len() >= s.wFail) {
		return 0, s.wErr
	}
	if s.wFail >= 0 && s.w.Len()+len(p) > s.wFail {
		n := s.wFail - s.w.Len()
		s.w.Write(p[:n])
		return n, s.wErr
	}
	return s.w.Write(p)
}

func (s *testStream) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	return nil
}

func (s *testStream) CloseWrite() error        { return nil }
func (s *testStream) Context() context.Context { return s.ctx }
func (s *testStream) ID() uint64               { return s.id }
func (s *testStream) Service() string          { return s.service }
func (s *testStream) Reset(error) error        { return nil }

// answer is what the handler wrote back.
func (s *testStream) answer() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.String()
}

// pipeStream is one end of a connected pair: what one side writes the other
// reads, like a mux stream without the network.
type pipeStream struct {
	ctx     context.Context
	r       *io.PipeReader
	w       *io.PipeWriter
	service string
	id      uint64
}

func (s *pipeStream) Read(p []byte) (int, error)  { return s.r.Read(p) }
func (s *pipeStream) Write(p []byte) (int, error) { return s.w.Write(p) }
func (s *pipeStream) Close() error {
	s.w.Close()
	return s.r.Close()
}
func (s *pipeStream) CloseWrite() error        { return s.w.Close() }
func (s *pipeStream) Context() context.Context { return s.ctx }
func (s *pipeStream) ID() uint64               { return s.id }
func (s *pipeStream) Service() string          { return s.service }
func (s *pipeStream) Reset(err error) error {
	s.w.CloseWithError(err)
	return s.r.CloseWithError(err)
}

// streamPair connects a client and a server stream. Closing the client's
// write side is the end of its request; closing the whole client end makes
// further server writes fail, as a link going away does.
func streamPair(ctx context.Context, service string) (client, server stream.Stream) {
	toServer, fromClient := io.Pipe()
	toClient, fromServer := io.Pipe()
	client = &pipeStream{ctx: ctx, r: toClient, w: fromClient, service: service, id: 1}
	server = &pipeStream{ctx: ctx, r: toServer, w: fromServer, service: service, id: 1}
	return client, server
}

// makePNG is a small valid picture for capture fakes.
func makePNG(width, height int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for x := 0; x < width; x++ {
		img.Set(x, 0, color.RGBA{R: uint8(x), A: 255})
	}
	var out bytes.Buffer
	_ = png.Encode(&out, img)
	return out.Bytes()
}

// tabletDaemon is a mcp.Daemon that answers as a paired tablet would, without
// touching a device, a file or a socket.
type tabletDaemon struct{}

func (tabletDaemon) Devices(context.Context) ([]mcp.Device, error) {
	return []mcp.Device{{ID: "tablet", Name: "Tablet", Type: "tablet", Connected: true, Paired: true}}, nil
}
func (tabletDaemon) List(context.Context, string, string, int, int) (mcp.Listing, error) {
	return mcp.Listing{Path: "/", Entries: []mcp.Entry{{Name: "a.txt", Path: "/a.txt"}}}, nil
}
func (tabletDaemon) Read(context.Context, string, string, int64, int64) (mcp.Chunk, error) {
	return mcp.Chunk{Data: []byte("hello")}, nil
}
func (tabletDaemon) Write(context.Context, string, string, []byte, bool) error { return nil }
func (tabletDaemon) Mkdir(context.Context, string, string) error               { return nil }
func (tabletDaemon) Move(context.Context, string, string, string) error        { return nil }
func (tabletDaemon) Search(context.Context, string, string, string, int) ([]mcp.Entry, error) {
	return nil, nil
}
func (tabletDaemon) Transfer(context.Context, string, []string, string, string, bool) error {
	return nil
}
func (tabletDaemon) Clips(context.Context, int) ([]mcp.Clip, error) {
	return []mcp.Clip{{Text: "copied"}}, nil
}
func (tabletDaemon) SetClip(context.Context, string) error { return nil }
func (tabletDaemon) Notify(context.Context, string, string, string) error {
	return nil
}
func (tabletDaemon) Open(context.Context, string, string) error { return nil }
func (tabletDaemon) Screen(context.Context, string, int, int64) ([]byte, error) {
	return makePNG(4, 2), nil
}
func (tabletDaemon) Commands(context.Context, string) ([]mcp.Command, error) {
	return []mcp.Command{{Name: "lock", Command: "loginctl lock-session"}}, nil
}
func (tabletDaemon) Run(context.Context, string, string) error { return nil }
func (tabletDaemon) Audit(context.Context, int, int) ([]agentpolicy.AuditEntry, error) {
	return []agentpolicy.AuditEntry{{Tool: "device_screen", Decision: "allow"}}, nil
}
func (tabletDaemon) ComputeRecipes(context.Context, string) ([]compute.Info, error) {
	return nil, nil
}
func (tabletDaemon) ComputeSubmit(context.Context, string, compute.SubmitRequest) (compute.Task, error) {
	return compute.Task{}, nil
}
func (tabletDaemon) ComputeStatus(context.Context, string, string) (compute.Task, error) {
	return compute.Task{}, nil
}
func (tabletDaemon) ComputeLogs(context.Context, string, string, int64, int) ([]byte, bool, error) {
	return nil, false, nil
}
func (tabletDaemon) ComputeCancel(context.Context, string, string) error { return nil }
func (tabletDaemon) Gesture(context.Context, ipc.DeviceGesture) error    { return nil }
func (tabletDaemon) UITree(context.Context, string) (ipc.UITreeAnswer, error) {
	return ipc.UITreeAnswer{Device: "tablet", Format: "json", Tree: []byte(`{"class":"Root"}`)}, nil
}
func (tabletDaemon) Authorize(context.Context, agentpolicy.Request) (agentpolicy.Result, error) {
	return agentpolicy.Result{Decision: agentpolicy.Allow}, nil
}

// errReader yields data and then a chosen error, like a link that breaks in
// the middle of a packet.
type errReader struct {
	data []byte
	err  error
}

func (r *errReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, r.err
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, nil
}

var errBroken = errors.New("chaos: the link broke")
