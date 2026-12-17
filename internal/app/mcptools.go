package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/charg3d/perekat/internal/llm"
	"github.com/charg3d/perekat/internal/mcp"
	"github.com/charg3d/perekat/internal/version"
)

// MCPTools runs the daemon's MCP tools in this process.
type MCPTools struct {
	session *sdk.ClientSession
	// stop ends the private server behind the session, when there is one.
	stop func()
}

// ToolList converts the server's tools to the agent's tool descriptions.
func (m *MCPTools) Tools(ctx context.Context) ([]llm.Tool, error) {
	res, err := m.session.ListTools(ctx, nil)
	if err != nil {
		return nil, err
	}
	out := make([]llm.Tool, 0, len(res.Tools))
	for _, t := range res.Tools {
		schema, err := json.Marshal(t.InputSchema)
		if err != nil {
			return nil, fmt.Errorf("tool %s: %w", t.Name, err)
		}
		out = append(out, llm.Tool{Name: t.Name, Description: t.Description, Schema: string(schema)})
	}
	return out, nil
}

// Call runs one tool and returns its answer. A tool error is returned as an
// error carrying the text the model should see.
func (m *MCPTools) Call(ctx context.Context, name, arguments string) (llm.ToolResult, error) {
	var args any
	if strings.TrimSpace(arguments) != "" {
		if err := json.Unmarshal([]byte(arguments), &args); err != nil {
			return llm.ToolResult{}, fmt.Errorf("arguments of %s are not JSON: %w", name, err)
		}
	}
	res, err := m.session.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return llm.ToolResult{}, err
	}
	var out llm.ToolResult
	var text strings.Builder
	for _, c := range res.Content {
		switch c := c.(type) {
		case *sdk.TextContent:
			text.WriteString(c.Text)
		case *sdk.ImageContent:
			out.Images = append(out.Images, llm.Image{MIME: c.MIMEType, Data: c.Data})
		}
	}
	out.Text = text.String()
	if res.IsError {
		return out, fmt.Errorf("%s failed: %s", name, out.Text)
	}
	return out, nil
}

// Close ends the MCP session and the private server behind it.
func (m *MCPTools) Close() error {
	var err error
	if m.session != nil {
		err = m.session.Close()
	}
	if m.stop != nil {
		m.stop()
		m.stop = nil
	}
	return err
}

// ServeMCP serves the tools of an MCP server on a private loopback port and
// returns its address, its bearer token and a stop function.
func ServeMCP(ctx context.Context, daemon mcp.Daemon, log *slog.Logger) (addr, token string, stop func(), err error) {
	addr, err = reserveLoopbackAddr()
	if err != nil {
		return "", "", nil, err
	}
	token, err = randomToken()
	if err != nil {
		return "", "", nil, err
	}
	runCtx, cancel := context.WithCancel(ctx)
	server := mcp.New(daemon)
	failed := make(chan error, 1)
	go func() { failed <- server.RunHTTP(runCtx, addr, token, log) }()
	if err := waitLoopback(ctx, addr, failed); err != nil {
		cancel()
		return "", "", nil, err
	}
	return addr, token, cancel, nil
}

// OpenMCPTools serves the daemon's tools and connects to them.
func OpenMCPTools(ctx context.Context, daemon mcp.Daemon, log *slog.Logger) (*MCPTools, error) {
	addr, token, stop, err := ServeMCP(ctx, daemon, log)
	if err != nil {
		return nil, err
	}
	tools, err := ConnectMCP(ctx, "http://"+addr+"/mcp", token)
	if err != nil {
		stop()
		return nil, err
	}
	tools.stop = stop
	return tools, nil
}

// ConnectMCP connects to an MCP Streamable HTTP endpoint.
func ConnectMCP(ctx context.Context, endpoint, token string) (*MCPTools, error) {
	client := &http.Client{Transport: bearerRoundTripper{token: token, next: http.DefaultTransport}}
	session, err := sdk.NewClient(&sdk.Implementation{Name: "perekat-ai", Version: version.Version}, nil).
		Connect(ctx, &sdk.StreamableClientTransport{Endpoint: endpoint, HTTPClient: client}, nil)
	if err != nil {
		return nil, err
	}
	return &MCPTools{session: session}, nil
}

// bearerRoundTripper adds the MCP bearer token.
type bearerRoundTripper struct {
	token string
	next  http.RoundTripper
}

// RoundTrip implements http.RoundTripper.
func (b bearerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header.Set("Authorization", "Bearer "+b.token)
	return b.next.RoundTrip(clone)
}

// reserveLoopbackAddr returns a loopback address that was free a moment ago.
func reserveLoopbackAddr() (string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer ln.Close()
	return ln.Addr().String(), nil
}

// randomToken makes a bearer token.
func randomToken() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

// waitLoopback waits until the address accepts connections or the server
// gives up.
func waitLoopback(ctx context.Context, addr string, failed <-chan error) error {
	deadline := time.Now().Add(2 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp", addr, 50*time.Millisecond)
		if err == nil {
			conn.Close()
			return nil
		}
		select {
		case err := <-failed:
			return fmt.Errorf("MCP server did not start: %w", err)
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("MCP server did not start on %s", addr)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// DeviceTools fills in a default device for tools whose schema has a device
// argument. It lets "perekat ask -device tablet" reach the tools without the
// model repeating the name.
type DeviceTools struct {
	base   llm.ToolRunner
	device string

	mu       sync.Mutex
	withDev  map[string]bool
	discover bool
}

// WithDevice wraps tools with a default device. An empty device returns the
// tools unchanged.
func WithDevice(base llm.ToolRunner, device string) llm.ToolRunner {
	if base == nil || device == "" {
		return base
	}
	return &DeviceTools{base: base, device: device}
}

// Tools implements llm.ToolRunner.
func (d *DeviceTools) Tools(ctx context.Context) ([]llm.Tool, error) {
	tools, err := d.base.Tools(ctx)
	if err != nil {
		return nil, err
	}
	withDev := make(map[string]bool, len(tools))
	for _, t := range tools {
		withDev[t.Name] = schemaHasDevice(t.Schema)
	}
	d.mu.Lock()
	d.withDev, d.discover = withDev, true
	d.mu.Unlock()
	return tools, nil
}

// Call implements llm.ToolRunner.
func (d *DeviceTools) Call(ctx context.Context, name, arguments string) (llm.ToolResult, error) {
	d.mu.Lock()
	known := d.discover && d.withDev[name]
	d.mu.Unlock()
	if known {
		arguments = withDeviceArg(arguments, d.device)
	}
	return d.base.Call(ctx, name, arguments)
}

// schemaHasDevice reports whether a tool schema declares a device property.
func schemaHasDevice(schema string) bool {
	var s struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal([]byte(schema), &s); err != nil {
		return false
	}
	_, ok := s.Properties["device"]
	return ok
}

// withDeviceArg adds device to a JSON object unless it is already set.
func withDeviceArg(arguments, device string) string {
	var args map[string]any
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return arguments
	}
	if _, ok := args["device"]; ok {
		return arguments
	}
	if args == nil {
		args = map[string]any{}
	}
	args["device"] = device
	out, err := json.Marshal(args)
	if err != nil {
		return arguments
	}
	return string(out)
}
