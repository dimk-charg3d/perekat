package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/charg3d/perekat/internal/agentpolicy"
)

// addResources registers the device, file, clipboard and task resources.
func (s *Server) addResources() {
	s.sdk.AddResource(&sdk.Resource{
		URI: "perekat://devices", Name: "devices", MIMEType: "application/json",
		Description: "The devices of this Perekat network.",
	}, s.resourceDevices)

	s.sdk.AddResourceTemplate(&sdk.ResourceTemplate{
		URITemplate: "perekat://device/{id}/fs/{+path}", Name: "device-file", MIMEType: "text/plain",
		Description: "A file on a device.",
	}, s.resourceFile)

	s.sdk.AddResourceTemplate(&sdk.ResourceTemplate{
		URITemplate: "perekat://device/{id}/clipboard", Name: "device-clipboard", MIMEType: "application/json",
		Description: "The clipboard history of a device.",
	}, s.resourceClipboard)

	s.sdk.AddResourceTemplate(&sdk.ResourceTemplate{
		URITemplate: "perekat://tasks/{id}/logs", Name: "task-logs", MIMEType: "text/plain",
		Description: "The output of a compute task.",
	}, s.resourceTaskLogs)
}

func textResource(uri, text string) *sdk.ReadResourceResult {
	return &sdk.ReadResourceResult{Contents: []*sdk.ResourceContents{{URI: uri, MIMEType: "text/plain", Text: text}}}
}

func (s *Server) resourceDevices(ctx context.Context, req *sdk.ReadResourceRequest) (*sdk.ReadResourceResult, error) {
	if err := s.authorize(ctx, "devices_list", agentpolicy.ActionRead, "", ""); err != nil {
		return nil, err
	}
	devices, err := s.daemon.Devices(ctx)
	if err != nil {
		return nil, err
	}
	data, err := json.MarshalIndent(devices, "", "  ")
	if err != nil {
		return nil, err
	}
	return &sdk.ReadResourceResult{Contents: []*sdk.ResourceContents{{
		URI: req.Params.URI, MIMEType: "application/json", Text: string(data),
	}}}, nil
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

func (s *Server) resourceFile(ctx context.Context, req *sdk.ReadResourceRequest) (*sdk.ReadResourceResult, error) {
	device, what, path, err := splitDeviceURI(req.Params.URI)
	if err != nil || what != "fs" || path == "" {
		return nil, fmt.Errorf("bad resource %q: want perekat://device/{id}/fs/{path}", req.Params.URI)
	}
	if err := s.authorize(ctx, "fs_read", agentpolicy.ActionRead, device, path); err != nil {
		return nil, err
	}
	chunk, err := s.daemon.Read(ctx, device, path, 0, maxReadBytes)
	if err != nil {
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
	data, err := json.MarshalIndent(safeClips(clips), "", "  ")
	if err != nil {
		return nil, err
	}
	return &sdk.ReadResourceResult{Contents: []*sdk.ResourceContents{{
		URI: req.Params.URI, MIMEType: "application/json", Text: string(data),
	}}}, nil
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
