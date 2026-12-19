// Package ipc lets the command line and the GUI talk to the running daemon
// over HTTP on a local socket.
package ipc

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/charg3d/perekat/internal/adb"
	"github.com/charg3d/perekat/internal/agentpolicy"
	"github.com/charg3d/perekat/internal/compute"
	"github.com/charg3d/perekat/internal/core"
	"github.com/charg3d/perekat/internal/deploy"
	"github.com/charg3d/perekat/internal/identity"
	"github.com/charg3d/perekat/internal/protocol"
)

// SocketPath returns where the daemon listens for local clients.
func SocketPath() (string, error) {
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return filepath.Join(dir, "perekat.sock"), nil
	}
	dir, err := identity.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "perekat.sock"), nil
}

// maxSocketPath is the usable length of a unix socket path. The kernel
// stores it in a fixed field (108 bytes including the terminator on Linux,
// less on some systems), so a longer path fails with a cryptic error.
const maxSocketPath = 100

// checkSocketPath rejects a path the kernel cannot bind.
func checkSocketPath(path string) error {
	if len(path) > maxSocketPath {
		return fmt.Errorf("the socket path is too long (%d bytes, at most %d): %s", len(path), maxSocketPath, path)
	}
	return nil
}

// removeSocket unlinks the socket only if it is still the one this daemon
// created, so a shutting-down daemon does not remove its successor's socket.
func removeSocket(path string, created os.FileInfo) {
	now, err := os.Lstat(path)
	if err != nil || !os.SameFile(created, now) {
		return
	}
	os.Remove(path)
}

// Serve exposes c on the local socket until ctx is cancelled.
func Serve(ctx context.Context, c *core.Core, opts ...Option) error {
	path, err := SocketPath()
	if err != nil {
		return err
	}
	if err := checkSocketPath(path); err != nil {
		return err
	}
	if conn, err := net.DialTimeout("unix", path, time.Second); err == nil {
		conn.Close()
		return errors.New("perekat daemon is already running")
	}
	os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	created, err := os.Lstat(path)
	if err != nil {
		ln.Close()
		return err
	}
	defer removeSocket(path, created)
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return err
	}

	srv := &http.Server{Handler: Handler(c, opts...)}
	go func() {
		<-ctx.Done()
		srv.Close()
	}()
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// Handler returns the daemon's local API.
func Handler(c *core.Core, opts ...Option) http.Handler {
	return newServer(c, opts...).Handler()
}

// Option adjusts what the local API serves besides the built-in routes.
type Option func(*options)

type options struct {
	agent   *agentpolicy.Broker
	compute *compute.Manager
	mcp     MCPBridge
	adb     *adb.Client
	llm     LLMBackend
}

// WithAgent adds the agent approval and audit routes, backed by b. Without it
// the routes exist but answer with a deny-everything broker, so the route
// table does not depend on the caller.
func WithAgent(b *agentpolicy.Broker) Option {
	return func(o *options) { o.agent = b }
}

// WithCompute adds the compute routes, backed by m.
func WithCompute(m *compute.Manager) Option {
	return func(o *options) { o.compute = m }
}

// WithADB adds the ADB fallback for Android devices, backed by client. Without
// it an adb:<serial> device answers 503.
func WithADB(client *adb.Client) Option {
	return func(o *options) { o.adb = client }
}

// WithMCP adds the MCP over HTTP status routes, backed by bridge.
func WithMCP(bridge MCPBridge) Option {
	return func(o *options) { o.mcp = bridge }
}

// WithLLM adds the local AI routes (models and one streamed question), backed
// by backend. Without it they answer 503.
func WithLLM(backend LLMBackend) Option {
	return func(o *options) { o.llm = backend }
}

// newServer registers the built-in routes in a Server.
func newServer(c *core.Core, opts ...Option) *Server {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	if o.agent == nil {
		o.agent = agentpolicy.New(agentpolicy.Config{Profile: agentpolicy.ProfileReadOnly})
	}
	s := New()
	for _, group := range [][]route{
		registerDeviceRoutes(c, o.agent, o.adb),
		registerFileRoutes(c),
		registerClipboardRoutes(c),
		registerSettingsRoutes(c),
		registerRelayRoutes(c),
		registerTransferRoutes(c),
		registerEventRoutes(c),
		registerAgentRoutes(c, o.agent, o.compute, o.mcp),
		registerComputeRoutes(c, o.compute),
		registerLLMRoutes(o.llm),
	} {
		for _, r := range group {
			s.Handle(r.Method, r.Pattern, r.Handler)
		}
	}
	return s
}

// ServeHTTP serves the API under /api/ and the given interface files on a
// local TCP listener, for a client that cannot use the socket. Every API call
// must carry the token: other programs on the machine can reach the port.
//
// extra, if given, handles the calls under /api/host/. opts are the same
// options the socket API was built with, so a browser sees the same agent and
// compute routes as a local client.
func ServeHTTP(ctx context.Context, ln net.Listener, c *core.Core, token string, assets fs.FS, extra http.Handler, opts ...Option) error {
	daemon := Handler(c, opts...)
	api := http.StripPrefix("/api", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if extra != nil && strings.HasPrefix(r.URL.Path, "/host/") {
			extra.ServeHTTP(w, r)
			return
		}
		daemon.ServeHTTP(w, r)
	}))
	mux := http.NewServeMux()
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		given := r.Header.Get("X-Perekat-Token")
		// A picture, a video or an event stream is asked for by the page
		// itself, which cannot add a header, so these may carry the token in
		// the address.
		if given == "" && r.Method == http.MethodGet && (strings.HasPrefix(r.URL.Path, "/api/fs/") || r.URL.Path == "/api/qr" || r.URL.Path == "/api/events") {
			given = r.URL.Query().Get("token")
		}
		if subtle.ConstantTimeCompare([]byte(given), []byte(token)) != 1 {
			http.Error(w, "wrong token", http.StatusForbidden)
			return
		}
		api.ServeHTTP(w, r)
	})
	mux.HandleFunc("POST /api/upload", func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Perekat-Token")), []byte(token)) != 1 {
			http.Error(w, "wrong token", http.StatusForbidden)
			return
		}
		if err := upload(c, r); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
		}
	})
	mux.Handle("/", http.FileServerFS(assets))

	srv := &http.Server{Handler: mux}
	go func() {
		<-ctx.Done()
		srv.Close()
	}()
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// upload receives files picked in the interface and sends them to a device.
// A client that cannot name files by path uses it instead of /send.
func upload(c *core.Core, r *http.Request) error {
	reader, err := r.MultipartReader()
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "perekat-upload-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	var paths []string
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		name := filepath.Base(part.FileName())
		if name == "." || name == string(filepath.Separator) {
			continue
		}
		// Each file gets a folder of its own, so equal names do not collide.
		sub, err := os.MkdirTemp(dir, "")
		if err != nil {
			return err
		}
		f, err := os.Create(filepath.Join(sub, name))
		if err != nil {
			return err
		}
		_, err = io.Copy(f, part)
		f.Close()
		if err != nil {
			return err
		}
		paths = append(paths, f.Name())
	}
	return c.SendFiles(r.URL.Query().Get("device"), paths)
}

// APIError is a failed local API call. Code is the machine-readable reason
// when the daemon sent one; Message is always readable by a person.
type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string {
	if e.Code != "" {
		return e.Code + ": " + e.Message
	}
	return e.Message
}

// WriteError answers with the daemon's JSON error envelope:
// {"error":{"code":"...","message":"..."}}.
func WriteError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]string{"code": code, "message": message},
	})
}

// Client calls the running daemon.
type Client struct {
	http http.Client
}

func NewClient() (*Client, error) {
	path, err := SocketPath()
	if err != nil {
		return nil, err
	}
	return &Client{http: http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				// A dead daemon must fail fast instead of hanging a tool call.
				d := net.Dialer{Timeout: 3 * time.Second}
				return d.DialContext(ctx, "unix", path)
			},
		},
	}}, nil
}

func (c *Client) Self() (protocol.Identity, error) {
	var out protocol.Identity
	return out, c.call(http.MethodGet, "/self", &out)
}

func (c *Client) Devices() ([]core.DeviceInfo, error) {
	var out []core.DeviceInfo
	return out, c.call(http.MethodGet, "/devices", &out)
}

func (c *Client) Pair(device, key string) (core.DeviceInfo, error) {
	var out core.DeviceInfo
	q := "/pair?device=" + url.QueryEscape(device)
	if key != "" {
		q += "&key=" + url.QueryEscape(key)
	}
	return out, c.call(http.MethodPost, q, &out)
}

func (c *Client) Unpair(device string) error {
	return c.call(http.MethodPost, "/unpair?device="+url.QueryEscape(device), nil)
}

// Remote toggles remote control of the device and reports whether it is now on.
func (c *Client) Remote(device string) (bool, error) {
	var active bool
	return active, c.call(http.MethodPost, "/remote?device="+url.QueryEscape(device), &active)
}

func (c *Client) RemoteOff() error {
	return c.call(http.MethodPost, "/remote/off", nil)
}

// FS performs a file operation on another device.
func (c *Client) FS(device string, req core.FSRequest) (core.FSResult, error) {
	var out core.FSResult
	return out, c.callBody(http.MethodPost, "/fs?device="+url.QueryEscape(device), req, &out)
}

// Paste describes a copy or a move of files between two devices.
type Paste struct {
	Src   string   `json:"src"`
	Paths []string `json:"paths"`
	Dst   string   `json:"dst"`
	Dir   string   `json:"dir"`
	Move  bool     `json:"move"`
}

func (c *Client) FSPaste(p Paste) error {
	return c.callBody(http.MethodPost, "/fs/paste", p, nil)
}

func (c *Client) Lock(device string) error {
	return c.call(http.MethodPost, "/lock?device="+url.QueryEscape(device), nil)
}

func (c *Client) Notifications() ([]core.Notification, error) {
	var out []core.Notification
	return out, c.call(http.MethodGet, "/notifications", &out)
}

func (c *Client) Reply(device, key, text string) error {
	return c.callBody(http.MethodPost, "/reply?device="+url.QueryEscape(device), map[string]string{"key": key, "text": text}, nil)
}

func (c *Client) Clips() ([]core.ClipEntry, error) {
	var out []core.ClipEntry
	return out, c.call(http.MethodGet, "/clipboard", &out)
}

// ClipAction uses, pins or drops an entry of the clipboard history.
func (c *Client) ClipAction(action string, id int64) error {
	method, path := http.MethodPost, "/clipboard/"+action
	if action == "drop" {
		method, path = http.MethodDelete, "/clipboard"
	}
	return c.call(method, path+"?id="+strconv.FormatInt(id, 10), nil)
}

// QR returns a QR code of a text as a PNG picture.
func (c *Client) QR(text string) ([]byte, error) {
	resp, err := c.http.Get("http://perekat/qr?text=" + url.QueryEscape(text))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, errorFromResponse(resp)
	}
	return io.ReadAll(resp.Body)
}

func (c *Client) Sync(device string) (core.SyncSettings, error) {
	var out core.SyncSettings
	return out, c.call(http.MethodGet, "/sync?device="+url.QueryEscape(device), &out)
}

func (c *Client) SaveSync(device string, s core.SyncSettings) error {
	return c.callBody(http.MethodPut, "/sync?device="+url.QueryEscape(device), s, nil)
}

// UIState returns what the window remembers between runs, as JSON.
func (c *Client) UIState() (string, error) {
	var out json.RawMessage
	err := c.call(http.MethodGet, "/ui", &out)
	return string(out), err
}

func (c *Client) SaveUIState(state string) error {
	return c.callBody(http.MethodPut, "/ui", json.RawMessage(state), nil)
}

func (c *Client) FSPreview(device, path string) (core.Preview, error) {
	var out core.Preview
	return out, c.call(http.MethodPost, "/fs/preview?device="+url.QueryEscape(device)+"&path="+url.QueryEscape(path), &out)
}

func (c *Client) FSOpen(device, path string) error {
	return c.call(http.MethodPost, "/fs/open?device="+url.QueryEscape(device)+"&path="+url.QueryEscape(path), nil)
}

// Files serves the daemon's calls that return file content, for a page that
// asks for them under /api/fs/.
func (c *Client) Files() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, "http://perekat"+strings.TrimPrefix(r.URL.Path, "/api")+"?"+r.URL.RawQuery, nil)
		if err != nil || !strings.HasPrefix(r.URL.Path, "/api/fs/") || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		if rng := r.Header.Get("Range"); rng != "" {
			req.Header.Set("Range", rng)
		}
		resp, err := c.http.Do(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		for name, values := range resp.Header {
			w.Header()[name] = values
		}
		w.WriteHeader(resp.StatusCode)
		io.Copy(w, resp.Body)
	})
}

func (c *Client) Settings() (core.Settings, error) {
	var out core.Settings
	return out, c.call(http.MethodGet, "/settings", &out)
}

func (c *Client) SaveSettings(s core.Settings) error {
	return c.callBody(http.MethodPut, "/settings", s, nil)
}

// Commands returns the commands this device offers to others.
func (c *Client) Commands() (map[string]string, error) {
	var out map[string]string
	return out, c.call(http.MethodGet, "/commands", &out)
}

func (c *Client) SaveCommands(commands map[string]string) error {
	return c.callBody(http.MethodPut, "/commands", commands, nil)
}

func (c *Client) RelayStatus() (core.RelayStatus, error) {
	var out core.RelayStatus
	return out, c.call(http.MethodGet, "/relay", &out)
}

// RelaySetup installs a relay server on a remote machine and joins it.
func (c *Client) RelaySetup(target deploy.Target) error {
	return c.callBody(http.MethodPost, "/relay/setup", target, nil)
}

// RelayJoin joins a relay server by a code from another device.
func (c *Client) RelayJoin(code string) error {
	return c.callBody(http.MethodPost, "/relay/join", code, nil)
}

func (c *Client) RelayLeave() error {
	return c.call(http.MethodPost, "/relay/leave", nil)
}

// Refresh makes the daemon announce itself again.
func (c *Client) Refresh() error {
	return c.call(http.MethodPost, "/refresh", nil)
}

func (c *Client) Ping(device string) error {
	return c.call(http.MethodPost, "/ping?device="+url.QueryEscape(device), nil)
}

func (c *Client) Ring(device string) error {
	return c.call(http.MethodPost, "/ring?device="+url.QueryEscape(device), nil)
}

// Run triggers one of the commands the device offers.
func (c *Client) Run(device, command string) error {
	return c.call(http.MethodPost, "/run?device="+url.QueryEscape(device)+"&command="+url.QueryEscape(command), nil)
}

// Send delivers files to the device and returns when the transfer is over.
func (c *Client) Send(device string, paths []string) error {
	return c.callBody(http.MethodPost, "/send?device="+url.QueryEscape(device), paths, nil)
}

func (c *Client) Transfers() ([]core.TransferInfo, error) {
	var out []core.TransferInfo
	return out, c.call(http.MethodGet, "/transfers", &out)
}

// CommandsPath returns the file that defines this device's commands.
func (c *Client) CommandsPath() (string, error) {
	var out string
	return out, c.call(http.MethodGet, "/commands-path", &out)
}

// ReadFile reads at most maxBytes of a file on a device and reports whether
// the file was longer. It is the typed form of GET /fs/raw, for callers that
// have no http.Request to give to Files.
func (c *Client) ReadFile(device, path string, maxBytes int64) ([]byte, bool, error) {
	return c.ReadFileAt(context.Background(), device, path, 0, maxBytes)
}

// ReadFileAt reads at most maxBytes of a file from offset and reports whether
// more bytes are left. It asks the daemon for a range, so a big file is never
// read from the start.
func (c *Client) ReadFileAt(ctx context.Context, device, path string, offset, maxBytes int64) ([]byte, bool, error) {
	if maxBytes <= 0 {
		maxBytes = 512 * 1024
	}
	if offset < 0 {
		offset = 0
	}
	q := url.Values{"device": {device}, "path": {path}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://perekat/fs/raw?"+q.Encode(), nil)
	if err != nil {
		return nil, false, err
	}
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, false, fmt.Errorf("daemon is not running (start it with `perekat daemon`): %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, false, errorFromResponse(resp)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(data)) > maxBytes {
		return data[:maxBytes], true, nil
	}
	return data, false, nil
}

func (c *Client) call(method, path string, out any) error {
	return c.callBody(method, path, nil, out)
}

func (c *Client) callBody(method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, "http://perekat"+path, body)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("daemon is not running (start it with `perekat daemon`): %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return errorFromResponse(resp)
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// errorFromResponse keeps the status code and, when the daemon sent the JSON
// envelope, its machine-readable code. An older daemon answers with plain
// text, which becomes the message.
func errorFromResponse(resp *http.Response) error {
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	apiErr := &APIError{Status: resp.StatusCode, Message: strings.TrimSpace(string(data))}
	var body struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(data, &body) == nil && body.Error.Message != "" {
		apiErr.Code, apiErr.Message = body.Error.Code, body.Error.Message
	}
	return apiErr
}
