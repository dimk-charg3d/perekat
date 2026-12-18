package qa

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"hash/crc32"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/agentpolicy"
	"github.com/charg3d/perekat/internal/compute"
	"github.com/charg3d/perekat/internal/core"
	"github.com/charg3d/perekat/internal/protocol"
	"github.com/charg3d/perekat/internal/task"
	"github.com/charg3d/perekat/internal/vfs"
)

// allowAuthorizer grants every compute request.
type allowAuthorizer struct{ decision agentpolicy.Decision }

func (a allowAuthorizer) Authorize(context.Context, agentpolicy.Request) (agentpolicy.Decision, error) {
	if a.decision == "" {
		return agentpolicy.Allow, nil
	}
	return a.decision, nil
}

// computeManager is a real manager with an empty recipe catalog.
func computeManager(t *testing.T) *compute.Manager {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "recipes.json")
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	catalog, err := compute.LoadCatalog(path, dir, false)
	if err != nil {
		t.Fatal(err)
	}
	m, err := compute.NewManager(catalog, &compute.Runner{}, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return m
}

// TestComputeRemoteServerChaos feeds the compute.v1 server broken requests,
// unknown operations and a stream that stops accepting bytes. Nothing may
// panic or hang; every path ends with an answer or an error.
func TestComputeRemoteServerChaos(t *testing.T) {
	m := computeManager(t)
	cases := []struct {
		name    string
		server  *compute.RemoteServer
		request string
		broken  bool
		check   func(t *testing.T, answer string)
	}{
		{
			name:   "nil manager",
			server: &compute.RemoteServer{},
			check: func(t *testing.T, answer string) {
				if answer != "" {
					t.Fatalf("answer = %q, want none", answer)
				}
			},
		},
		{
			name:    "wrong version",
			server:  &compute.RemoteServer{Manager: m, Policy: allowAuthorizer{}},
			request: `{"version":99,"op":"recipes"}` + "\n",
			check: func(t *testing.T, answer string) {
				if !strings.Contains(answer, "protocol version") {
					t.Fatalf("answer = %q", answer)
				}
			},
		},
		{
			name:    "unknown operation",
			server:  &compute.RemoteServer{Manager: m, Policy: allowAuthorizer{}},
			request: `{"version":1,"op":"rm-rf"}` + "\n",
			check: func(t *testing.T, answer string) {
				if !strings.Contains(answer, "unknown compute operation") {
					t.Fatalf("answer = %q", answer)
				}
			},
		},
		{
			name:    "no policy",
			server:  &compute.RemoteServer{Manager: m},
			request: `{"version":1,"op":"recipes"}` + "\n",
			check: func(t *testing.T, answer string) {
				if !strings.Contains(answer, "not allowed") {
					t.Fatalf("answer = %q", answer)
				}
			},
		},
		{
			name:    "policy denies",
			server:  &compute.RemoteServer{Manager: m, Policy: allowAuthorizer{decision: agentpolicy.Deny}},
			request: `{"version":1,"op":"recipes"}` + "\n",
			check: func(t *testing.T, answer string) {
				if !strings.Contains(answer, "not allowed") {
					t.Fatalf("answer = %q", answer)
				}
			},
		},
		{
			name:    "request without a newline",
			server:  &compute.RemoteServer{Manager: m, Policy: allowAuthorizer{}},
			request: `{"version":1,"op":"recipes"}`,
			check: func(t *testing.T, answer string) {
				if !strings.Contains(answer, `"done":true`) {
					t.Fatalf("answer = %q", answer)
				}
			},
		},
		{
			name:    "garbage request",
			server:  &compute.RemoteServer{Manager: m, Policy: allowAuthorizer{}},
			request: "{not json\n",
			check: func(t *testing.T, answer string) {
				if answer != "" {
					t.Fatalf("answer = %q, want none", answer)
				}
			},
		},
		{
			name:    "logs of a task that is gone",
			server:  &compute.RemoteServer{Manager: m, Policy: allowAuthorizer{}},
			request: `{"version":1,"op":"logs","id":"gone","follow":true}` + "\n",
			check: func(t *testing.T, answer string) {
				if !strings.Contains(answer, `"error"`) {
					t.Fatalf("a followed log of a gone task did not end with an error: %q", answer)
				}
			},
		},
		{
			name:    "stream stops accepting",
			server:  &compute.RemoteServer{Manager: m, Policy: allowAuthorizer{}},
			request: `{"version":1,"op":"recipes"}` + "\n",
			broken:  true,
			check: func(t *testing.T, answer string) {
				if answer != "" {
					t.Fatalf("answer = %q, want none", answer)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			s := newTestStream(ctx, tc.request)
			if tc.broken {
				s.wErr, s.wFail = errBroken, 0
			}
			done := make(chan error, 1)
			go func() { done <- tc.server.Handle(ctx, s) }()
			select {
			case err := <-done:
				if err != nil && !tc.broken && tc.name != "nil manager" && tc.name != "garbage request" {
					t.Fatalf("Handle = %v", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("Handle did not return")
			}
			tc.check(t, s.answer())
		})
	}
}

// TestScreenHandlerChaos checks screen.v1 under a refusing policy, a capture
// that fails, a picture that is not one, and a stream that stops accepting.
func TestScreenHandlerChaos(t *testing.T) {
	picture := makePNG(40, 20)
	cases := []struct {
		name      string
		authorize func(context.Context) error
		capture   func(context.Context) ([]byte, error)
		request   string
		broken    bool
	}{
		{"policy denies", func(context.Context) error { return errors.New("no") }, func(context.Context) ([]byte, error) { return picture, nil }, "", false},
		{"capture fails", nil, func(context.Context) ([]byte, error) { return nil, errors.New("boom") }, "", false},
		{"capture times out", nil, func(context.Context) ([]byte, error) { return nil, context.DeadlineExceeded }, "", false},
		{"not a picture", nil, func(context.Context) ([]byte, error) { return []byte("nope"), nil }, "", false},
		{"no capture", nil, nil, "", false},
		{"bad request json", nil, func(context.Context) ([]byte, error) { return picture, nil }, "{bad\n", false},
		{"stream stops accepting", nil, func(context.Context) ([]byte, error) { return picture, nil }, "", true},
		{"huge bounds are clamped", nil, func(context.Context) ([]byte, error) { return picture, nil }, `{"maxWidth":99999999,"maxHeight":99999999,"maxBytes":99999999}` + "\n", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			s := newTestStream(ctx, tc.request)
			if tc.broken {
				s.wErr, s.wFail = errBroken, 0
			}
			handler := core.ScreenHandler(tc.authorize, tc.capture)
			done := make(chan error, 1)
			go func() { done <- handler(ctx, s) }()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("ScreenHandler did not return")
			}
			answer := s.answer()
			if tc.name == "huge bounds are clamped" {
				var head struct {
					Width int `json:"width"`
				}
				line, _, _ := strings.Cut(answer, "\n")
				if err := json.Unmarshal([]byte(line), &head); err != nil {
					t.Fatalf("header %q: %v", line, err)
				}
				if head.Width > core.MaxScreenWidth {
					t.Fatalf("width %d is above the hard cap", head.Width)
				}
			}
			if strings.Contains(answer, `"error"`) && tc.name == "stream stops accepting" {
				t.Fatal("a broken stream got an error written to it")
			}
		})
	}
}

// TestInputHandlerChaos checks input.v1 with a refusing policy, a failing
// injector and an injector that only ends when its context does.
func TestInputHandlerChaos(t *testing.T) {
	request := `{"op":"tap","x":10,"y":20}` + "\n"
	t.Run("no policy", func(t *testing.T) {
		ctx := context.Background()
		s := newTestStream(ctx, request)
		_ = core.InputHandler(nil, nil)(ctx, s)
		if !strings.Contains(s.answer(), "not allowed") {
			t.Fatalf("answer = %q", s.answer())
		}
	})
	t.Run("policy denies", func(t *testing.T) {
		ctx := context.Background()
		s := newTestStream(ctx, request)
		deny := func(context.Context, core.InputRequest) error { return errors.New("denied") }
		_ = core.InputHandler(deny, nil)(ctx, s)
		if !strings.Contains(s.answer(), "denied") {
			t.Fatalf("answer = %q", s.answer())
		}
	})
	t.Run("invalid request is refused before the policy", func(t *testing.T) {
		ctx := context.Background()
		s := newTestStream(ctx, `{"op":"tap","x":-1}`+"\n")
		asked := false
		_ = core.InputHandler(func(context.Context, core.InputRequest) error { asked = true; return nil }, nil)(ctx, s)
		if asked {
			t.Fatal("the policy was asked about an invalid request")
		}
		if !strings.Contains(s.answer(), "negative") {
			t.Fatalf("answer = %q", s.answer())
		}
	})
	t.Run("injector fails", func(t *testing.T) {
		ctx := context.Background()
		s := newTestStream(ctx, request)
		inject := func(context.Context, core.InputRequest) (json.RawMessage, error) { return nil, errors.New("no uinput") }
		_ = core.InputHandler(func(context.Context, core.InputRequest) error { return nil }, inject)(ctx, s)
		if !strings.Contains(s.answer(), "no uinput") {
			t.Fatalf("answer = %q", s.answer())
		}
	})
	t.Run("context ends during injection", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		s := newTestStream(ctx, request)
		inject := func(ctx context.Context, _ core.InputRequest) (json.RawMessage, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		start := time.Now()
		_ = core.InputHandler(func(context.Context, core.InputRequest) error { return nil }, inject)(ctx, s)
		if time.Since(start) > time.Second {
			t.Fatal("a cancelled injection did not end promptly")
		}
	})
}

// TestTaskDispatchChaos feeds the task stream truncated JSON, an oversized
// request and a stream that stops accepting updates.
func TestTaskDispatchChaos(t *testing.T) {
	echo := func(ctx context.Context, req task.Request, emit func(task.Update)) (json.RawMessage, error) {
		emit(task.Update{State: task.StateRunning, Progress: 0.5, Message: "half"})
		return json.RawMessage(`{"ok":true}`), nil
	}
	register := func(t *testing.T) *task.Registry {
		t.Helper()
		r := task.NewRegistry()
		if err := r.Register("echo", echo); err != nil {
			t.Fatal(err)
		}
		return r
	}

	t.Run("truncated request", func(t *testing.T) {
		ctx := context.Background()
		s := newTestStream(ctx, `{"id":"1","service":"echo"`)
		err := register(t).Dispatch(ctx, s)
		if err == nil {
			t.Fatal("a truncated request was accepted")
		}
	})
	t.Run("oversized request", func(t *testing.T) {
		ctx := context.Background()
		head := `{"id":"big","service":"echo","meta":{"a":"`
		tail := `"}}`
		s := newTestStream(ctx, "")
		s.r = io.MultiReader(strings.NewReader(head), &repeatReader{n: task.MaxRequestBytes, b: 'x'}, strings.NewReader(tail))
		err := register(t).Dispatch(ctx, s)
		if !errors.Is(err, task.ErrRequestTooLarge) {
			t.Fatalf("Dispatch = %v, want ErrRequestTooLarge", err)
		}
	})
	t.Run("broken stream does not hang", func(t *testing.T) {
		ctx := context.Background()
		s := newTestStream(ctx, `{"id":"2","service":"echo"}`+"\n")
		s.wErr, s.wFail = errBroken, 0
		done := make(chan error, 1)
		go func() { done <- register(t).Dispatch(ctx, s) }()
		select {
		case <-done:
			// A failed write is currently swallowed by emit; the one thing
			// that must not happen is a dispatch stuck on a dead stream.
		case <-time.After(2 * time.Second):
			t.Fatal("a dispatch on a broken stream did not return")
		}
	})
	t.Run("context ends while the handler runs", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		r := task.NewRegistry()
		if err := r.Register("wait", func(ctx context.Context, _ task.Request, _ func(task.Update)) (json.RawMessage, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}); err != nil {
			t.Fatal(err)
		}
		s := newTestStream(ctx, `{"id":"3","service":"wait"}`+"\n")
		cancel()
		done := make(chan error, 1)
		go func() { done <- r.Dispatch(context.Background(), s) }()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("a cancelled task kept running")
		}
	})
}

// repeatReader yields n copies of one byte without allocating them.
type repeatReader struct {
	n int64
	b byte
}

func (r *repeatReader) Read(p []byte) (int, error) {
	if r.n <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > r.n {
		p = p[:r.n]
	}
	for i := range p {
		p[i] = r.b
	}
	r.n -= int64(len(p))
	return len(p), nil
}

// TestProtocolReadPacketChaos checks the packet boundary exactly and a reader
// that breaks in the middle of a packet.
func TestProtocolReadPacketChaos(t *testing.T) {
	makePacket := func(size int) []byte {
		// {"type":"x","body":"<padding>"} plus the newline is exactly size.
		base := len(`{"type":"x","body":""}`) + 1
		if size < base {
			return nil
		}
		return []byte(`{"type":"x","body":"` + strings.Repeat("a", size-base) + `"}` + "\n")
	}
	const limit = 512
	exact := makePacket(limit)
	if len(exact) != limit {
		t.Fatalf("test packet is %d bytes, want %d", len(exact), limit)
	}
	if _, err := protocol.ReadPacket(bufio.NewReader(bytes.NewReader(exact)), limit); err != nil {
		t.Fatalf("a packet of exactly the limit was refused: %v", err)
	}
	if _, err := protocol.ReadPacket(bufio.NewReader(bytes.NewReader(makePacket(limit+1))), limit); !errors.Is(err, protocol.ErrPacketTooLarge) {
		t.Fatalf("one byte over the limit: %v", err)
	}
	if _, err := protocol.ReadPacket(bufio.NewReader(&errReader{data: []byte(`{"type":"x","bo`), err: errBroken}), limit); !errors.Is(err, errBroken) {
		t.Fatalf("a broken reader: %v", err)
	}
	// No newline and no error: the reader ends, which is an error, not a packet.
	short := &errReader{data: []byte(`{"type":"x"`), err: io.ErrUnexpectedEOF}
	if _, err := protocol.ReadPacket(bufio.NewReader(short), limit); err == nil {
		t.Fatal("an unterminated packet was accepted")
	}
}

// pngHeader is a PNG signature followed by an IHDR chunk of the given size and
// no pixels: DecodeConfig trusts nothing beyond it, the decoder must still
// refuse it by its dimensions.
func pngHeader(width, height uint32) []byte {
	ihdr := make([]byte, 0, 13)
	ihdr = append(ihdr, byte(width>>24), byte(width>>16), byte(width>>8), byte(width))
	ihdr = append(ihdr, byte(height>>24), byte(height>>16), byte(height>>8), byte(height))
	ihdr = append(ihdr, 8, 6, 0, 0, 0) // 8-bit RGBA, no interlace
	var out bytes.Buffer
	out.WriteString("\x89PNG\r\n\x1a\n")
	out.Write([]byte{0, 0, 0, 13})
	out.WriteString("IHDR")
	out.Write(ihdr)
	crc := crc32.ChecksumIEEE(append([]byte("IHDR"), ihdr...))
	out.Write([]byte{byte(crc >> 24), byte(crc >> 16), byte(crc >> 8), byte(crc)})
	return out.Bytes()
}

// TestEncodeScreenChaos checks the picture bounds against a header that claims
// a giant screen, a truncated picture and an unknown format.
func TestEncodeScreenChaos(t *testing.T) {
	if _, _, _, err := core.EncodeScreen(pngHeader(100000, 100000), 1600, 1200, 4<<20, "png", 80); err == nil {
		t.Fatal("a 100000x100000 capture was accepted")
	}
	good := makePNG(20, 10)
	// A scale below one forces a real decode, where a truncated picture fails.
	if _, _, _, err := core.EncodeScreen(good[:len(good)/2], 5, 5, 4<<20, "png", 80); err == nil {
		t.Fatal("a truncated picture was accepted")
	}
	if _, _, _, err := core.EncodeScreen(good, 1600, 1200, 4<<20, "webp", 80); err == nil {
		t.Fatal("an unknown format was accepted")
	}
	if _, _, _, err := core.EncodeScreen(good, 1600, 1200, 8, "jpeg", 80); err == nil {
		t.Fatal("a picture above maxBytes was accepted")
	}
	// The png fast path must still honour maxBytes.
	if _, _, _, err := core.EncodeScreen(good, 1600, 1200, 1, "png", 80); err == nil {
		t.Fatal("the untouched PNG was not checked against maxBytes")
	}
}

// TestVFSPolicyEdges checks that a symlink inside a root cannot reach out of
// it and that a name is only a name.
func TestVFSPolicyEdges(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(secret, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if vfs.Contained(link, root) {
		t.Fatal("a symlink inside the root escaped it")
	}
	if !vfs.Contained(filepath.Join(root, "new", "file"), root) {
		t.Fatal("a not yet existing path inside the root was refused")
	}
	for _, name := range []string{"", ".", "..", "a/b", `a\b`, "a\x00b", strings.Repeat("x", 256)} {
		if vfs.SafeEntryName(name) {
			t.Fatalf("SafeEntryName(%q) = true", name)
		}
	}
	if !vfs.SafeEntryName("обычное имя.txt") {
		t.Fatal("a plain non-ASCII name was refused")
	}
}

// TestImageDecodeIsBounded checks that the PNG wrapper used by the QA tests is
// a real picture, so the other tests fail for the right reason.
func TestImageDecodeIsBounded(t *testing.T) {
	raw := makePNG(3, 3)
	if _, err := png.Decode(bytes.NewReader(raw)); err != nil {
		t.Fatalf("the test picture does not decode: %v", err)
	}
}
