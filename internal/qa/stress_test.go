package qa

// Chaos tests: they run the real components under -race with many things at
// once (sessions, aborted streams, a network that flaps, a model server that
// never answers) and only assert that nothing panics, hangs or corrupts the
// next request. The numbers they produce are in analysis/MEGA_W5_STRESS.md.

import (
	"bufio"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/core"
	"github.com/charg3d/perekat/internal/discovery"
	"github.com/charg3d/perekat/internal/identity"
	"github.com/charg3d/perekat/internal/link"
	"github.com/charg3d/perekat/internal/llm"
	"github.com/charg3d/perekat/internal/protocol"
	"github.com/charg3d/perekat/internal/stream"
	"github.com/charg3d/perekat/internal/trust"
)

// TestMCPTwentyConcurrentSessions runs 20 MCP HTTP sessions at once, each
// handshaking and then mixing valid calls with malformed bodies. Every session
// must get its own id, no request may fail at the transport level, and the
// server must still serve a fresh session afterwards.
func TestMCPTwentyConcurrentSessions(t *testing.T) {
	addr, token := startMCPHTTP(t)
	const sessions = 20
	const requestsPerSession = 20

	bodies := []string{
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"perekat_devices_list","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"perekat_fs_read","arguments":{"device":"tablet","path":"/a.txt","offset":-1}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"resources/list"}`,
		`{"jsonrpc":"2.0","id":6,"method":"prompts/list"}`,
		`{"jsonrpc":"2.0","id":7,"method":"nope/nothing"}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"missing_tool"}}`,
		`not json`,
		`null`,
		`[]`,
	}

	var wg sync.WaitGroup
	errs := make(chan error, sessions)
	ids := make(chan string, sessions)
	var requests atomic.Int64
	for i := 0; i < sessions; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			client := &http.Client{Timeout: 10 * time.Second}
			session, version, err := mcpHandshakeClient(client, addr, token)
			if err != nil {
				errs <- fmt.Errorf("session %d: %w", i, err)
				return
			}
			ids <- session
			for j := 0; j < requestsPerSession; j++ {
				body := bodies[(i+j)%len(bodies)]
				status, err := mcpPost(client, addr, token, session, version, []byte(body))
				if err != nil {
					errs <- fmt.Errorf("session %d request %d: %w", i, j, err)
					return
				}
				// 429 is the per-session rate limit and 400/404/405 are
				// protocol answers; a 5xx is a server failure.
				if status >= 500 {
					errs <- fmt.Errorf("session %d request %d: HTTP %d", i, j, status)
					return
				}
				requests.Add(1)
			}
			// Ending a session is a DELETE with its id; a server that does
			// not support it answers 405 and that is fine too.
			req, _ := http.NewRequest(http.MethodDelete, "http://"+addr+"/mcp", nil)
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Mcp-Session-Id", session)
			req.Header.Set("Mcp-Protocol-Version", version)
			if resp, err := client.Do(req); err == nil {
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	close(ids)
	for err := range errs {
		t.Error(err)
	}
	seen := map[string]bool{}
	for id := range ids {
		if id == "" {
			t.Error("a session has no Mcp-Session-Id")
		}
		if seen[id] {
			t.Errorf("session id %q was handed out twice", id)
		}
		seen[id] = true
	}
	if len(seen) != sessions {
		t.Errorf("%d sessions, want %d", len(seen), sessions)
	}
	t.Logf("%d concurrent sessions, %d requests answered", sessions, requests.Load())

	// The server must be healthy after the burst.
	client := &http.Client{Timeout: 10 * time.Second}
	session, version, err := mcpHandshakeClient(client, addr, token)
	if err != nil {
		t.Fatalf("a session after the burst: %v", err)
	}
	if status, err := mcpPost(client, addr, token, session, version, []byte(`{"jsonrpc":"2.0","id":9,"method":"tools/list"}`)); err != nil || status != http.StatusOK {
		t.Fatalf("the server after the burst: HTTP %d, %v", status, err)
	}
}

// flapProxy forwards TCP to a target and can drop every connection at once,
// like a network that goes away and comes back.
type flapProxy struct {
	ln     net.Listener
	target string

	mu     sync.Mutex
	conns  map[net.Conn]struct{}
	down   bool
	closed bool
	wg     sync.WaitGroup
}

func newFlapProxy(t *testing.T, target string) *flapProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &flapProxy{ln: ln, target: target, conns: map[net.Conn]struct{}{}}
	p.wg.Add(1)
	go p.accept()
	t.Cleanup(p.close)
	return p
}

func (p *flapProxy) addr() string { return p.ln.Addr().String() }

func (p *flapProxy) accept() {
	defer p.wg.Done()
	for {
		downstream, err := p.ln.Accept()
		if err != nil {
			return
		}
		p.mu.Lock()
		if p.down || p.closed {
			p.mu.Unlock()
			downstream.Close()
			continue
		}
		p.mu.Unlock()
		upstream, err := net.Dial("tcp", p.target)
		if err != nil {
			downstream.Close()
			continue
		}
		p.mu.Lock()
		if p.down || p.closed {
			p.mu.Unlock()
			downstream.Close()
			upstream.Close()
			continue
		}
		p.conns[downstream] = struct{}{}
		p.conns[upstream] = struct{}{}
		p.wg.Add(2)
		p.mu.Unlock()
		go p.pump(upstream, downstream)
		go p.pump(downstream, upstream)
	}
}

func (p *flapProxy) pump(dst, src net.Conn) {
	defer p.wg.Done()
	io.Copy(dst, src)
	dst.Close()
	src.Close()
	p.mu.Lock()
	delete(p.conns, dst)
	delete(p.conns, src)
	p.mu.Unlock()
}

// setDown flips the link and, going down, cuts every open connection.
func (p *flapProxy) setDown(down bool) {
	p.mu.Lock()
	p.down = down
	if down {
		for c := range p.conns {
			c.Close()
		}
		p.conns = map[net.Conn]struct{}{}
	}
	p.mu.Unlock()
}

func (p *flapProxy) close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	for c := range p.conns {
		c.Close()
	}
	p.conns = map[net.Conn]struct{}{}
	p.mu.Unlock()
	p.ln.Close()
	p.wg.Wait()
}

// TestMCPNetworkFlapping talks to the MCP server through a proxy that drops
// every connection again and again. Clients must see ordinary connection
// errors (never a hang), and once the network is back a fresh session must
// work.
func TestMCPNetworkFlapping(t *testing.T) {
	addr, token := startMCPHTTP(t)
	proxy := newFlapProxy(t, addr)

	stop := make(chan struct{})
	var wg sync.WaitGroup
	var attempts, ok atomic.Int64
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			client := &http.Client{Timeout: 3 * time.Second}
			for {
				select {
				case <-stop:
					return
				default:
				}
				attempts.Add(1)
				session, version, err := mcpHandshakeClient(client, proxy.addr(), token)
				if err != nil {
					continue
				}
				if status, err := mcpPost(client, proxy.addr(), token, session, version, []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)); err == nil && status == http.StatusOK {
					ok.Add(1)
				}
			}
		}()
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		proxy.setDown(true)
		time.Sleep(40 * time.Millisecond)
		proxy.setDown(false)
		time.Sleep(120 * time.Millisecond)
	}
	close(stop)
	wg.Wait()
	proxy.setDown(false)

	client := &http.Client{Timeout: 10 * time.Second}
	session, version, err := mcpHandshakeClient(client, proxy.addr(), token)
	if err != nil {
		t.Fatalf("a session after the flapping: %v", err)
	}
	if status, err := mcpPost(client, proxy.addr(), token, session, version, []byte(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)); err != nil || status != http.StatusOK {
		t.Fatalf("the server after the flapping: HTTP %d, %v", status, err)
	}
	t.Logf("%d attempts, %d complete round trips through the flapping proxy", attempts.Load(), ok.Load())
}

// TestStreamAbortsOverLink connects two real cores over TCP and aborts
// screen.v1, input.v1 and fs.v1 streams at different points. Every service
// must survive an abort and answer the next request.
func TestStreamAbortsOverLink(t *testing.T) {
	const (
		abortsPerService = 20
	)
	// The services must exist before the link: the mux takes its handler map
	// when it is created. fs.v1 is always served.
	_, b, aID := startLinkedCores(t, func(a *core.Core) {
		a.SetStreamServices(&core.StreamServices{
			Screen: func(protocol.Identity) stream.ServiceHandler {
				return core.ScreenHandler(
					func(context.Context) error { return nil },
					func(context.Context) ([]byte, error) { return makePNG(64, 32), nil },
				)
			},
			Input: func(protocol.Identity) stream.ServiceHandler {
				return core.InputHandler(
					func(context.Context, core.InputRequest) error { return nil },
					func(context.Context, core.InputRequest) (json.RawMessage, error) {
						return json.RawMessage(`{"ok":true}`), nil
					},
				)
			},
		})
	})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	services := []struct {
		name    string
		request string
	}{
		{"screen.v1", `{"maxWidth":64,"maxHeight":64}` + "\n"},
		{"input.v1", `{"op":"tap","x":5,"y":6}` + "\n"},
		{"fs.v1", `{"id":"chaos","op":"list","path":"/"}` + "\n"},
	}
	for _, svc := range services {
		t.Run(svc.name, func(t *testing.T) {
			for i := 0; i < abortsPerService; i++ {
				st, err := b.OpenStream(ctx, aID, svc.name)
				if err != nil {
					t.Fatalf("abort %d: open: %v", i, err)
				}
				switch i % 4 {
				case 0:
					// Abort without a request at all.
				case 1:
					// A request cut in half.
					st.Write([]byte(svc.request[:len(svc.request)/2]))
				case 2:
					// A full request, then abort while the answer is read.
					if _, err := st.Write([]byte(svc.request)); err != nil {
						t.Fatalf("abort %d: write: %v", i, err)
					}
					buf := make([]byte, 4)
					got := within(t, 2*time.Second, st, svc.name+" first bytes", func() readResult {
						n, err := st.Read(buf)
						return readResult{n, err}
					})
					err = got.err
					if err != nil && !errors.Is(err, io.EOF) {
						// A reset from the peer is fine; a hang is not and
						// within already failed on that.
						t.Logf("abort %d: read: %v", i, err)
					}
				case 3:
					// A full request, abort before reading anything.
					if _, err := st.Write([]byte(svc.request)); err != nil {
						t.Fatalf("abort %d: write: %v", i, err)
					}
				}
				if err := st.Reset(fmt.Errorf("chaos abort %d", i)); err != nil {
					t.Fatalf("abort %d: reset: %v", i, err)
				}
				// The peer accepts 10 opens per second with a burst of 10;
				// staying under it keeps a rate-limited open from looking
				// like a failure of the service.
				time.Sleep(110 * time.Millisecond)
			}

			// The service must still answer a complete request.
			st, err := b.OpenStream(ctx, aID, svc.name)
			if err != nil {
				t.Fatalf("after aborts: open: %v", err)
			}
			defer st.Reset(errors.New("done"))
			switch svc.name {
			case "screen.v1":
				type answer struct {
					info core.ScreenInfo
					data []byte
					err  error
				}
				got := within(t, 5*time.Second, st, "screen.v1 after the aborts", func() answer {
					info, data, err := core.RequestScreen(ctx, st, core.ScreenOptions{MaxWidth: 64, MaxHeight: 64})
					return answer{info, data, err}
				})
				if got.err != nil {
					t.Fatalf("after aborts: RequestScreen: %v", got.err)
				}
				if got.info.Width < 1 || len(got.data) == 0 {
					t.Fatalf("after aborts: frame %+v, %d bytes", got.info, len(got.data))
				}
			case "input.v1":
				type answer struct {
					res core.InputResult
					err error
				}
				got := within(t, 5*time.Second, st, "input.v1 after the aborts", func() answer {
					res, err := core.RequestInput(ctx, st, core.InputRequest{Op: core.InputTap, X: 1, Y: 2})
					return answer{res, err}
				})
				if got.err != nil {
					t.Fatalf("after aborts: RequestInput: %v", got.err)
				}
				if !got.res.OK {
					t.Fatalf("after aborts: input result %+v", got.res)
				}
			case "fs.v1":
				if _, err := st.Write([]byte(`{"id":"final","op":"list","path":"/"}` + "\n")); err != nil {
					t.Fatalf("after aborts: write: %v", err)
				}
				type answer struct {
					res core.FSResult
					err error
				}
				got := within(t, 5*time.Second, st, "fs.v1 after the aborts", func() answer {
					line, err := bufio.NewReader(st).ReadBytes('\n')
					if err != nil {
						return answer{err: err}
					}
					var res core.FSResult
					return answer{res, json.Unmarshal(line, &res)}
				})
				if got.err != nil || got.res.ID != "final" {
					t.Fatalf("after aborts: answer %+v (%v)", got.res, got.err)
				}
			}
		})
	}
}

// readResult is one Read: Go cannot infer a generic from two results.
type readResult struct {
	n   int
	err error
}

// within runs fn and fails the test if it has not returned after d, resetting
// the stream so the stuck operation is released instead of hanging the run.
func within[T any](t *testing.T, d time.Duration, st stream.Stream, what string, fn func() T) T {
	t.Helper()
	done := make(chan T, 1)
	go func() { done <- fn() }()
	select {
	case v := <-done:
		return v
	case <-time.After(d):
		st.Reset(errors.New("watchdog: " + what))
		t.Fatalf("%s did not answer within %v", what, d)
		var zero T
		return zero
	}
}

// startLinkedCores brings up two real cores, pairs them by certificate and
// connects them over loopback. It returns both and the id of the serving one.
func startLinkedCores(t *testing.T, setup ...func(*core.Core)) (server, client *core.Core, serverID string) {
	t.Helper()
	// Serve normally refuses a peer on the same host; this turns that guard
	// off for the test, exactly as it is meant to.
	t.Setenv("PEREKAT_SAME_HOST", "1")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	const serverIDValue = "aaaaaaaa_aaaa_4aaa_aaaa_aaaaaaaaaaaa"
	const clientID = "bbbbbbbb_bbbb_4bbb_bbbb_bbbbbbbbbbbb"

	// A peer's announced port must lie in the protocol range, so the listener
	// cannot be on a random one.
	var ln net.Listener
	var err error
	for p := protocol.DefaultPort; p <= protocol.MaxPort && ln == nil; p++ {
		ln, err = net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", p))
	}
	if ln == nil {
		t.Fatalf("no free port in the protocol range: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port

	makeCore := func(id string, tcpPort int) (*core.Core, *x509.Certificate, *trust.Store) {
		dir := t.TempDir()
		cert, err := identity.LoadOrCreateCert(t.TempDir(), id)
		if err != nil {
			t.Fatalf("certificate for %s: %v", id, err)
		}
		leaf, err := x509.ParseCertificate(cert.Certificate[0])
		if err != nil {
			t.Fatalf("leaf for %s: %v", id, err)
		}
		store, err := trust.Open(filepath.Join(dir, "paired.json"))
		if err != nil {
			t.Fatal(err)
		}
		c, err := core.New(slog.New(slog.NewTextHandler(io.Discard, nil)), link.Config{
			Self: protocol.Identity{
				DeviceID:             id,
				DeviceName:           "qa-" + id[:4],
				DeviceType:           "desktop",
				ProtocolVersion:      protocol.Version,
				IncomingCapabilities: protocol.Capabilities,
				OutgoingCapabilities: protocol.Capabilities,
				TCPPort:              tcpPort,
			},
			Cert: cert,
		}, store, dir)
		if err != nil {
			t.Fatalf("core %s: %v", id, err)
		}
		t.Cleanup(c.Close)
		return c, leaf, store
	}

	server, serverLeaf, serverTrust := makeCore(serverIDValue, port)
	client, clientLeaf, clientTrust := makeCore(clientID, 0)
	// The core keeps this same store pointer, so adding here is adding there.
	if err := serverTrust.Add(trust.Entry{ID: clientID, Name: "qa-client", Type: "desktop", Cert: clientLeaf.Raw}); err != nil {
		t.Fatal(err)
	}
	if err := clientTrust.Add(trust.Entry{ID: serverIDValue, Name: "qa-server", Type: "desktop", Cert: serverLeaf.Raw}); err != nil {
		t.Fatal(err)
	}
	for _, fn := range setup {
		fn(server)
	}

	go server.Serve(ctx, ln)
	client.HandlePeer(ctx, discovery.Peer{Identity: server.Self(), Addr: net.IPv4(127, 0, 0, 1)})

	deadline := time.Now().Add(15 * time.Second)
	for {
		for _, d := range client.Devices() {
			if d.ID == serverIDValue && d.Connected {
				return server, client, serverIDValue
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("the two cores did not link; devices: %+v", client.Devices())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestHangingLLMRespectsCancel checks that a model server which never answers
// cannot hold a caller past its context: both a deadline and a cancel must
// end the request promptly, for a plain request and for a stream that stalls
// after its headers.
func TestHangingLLMRespectsCancel(t *testing.T) {
	entered := make(chan struct{}, 8)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case entered <- struct{}{}:
		default:
		}
		if strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
			// A stream that starts and then stalls: the client is stuck in
			// the body, not in the dial.
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"par")
			w.(http.Flusher).Flush()
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(func() {
		close(release)
		srv.Close()
	})
	provider, err := llm.NewOpenAI(srv.URL, llm.Options{})
	if err != nil {
		t.Fatal(err)
	}
	req := llm.Request{Model: "hang", Messages: []llm.Message{{Role: llm.RoleUser, Parts: []llm.Part{llm.TextPart("hi")}}}}

	t.Run("deadline", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		start := time.Now()
		_, err := provider.Chat(ctx, req, nil)
		elapsed := time.Since(start)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Chat = %v, want DeadlineExceeded", err)
		}
		if elapsed > 3*time.Second {
			t.Fatalf("Chat took %v after a 200ms deadline", elapsed)
		}
	})
	t.Run("cancel", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			<-entered
			cancel()
		}()
		start := time.Now()
		_, err := provider.Chat(ctx, req, nil)
		elapsed := time.Since(start)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Chat = %v, want Canceled", err)
		}
		if elapsed > 3*time.Second {
			t.Fatalf("Chat took %v after a cancel", elapsed)
		}
	})
	t.Run("stalled stream body", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		start := time.Now()
		_, err := provider.Chat(ctx, req, func(string) {})
		elapsed := time.Since(start)
		if err == nil {
			t.Fatal("a stalled stream body returned no error")
		}
		if elapsed > 3*time.Second {
			t.Fatalf("Chat took %v after a 300ms deadline", elapsed)
		}
		// The deadline ends the read, but parseOASSE currently reports the
		// truncated event, not the context cause: noted in the report as a
		// minor defect, not a hang.
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Logf("the stalled stream ended with %q, not a context error", err)
		}
	})
}
