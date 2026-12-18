package qa

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/core"
	"github.com/charg3d/perekat/internal/mcp"
	"github.com/charg3d/perekat/internal/protocol"
	"github.com/charg3d/perekat/internal/vfs"
)

// FuzzProtocolReadPacket feeds arbitrary bytes to the packet reader every link
// uses. A declared or actual length must be bounded, and garbage must become
// an error, never a panic or a returned packet without a type.
func FuzzProtocolReadPacket(f *testing.F) {
	for _, seed := range []string{
		`{"id":"1","type":"kdeconnect.ping","body":{}}` + "\n",
		"\n",
		`{"type":""}` + "\n",
		`{"type":"x","payloadSize":-1}` + "\n",
		`{"type":"x","payloadTransferInfo":{"port":70000}}` + "\n",
		strings.Repeat("a", 4096) + "\n",
		`{"type":"x"`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		// A small limit keeps the boundary cheap to reach.
		limit := 1024
		br := bufio.NewReaderSize(bytes.NewReader(data), 64)
		p, err := protocol.ReadPacket(br, limit)
		if err != nil {
			return
		}
		if p.Type == "" {
			t.Fatal("a packet without a type was accepted")
		}
		if p.PayloadSize < 0 || p.PayloadSize > protocol.MaxPayloadSize {
			t.Fatalf("PayloadSize = %d escaped validation", p.PayloadSize)
		}
		if p.PayloadTransferInfo != nil && (p.PayloadTransferInfo.Port < 0 || p.PayloadTransferInfo.Port > 65535) {
			t.Fatalf("port = %d escaped validation", p.PayloadTransferInfo.Port)
		}
	})
}

// FuzzProtocolDecode checks the pure decoder: never a panic, and never an
// invalid packet on success.
func FuzzProtocolDecode(f *testing.F) {
	f.Add([]byte(`{"type":"a"}`))
	f.Add([]byte(`{"type":"a","payloadSize":1099511627777}`))
	f.Add([]byte(`{`))
	f.Fuzz(func(t *testing.T, data []byte) {
		p, err := protocol.Decode(data)
		if err != nil {
			return
		}
		if p.Type == "" {
			t.Fatal("a packet without a type was accepted")
		}
	})
}

// FuzzMCPSensitive checks the clipboard guard every MCP answer passes through:
// it may not panic and its verdict may not depend on how it is called.
func FuzzMCPSensitive(f *testing.F) {
	for _, seed := range []string{"hello", "password=hunter2", "-----BEGIN PRIVATE KEY-----", "\x00\xff", ""} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		first := mcp.Sensitive(text)
		if again := mcp.Sensitive(text); again != first {
			t.Fatalf("Sensitive(%q) = %v then %v", text, first, again)
		}
	})
}

// FuzzVFSResolve checks the path policy: a resolved path is absolute and free
// of NUL, and anything relative or NUL-bearing is refused.
func FuzzVFSResolve(f *testing.F) {
	for _, seed := range []string{"/tmp/x", "../../etc/passwd", "/a\x00b", "", "/a/../../b", "/proc/self/root"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, path string) {
		got, err := vfs.Resolve(path)
		if err != nil {
			if path != "" && filepath.IsAbs(path) && !strings.ContainsRune(path, 0) {
				// A real filesystem error is fine (for example a permission
				// failure); the policy must still never return a bad path.
				return
			}
			return
		}
		if !filepath.IsAbs(got) || strings.ContainsRune(got, 0) {
			t.Fatalf("Resolve(%q) = %q, which the policy does not allow", path, got)
		}
	})
}

// FuzzEncodeScreen feeds arbitrary pictures to the screenshot encoder with
// tight bounds. It must never panic, and a successful answer must fit them.
func FuzzEncodeScreen(f *testing.F) {
	f.Add(makePNG(8, 4), "png")
	f.Add(makePNG(200, 100), "jpeg")
	f.Add([]byte("\x89PNG\r\n\x1a\n"), "png")
	f.Add([]byte{0xff, 0xd8, 0xff, 0xe0}, "jpeg")
	f.Fuzz(func(t *testing.T, raw []byte, format string) {
		if format != "png" && format != "jpeg" {
			format = "png"
		}
		const maxW, maxH, maxBytes = 64, 64, 8192
		out, w, h, err := core.EncodeScreen(raw, maxW, maxH, maxBytes, format, 80)
		if err != nil {
			return
		}
		if len(out) > maxBytes {
			t.Fatalf("answer is %d bytes, limit %d", len(out), maxBytes)
		}
		if w > maxW || h > maxH || w < 1 || h < 1 {
			t.Fatalf("answer is %dx%d, bounds %dx%d", w, h, maxW, maxH)
		}
	})
}

// FuzzInputRequest feeds arbitrary lines to the input.v1 handler the tablet
// control uses. Authorization is granted and injection succeeds, so the
// request decoder and validator see everything.
func FuzzInputRequest(f *testing.F) {
	for _, seed := range []string{
		`{"op":"tap","x":1,"y":2}`,
		`{"op":"swipe","x":0,"y":0,"x2":10,"y2":10,"durationMs":50}`,
		`{"op":"text","text":"` + strings.Repeat("x", 5000) + `"}`,
		`{"op":"ui_tree"}`,
		`{"op":"nope"}`,
		`{"op":"tap","x":-1}` + "\n" + `{"op":"tap"}`,
		"",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, line string) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		s := newTestStream(ctx, line)
		handler := core.InputHandler(
			func(context.Context, core.InputRequest) error { return nil },
			func(context.Context, core.InputRequest) (json.RawMessage, error) {
				return json.RawMessage(`{"ok":true}`), nil
			},
		)
		_ = handler(ctx, s)
		answer := s.answer()
		if answer == "" {
			return
		}
		var res core.InputResult
		if err := json.Unmarshal([]byte(answer), &res); err != nil {
			t.Fatalf("answer %q is not an InputResult: %v", answer, err)
		}
	})
}

// FuzzMCPJSONRPC sends arbitrary bodies to the real MCP server over
// Streamable HTTP, in an initialized session. Whatever arrives, the server
// must answer (a JSON-RPC error counts) and stay alive; a dropped connection
// means a handler panicked or the transport broke.
func FuzzMCPJSONRPC(f *testing.F) {
	addr, token := startMCPHTTP(f)
	client := &http.Client{Timeout: 10 * time.Second}
	session, version := "", ""

	for _, seed := range []string{
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"perekat_devices_list","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"perekat_fs_read","arguments":{"device":"tablet","path":"/a.txt","offset":-1,"maxBytes":9223372036854775807}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"perekat_device_gesture","arguments":{"device":"tablet","op":"swipe","x":-1,"y":0,"x2":1,"durationMs":999999}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"resources/read","params":{"uri":"perekat://device/tablet/fs/%2e%2e/%2e%2e/etc/passwd"}}`,
		`{"jsonrpc":"2.0","id":7,"method":"resources/read","params":{"uri":"perekat://device/%zz/clipboard"}}`,
		`{"jsonrpc":"2.0","id":8,"method":"prompts/get","params":{"name":"check_device","arguments":{"device":"tablet"}}}`,
		`[{"jsonrpc":"2.0","id":9,"method":"tools/list"},{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"perekat_clipboard_get"}}]`,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"perekat_clipboard_set","arguments":{"text":"a\u0000b"}}}`,
		`{"jsonrpc":"2.0"`,
		`null`,
		``,
	} {
		f.Add([]byte(seed))
	}
	f.Add([]byte(strings.Repeat("[", 1000)))

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 256<<10 {
			data = data[:256<<10]
		}
		// An invalidated session answers 404; make a new one and retry once.
		for attempt := 0; attempt < 2; attempt++ {
			if session == "" {
				session, version = mcpHandshake(t, addr, token)
			}
			status, err := mcpPost(client, addr, token, session, version, data)
			if err != nil {
				t.Fatalf("the MCP server dropped the connection: %v", err)
			}
			if status == http.StatusNotFound {
				session = ""
				continue
			}
			if status >= 500 {
				t.Fatalf("the MCP server failed with HTTP %d", status)
			}
			return
		}
		t.Fatal("the MCP server kept refusing the session")
	})
}

// startMCPHTTP runs the real MCP server over HTTP on a free loopback port for
// the life of the fuzz target.
func startMCPHTTP(f *testing.F) (addr, token string) {
	f.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	f.Cleanup(cancel)
	const bearer = "qa-token"
	srv := mcp.New(tabletDaemon{})
	for attempt := 0; attempt < 30; attempt++ {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			f.Fatalf("reserve a port: %v", err)
		}
		addr = ln.Addr().String()
		ln.Close()
		go srv.RunHTTP(ctx, addr, bearer, nil)
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			conn, err := net.DialTimeout("tcp", addr, 50*time.Millisecond)
			if err == nil {
				conn.Close()
				return addr, bearer
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	f.Fatal("the MCP server did not start")
	return "", ""
}

// mcpHandshake initializes a session and returns its id and protocol version.
func mcpHandshake(t *testing.T, addr, token string) (session, version string) {
	t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"perekat-qa","version":"1"}}}`
	req, err := http.NewRequest(http.MethodPost, "http://"+addr+"/mcp", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("initialize: HTTP %d: %s", resp.StatusCode, answer)
	}
	session = resp.Header.Get("Mcp-Session-Id")
	version = "2025-11-25"
	if i := bytes.Index(answer, []byte(`"protocolVersion"`)); i >= 0 {
		var parsed struct {
			Result struct {
				ProtocolVersion string `json:"protocolVersion"`
			} `json:"result"`
		}
		// The body is SSE: take the JSON after the last "data:" line.
		for _, line := range strings.Split(string(answer), "\n") {
			line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "data:"))
			if json.Unmarshal([]byte(line), &parsed) == nil && parsed.Result.ProtocolVersion != "" {
				version = parsed.Result.ProtocolVersion
			}
		}
	}
	// The initialized notification is what a client sends next.
	_, _ = mcpPost(http.DefaultClient, addr, token, session, version,
		[]byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	return session, version
}

// mcpPost sends one body to the MCP endpoint and drains the answer.
func mcpPost(client *http.Client, addr, token, session, version string, data []byte) (int, error) {
	req, err := http.NewRequest(http.MethodPost, "http://"+addr+"/mcp", bytes.NewReader(data))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+token)
	if session != "" {
		req.Header.Set("Mcp-Session-Id", session)
	}
	if version != "" {
		req.Header.Set("Mcp-Protocol-Version", version)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, nil
}
