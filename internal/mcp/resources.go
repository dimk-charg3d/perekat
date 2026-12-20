package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/charg3d/perekat/internal/agentpolicy"
)

// The file resource is a convenience for a client, not a way to walk a file
// system: one session may read a bounded number of files and bytes per window.
const (
	fileReadsPerWindow = 30
	fileBytesPerWindow = 2 << 20
	fileBudgetWindow   = time.Minute
	maxAuditResource   = 50
)

// addResources registers the device, screen, file, clipboard, task and audit
// resources.
func (s *Server) addResources() {
	assistant := []sdk.Role{"assistant"}
	both := []sdk.Role{"user", "assistant"}

	s.sdk.AddResource(&sdk.Resource{
		URI: "perekat://devices", Name: "devices", MIMEType: "application/json",
		Description: "The devices of this Perekat network.",
		Annotations: &sdk.Annotations{Audience: both, Priority: 1},
	}, s.resourceDevices)

	s.sdk.AddResource(&sdk.Resource{
		URI: "perekat://audit/recent", Name: "audit-recent", MIMEType: "application/json",
		Description: "The most recent decisions of the permission broker.",
		Annotations: &sdk.Annotations{Audience: assistant, Priority: 0.8},
	}, s.resourceAuditRecent)

	s.sdk.AddResourceTemplate(&sdk.ResourceTemplate{
		URITemplate: "perekat://device/{id}/state", Name: "device-state", MIMEType: "application/json",
		Description: "What a device is: type, connection, battery and the commands it offers.",
		Annotations: &sdk.Annotations{Audience: assistant, Priority: 0.9},
	}, s.resourceDeviceState)

	s.sdk.AddResourceTemplate(&sdk.ResourceTemplate{
		URITemplate: "perekat://device/{id}/ui-tree", Name: "device-ui-tree", MIMEType: "application/json",
		Description: "The accessibility tree of a device's screen, as perekat_device_ui_tree returns it.",
		Annotations: &sdk.Annotations{Audience: assistant, Priority: 0.9},
	}, s.resourceDeviceUITree)

	s.sdk.AddResourceTemplate(&sdk.ResourceTemplate{
		URITemplate: "perekat://device/{id}/fs/{+path}", Name: "device-file", MIMEType: "text/plain",
		Description: "A file on a device. Read a few files, not a folder tree: the session has a read budget.",
		Annotations: &sdk.Annotations{Audience: assistant, Priority: 0.3},
	}, s.resourceFile)

	s.sdk.AddResourceTemplate(&sdk.ResourceTemplate{
		URITemplate: "perekat://device/{id}/clipboard", Name: "device-clipboard", MIMEType: "application/json",
		Description: "The clipboard history of a device.",
		Annotations: &sdk.Annotations{Audience: assistant, Priority: 0.5},
	}, s.resourceClipboard)

	s.sdk.AddResourceTemplate(&sdk.ResourceTemplate{
		URITemplate: "perekat://tasks/{id}/logs", Name: "task-logs", MIMEType: "text/plain",
		Description: "The output of a compute task.",
		Annotations: &sdk.Annotations{Audience: assistant, Priority: 0.7},
	}, s.resourceTaskLogs)
}

func textResource(uri, text string) *sdk.ReadResourceResult {
	return &sdk.ReadResourceResult{Contents: []*sdk.ResourceContents{{URI: uri, MIMEType: "text/plain", Text: text}}}
}

func jsonResource(uri string, v any) (*sdk.ReadResourceResult, error) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	return &sdk.ReadResourceResult{Contents: []*sdk.ResourceContents{{
		URI: uri, MIMEType: "application/json", Text: string(data),
	}}}, nil
}

func (s *Server) resourceDevices(ctx context.Context, req *sdk.ReadResourceRequest) (*sdk.ReadResourceResult, error) {
	if err := s.authorize(ctx, "devices_list", agentpolicy.ActionRead, "", ""); err != nil {
		return nil, err
	}
	devices, err := s.daemon.Devices(ctx)
	if err != nil {
		return nil, err
	}
	return jsonResource(req.Params.URI, devices)
}

// resourceAuditRecent shows what the broker decided lately. Reading the log is
// itself a read request, so it is authorized like any other.
func (s *Server) resourceAuditRecent(ctx context.Context, req *sdk.ReadResourceRequest) (*sdk.ReadResourceResult, error) {
	if err := s.authorize(ctx, "agent_audit", agentpolicy.ActionRead, "", ""); err != nil {
		return nil, err
	}
	entries, err := s.daemon.Audit(ctx, 0, maxAuditResource)
	if err != nil {
		return nil, err
	}
	if entries == nil {
		entries = []agentpolicy.AuditEntry{}
	}
	return jsonResource(req.Params.URI, entries)
}

// findDevice resolves a device id or name against the daemon's list.
func (s *Server) findDevice(ctx context.Context, name string) (Device, error) {
	devices, err := s.daemon.Devices(ctx)
	if err != nil {
		return Device{}, err
	}
	for _, d := range devices {
		if d.ID == name || strings.EqualFold(d.Name, name) {
			return d, nil
		}
	}
	return Device{}, fmt.Errorf("no device named %q", name)
}

func (s *Server) resourceDeviceState(ctx context.Context, req *sdk.ReadResourceRequest) (*sdk.ReadResourceResult, error) {
	device, what, _, err := splitDeviceURI(req.Params.URI)
	if err != nil || what != "state" {
		return nil, fmt.Errorf("bad resource %q: want perekat://device/{id}/state", req.Params.URI)
	}
	if err := s.authorize(ctx, "device_info", agentpolicy.ActionRead, device, ""); err != nil {
		return nil, err
	}
	d, err := s.findDevice(ctx, device)
	if err != nil {
		return nil, err
	}
	return jsonResource(req.Params.URI, d)
}

func (s *Server) resourceDeviceUITree(ctx context.Context, req *sdk.ReadResourceRequest) (*sdk.ReadResourceResult, error) {
	device, what, _, err := splitDeviceURI(req.Params.URI)
	if err != nil || what != "ui-tree" {
		return nil, fmt.Errorf("bad resource %q: want perekat://device/{id}/ui-tree", req.Params.URI)
	}
	if err := s.authorize(ctx, "device_ui_tree", agentpolicy.ActionRead, device, ""); err != nil {
		return nil, err
	}
	ans, err := s.daemon.UITree(ctx, device)
	if err != nil {
		return nil, err
	}
	return jsonResource(req.Params.URI, uiTreeOut{Device: ans.Device, Format: ans.Format, Tree: string(ans.Tree)})
}

// splitDeviceURI parses perekat://device/<id>/<what>/<rest> and decodes the
// percent escapes a client puts in the device and path.
func splitDeviceURI(uri string) (device, what, rest string, err error) {
	const prefix = "perekat://device/"
	if !strings.HasPrefix(uri, prefix) {
		return "", "", "", fmt.Errorf("bad resource %q", uri)
	}
	tail := strings.TrimPrefix(uri, prefix)
	i := strings.IndexByte(tail, '/')
	if i <= 0 {
		return "", "", "", fmt.Errorf("bad resource %q", uri)
	}
	device, tail = unescapeURI(tail[:i]), tail[i+1:]
	j := strings.IndexByte(tail, '/')
	if j < 0 {
		return device, tail, "", nil
	}
	return device, tail[:j], unescapeURI(tail[j+1:]), nil
}

// unescapeURI decodes percent escapes, keeping the text as it is when it is
// not valid escaping (a client that sent a bare %).
func unescapeURI(s string) string {
	out, err := url.PathUnescape(s)
	if err != nil {
		return s
	}
	return out
}

// checkResourcePath rejects a path that names a whole tree or climbs out of
// one with "..". The daemon's sandbox still resolves and contains the path; this
// only keeps the resource from being used as a directory walker.
func checkResourcePath(p string) error {
	if strings.ContainsRune(p, 0) {
		return fmt.Errorf("path contains a NUL byte")
	}
	clean := path.Clean(p)
	if clean == "." || clean == "/" || clean == "" {
		return fmt.Errorf("refusing to read %q: name a file, not the root", p)
	}
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return fmt.Errorf("refusing to read %q: it climbs out of its folder", p)
	}
	return nil
}

// sessionKeyFor names the budget of a resource request: one per MCP session.
func sessionKeyFor(req *sdk.ReadResourceRequest) string {
	if req != nil && req.Session != nil {
		if id := req.Session.ID(); id != "" {
			return "session:" + id
		}
	}
	return "stdio"
}

func (s *Server) resourceFile(ctx context.Context, req *sdk.ReadResourceRequest) (*sdk.ReadResourceResult, error) {
	device, what, file, err := splitDeviceURI(req.Params.URI)
	if err != nil || what != "fs" || file == "" {
		return nil, fmt.Errorf("bad resource %q: want perekat://device/{id}/fs/{path}", req.Params.URI)
	}
	if err := checkResourcePath(file); err != nil {
		return nil, err
	}
	key := sessionKeyFor(req)
	if err := s.files.allow(key); err != nil {
		return nil, err
	}
	if err := s.authorize(ctx, "fs_read", agentpolicy.ActionRead, device, file); err != nil {
		return nil, err
	}
	chunk, err := s.daemon.Read(ctx, device, file, 0, maxReadBytes)
	if err != nil {
		return nil, err
	}
	if err := s.files.charge(key, int64(len(chunk.Data))); err != nil {
		return nil, err
	}
	if !utf8.Valid(chunk.Data) || containsNUL(chunk.Data) {
		return textResource(req.Params.URI, "binary file; use perekat_fs_read to inspect it"), nil
	}
	return textResource(req.Params.URI, string(chunk.Data)), nil
}

func (s *Server) resourceClipboard(ctx context.Context, req *sdk.ReadResourceRequest) (*sdk.ReadResourceResult, error) {
	device, what, _, err := splitDeviceURI(req.Params.URI)
	if err != nil || what != "clipboard" {
		return nil, fmt.Errorf("bad resource %q: want perekat://device/{id}/clipboard", req.Params.URI)
	}
	if err := s.authorize(ctx, "clipboard_history", agentpolicy.ActionRead, device, ""); err != nil {
		return nil, err
	}
	clips, err := s.daemon.Clips(ctx, defaultClipsLimit)
	if err != nil {
		return nil, err
	}
	return jsonResource(req.Params.URI, safeClips(clips))
}

func (s *Server) resourceTaskLogs(ctx context.Context, req *sdk.ReadResourceRequest) (*sdk.ReadResourceResult, error) {
	const prefix = "perekat://tasks/"
	id := strings.TrimSuffix(strings.TrimPrefix(req.Params.URI, prefix), "/logs")
	if !strings.HasPrefix(req.Params.URI, prefix) || id == "" || strings.Contains(id, "/") {
		return nil, fmt.Errorf("bad resource %q: want perekat://tasks/{id}/logs", req.Params.URI)
	}
	if err := s.authorize(ctx, "compute_logs", agentpolicy.ActionRead, "", ""); err != nil {
		return nil, err
	}
	data, more, err := s.daemon.ComputeLogs(ctx, "", id, 0, maxLogBytes)
	if err != nil {
		return nil, err
	}
	text := string(data)
	if more {
		text += "\n[more output is available]"
	}
	return textResource(req.Params.URI, text), nil
}

// resourceBudget bounds how much one session may pull through the file
// resource. It is safe for concurrent use.
type resourceBudget struct {
	reads  int
	bytes  int64
	window time.Duration

	mu      sync.Mutex
	buckets map[string]*budgetBucket
}

type budgetBucket struct {
	reads int
	bytes int64
	start time.Time
}

func newResourceBudget(reads int, bytes int64, window time.Duration) *resourceBudget {
	return &resourceBudget{reads: reads, bytes: bytes, window: window, buckets: map[string]*budgetBucket{}}
}

// allow counts one file read for key, or returns an error when the session has
// spent its window. The bytes are charged after the read, by charge.
func (b *resourceBudget) allow(key string) error {
	if b == nil {
		return nil
	}
	now := time.Now()
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.bucket(key, now)
	if e.reads >= b.reads || e.bytes >= b.bytes {
		return b.spent()
	}
	e.reads++
	return nil
}

// charge adds the bytes actually read for key.
func (b *resourceBudget) charge(key string, n int64) error {
	if b == nil {
		return nil
	}
	now := time.Now()
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.bucket(key, now)
	if e.bytes+n > b.bytes {
		return b.spent()
	}
	e.bytes += n
	return nil
}

// bucket returns the window of key, starting a new one when it expired. The
// caller holds b.mu.
func (b *resourceBudget) bucket(key string, now time.Time) *budgetBucket {
	e := b.buckets[key]
	if e == nil || now.Sub(e.start) >= b.window {
		e = &budgetBucket{start: now}
		b.buckets[key] = e
	}
	return e
}

func (b *resourceBudget) spent() error {
	return fmt.Errorf("the file resource budget of this session is spent (%d reads or %d bytes per %s); "+
		"use perekat_fs_list and perekat_fs_read instead of walking files as resources",
		b.reads, b.bytes, b.window)
}
