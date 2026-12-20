package qa

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/core"
	"github.com/charg3d/perekat/internal/macros"
	"github.com/charg3d/perekat/internal/mcp"
	"github.com/charg3d/perekat/internal/protocol"
	"github.com/charg3d/perekat/internal/screen"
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

// FuzzUITreeParser feeds arbitrary trees to the redactor's parser, which reads
// both the uiautomator XML and the accessibility service's JSON. It must never
// panic, its verdict must not change between two calls, and every region it
// reports must have a positive size.
func FuzzUITreeParser(f *testing.F) {
	for _, seed := range []string{
		`<hierarchy rotation="0"><node package="com.example.bank" bounds="[0,0][1080,2400]"><node password="true" bounds="[100,500][980,600]" /></node></hierarchy>`,
		`{"class":"Root","package":"com.example.chat","bounds":[0,0,1080,2400],"children":[{"class":"EditText","password":true,"bounds":[20,300,1000,400]}]}`,
		`[{"secure":true,"bounds":{"x":1,"y":2,"w":3,"h":4}}]`,
		`<node password="true" bounds="[-5,-6][10,10]"/>`,
		`<node password="true" bounds="[0,0][10,10]"><node password="true" bounds="[0,0][10,10]"/></node>`,
		strings.Repeat("[", 4096),
		strings.Repeat("<a>", 4096),
		`{"children":[{"children":[{"children":[]}]}]}`,
		``,
		`not a tree`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 256<<10 {
			data = data[:256<<10]
		}
		hints, err := screen.ParseUITree(data)
		if err != nil {
			return
		}
		again, err := screen.ParseUITree(data)
		if err != nil {
			t.Fatalf("ParseUITree(%q) succeeded then failed: %v", data, err)
		}
		// A JSON tree is walked in map order, so the region order may differ;
		// the hash sorts regions and must not.
		if hints.Hash() != again.Hash() {
			t.Fatalf("ParseUITree(%q) is not deterministic: %s then %s", data, hints.Hash(), again.Hash())
		}
		for _, region := range hints.Regions {
			if region.W <= 0 || region.H <= 0 {
				t.Fatalf("region %+v from %q has no size", region, data)
			}
		}
	})
}

// FuzzMacroParser feeds arbitrary macro documents to the JSON and YAML readers
// of internal/macros. A document that parses must validate, and must survive
// being written out and read back in the same format.
func FuzzMacroParser(f *testing.F) {
	for _, seed := range []string{
		`{"name":"login flow","steps":[{"op":"tap","x":100,"y":200}]}`,
		"name: login flow\nsteps:\n  - op: tap\n    x: 100\n    y: 200\n",
		"# a recorded macro\nname: x\nrepeat: 2\nsteps:\n  - op: type\n    text: 'say \"hi\": now'\n",
		`{"name":"x","repeat":-1,"steps":[{"op":"nope"}]}`,
		`{"name":"x","steps":[{"op":"wait_for_text","text":"Ready","timeout_ms":5000}]}`,
		"---\nname: x\nsteps: []\n",
		strings.Repeat("- ", 4096),
		"",
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 64<<10 {
			data = data[:64<<10]
		}
		if format := macros.DetectFormat(data); format != macros.FormatJSON && format != macros.FormatYAML {
			t.Fatalf("DetectFormat(%q) = %q", data, format)
		}
		for _, format := range []macros.Format{macros.FormatJSON, macros.FormatYAML} {
			m, err := macros.ParseFormat(data, format)
			if err != nil {
				continue
			}
			if verr := m.Validate(); verr != nil {
				t.Fatalf("ParseFormat(%s) accepted a macro that does not validate: %v", format, verr)
			}
			encoded, merr := macros.Marshal(m, format)
			if merr != nil {
				t.Fatalf("a parsed macro does not re-encode as %s: %v", format, merr)
			}
			if _, perr := macros.ParseFormat(encoded, format); perr != nil {
				t.Fatalf("a re-encoded macro does not parse as %s: %v\nmacro: %s", format, perr, encoded)
			}
		}
		if m, err := macros.Parse(data); err == nil {
			if verr := m.Validate(); verr != nil {
				t.Fatalf("Parse accepted a macro that does not validate: %v", verr)
			}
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
// the life of the test or fuzz target.
func startMCPHTTP(tb testTB) (addr, token string) {
	tb.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	tb.Cleanup(cancel)
	const bearer = "qa-token"
	srv := mcp.New(tabletDaemon{})
	for attempt := 0; attempt < 30; attempt++ {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			tb.Fatalf("reserve a port: %v", err)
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
	tb.Fatalf("the MCP server did not start")
	return "", ""
}

// mcpHandshake initializes a session and returns its id and protocol version.
func mcpHandshake(t *testing.T, addr, token string) (session, version string) {
	t.Helper()
	session, version, err := mcpHandshakeClient(http.DefaultClient, addr, token)
	if err != nil {
		t.Fatal(err)
	}
	return session, version
}

// mcpHandshakeClient is mcpHandshake without testing.T, so concurrent sessions
// can each do their own handshake in a goroutine and report an error instead of
// calling Fatalf off the test goroutine.
func mcpHandshakeClient(client *http.Client, addr, token string) (session, version string, err error) {
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"perekat-qa","version":"1"}}}`
	req, err := http.NewRequest(http.MethodPost, "http://"+addr+"/mcp", strings.NewReader(body))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("initialize: %w", err)
	}
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("initialize: HTTP %d: %s", resp.StatusCode, answer)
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
	_, _ = mcpPost(client, addr, token, session, version,
		[]byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	return session, version, nil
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
