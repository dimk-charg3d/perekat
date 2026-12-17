// Package mcp serves Perekat's devices as tools for MCP clients over stdio or
// Streamable HTTP.
//
// The server does not start a daemon: it talks to the running one through the
// local API and reports "daemon is not running" as a tool error. Standard
// output carries only MCP messages; everything else goes to standard error.
package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/charg3d/perekat/internal/agentpolicy"
	"github.com/charg3d/perekat/internal/compute"
	"github.com/charg3d/perekat/internal/ipc"
	"github.com/charg3d/perekat/internal/version"
)

// Limits on what one tool answer may carry into a model's context.
const (
	defaultReadBytes     = 512 << 10
	maxReadBytes         = 1 << 20
	defaultSearchLimit   = 50
	maxSearchLimit       = 500
	defaultListLimit     = 200
	maxListLimit         = 2000
	defaultClipsLimit    = 20
	maxClipsLimit        = 100
	defaultLogBytes      = 64 << 10
	maxLogBytes          = 1 << 20
	defaultCaptureWidth  = 1600
	defaultCaptureHeight = 1080
	maxCaptureBytes      = 4 << 20
)

// Device is one device of the user's Perekat network.
type Device struct {
	ID        string    `json:"id" jsonschema:"the device id"`
	Name      string    `json:"name" jsonschema:"the device name"`
	Type      string    `json:"type" jsonschema:"desktop, phone, tablet and so on"`
	Connected bool      `json:"connected" jsonschema:"whether the device is reachable now"`
	Paired    bool      `json:"paired" jsonschema:"whether it is paired with this one"`
	Relayed   bool      `json:"relayed,omitempty" jsonschema:"reached through the relay server"`
	Battery   int       `json:"battery,omitempty" jsonschema:"battery percentage, 0 when unknown"`
	Commands  []Command `json:"commands,omitempty" jsonschema:"commands the device offers"`
}

// Command is one named command a device offers.
type Command struct {
	Name    string `json:"name" jsonschema:"the command name"`
	Command string `json:"command" jsonschema:"the command line"`
}

// Entry is one file or folder.
type Entry struct {
	Name string `json:"name" jsonschema:"the file name"`
	Path string `json:"path" jsonschema:"the full path"`
	Dir  bool   `json:"dir" jsonschema:"whether it is a folder"`
	Size int64  `json:"size,omitempty" jsonschema:"size in bytes"`
}

// Listing is the answer to a folder listing.
type Listing struct {
	Path      string  `json:"path" jsonschema:"the folder that was listed"`
	Parent    string  `json:"parent,omitempty" jsonschema:"the folder above it"`
	Entries   []Entry `json:"entries" jsonschema:"the entries"`
	Truncated bool    `json:"truncated,omitempty" jsonschema:"whether the folder has more entries than shown"`
}

// Chunk is a bounded read of a file.
type Chunk struct {
	Data      []byte `json:"data" jsonschema:"the requested bytes"`
	Truncated bool   `json:"truncated" jsonschema:"whether more bytes are left"`
}

// Clip is one clipboard history entry.
type Clip struct {
	Text string `json:"text" jsonschema:"the copied text"`
	From string `json:"from,omitempty" jsonschema:"the device it was copied on"`
	Time int64  `json:"time,omitempty" jsonschema:"when it was copied, unix milliseconds"`
}

// Daemon is the part of the local Perekat API the tools use. *Client
// implements it.
type Daemon interface {
	Devices(ctx context.Context) ([]Device, error)
	List(ctx context.Context, device, path string, offset, limit int) (Listing, error)
	Read(ctx context.Context, device, path string, offset, maxBytes int64) (Chunk, error)
	Write(ctx context.Context, device, path string, data []byte, appendTo bool) error
	Mkdir(ctx context.Context, device, path string) error
	Move(ctx context.Context, device, from, to string) error
	Search(ctx context.Context, device, path, query string, limit int) ([]Entry, error)
	Transfer(ctx context.Context, src string, paths []string, dst, dir string, move bool) error
	Clips(ctx context.Context, limit int) ([]Clip, error)
	SetClip(ctx context.Context, text string) error
	Notify(ctx context.Context, device, title, body string) error
	Open(ctx context.Context, device, path string) error
	Screen(ctx context.Context, device string, maxWidth int, maxBytes int64) ([]byte, error)
	Commands(ctx context.Context, device string) ([]Command, error)
	Run(ctx context.Context, device, command string) error
	ComputeRecipes(ctx context.Context, device string) ([]compute.Info, error)
	ComputeSubmit(ctx context.Context, device string, req compute.SubmitRequest) (compute.Task, error)
	ComputeStatus(ctx context.Context, device, id string) (compute.Task, error)
	ComputeLogs(ctx context.Context, device, id string, offset int64, limit int) ([]byte, bool, error)
	ComputeCancel(ctx context.Context, device, id string) error
	Gesture(ctx context.Context, g ipc.DeviceGesture) error
	UITree(ctx context.Context, device string) (ipc.UITreeAnswer, error)
	Authorize(ctx context.Context, req agentpolicy.Request) (agentpolicy.Result, error)
}

// Server is the MCP server that exposes the tools, resources and prompts.
type Server struct {
	daemon Daemon
	sdk    *sdk.Server
}

// New builds the MCP server for a daemon.
func New(daemon Daemon) *Server {
	s := &Server{
		daemon: daemon,
		sdk:    sdk.NewServer(&sdk.Implementation{Name: "perekat", Version: version.Version}, nil),
	}
	s.addTools()
	s.addResources()
	s.addPrompts()
	return s
}

// Run serves over standard input and output until the client disconnects.
func (s *Server) Run(ctx context.Context) error {
	return s.sdk.Run(ctx, &sdk.StdioTransport{})
}

// authorize asks the permission broker. It is the only gate: tool annotations
// are hints a client may ignore.
func (s *Server) authorize(ctx context.Context, tool string, action agentpolicy.Action, device, path string) error {
	res, err := s.daemon.Authorize(ctx, agentpolicy.Request{
		Tool: tool, Action: action, DeviceID: s.policyDevice(ctx, device), Path: path,
	})
	if err != nil {
		return fmt.Errorf("not authorized: %w", err)
	}
	if res.Decision != agentpolicy.Allow {
		if res.Approval != nil {
			return fmt.Errorf("not authorized: decision %s for approval %s", res.Approval.Decision, res.Approval.ID)
		}
		return errors.New("not authorized")
	}
	return nil
}

// policyDevice is what the broker checks for a tool's device argument: this
// device is no device at all (the broker is its own), and a unique device name
// becomes its id. An unknown or ambiguous name is left as it is, so the
// broker denies it.
func (s *Server) policyDevice(ctx context.Context, device string) string {
	if device == "" || device == "self" {
		return ""
	}
	// An adb device is a tablet wired to this machine: the policy check is
	// local, and the serial is not a paired Perekat device.
	if strings.HasPrefix(device, "adb:") {
		return ""
	}
	devices, err := s.daemon.Devices(ctx)
	if err != nil {
		return device
	}
	match := ""
	count := 0
	for _, d := range devices {
		if d.ID == device {
			return device
		}
		if strings.EqualFold(d.Name, device) {
			count++
			match = d.ID
		}
	}
	if count == 1 {
		return match
	}
	return device
}

// readOnly and writeTool are the annotations of the tools.
func readOnly() *sdk.ToolAnnotations {
	return &sdk.ToolAnnotations{ReadOnlyHint: true}
}

func writeTool(destructive bool) *sdk.ToolAnnotations {
	return &sdk.ToolAnnotations{DestructiveHint: &destructive}
}

// clamp bounds an integer argument.
func clamp(v, def, max int) int {
	if v <= 0 {
		return def
	}
	if v > max {
		return max
	}
	return v
}

// clamp64 bounds a byte-count argument.
func clamp64(v, def, max int64) int64 {
	if v <= 0 {
		return def
	}
	if v > max {
		return max
	}
	return v
}
