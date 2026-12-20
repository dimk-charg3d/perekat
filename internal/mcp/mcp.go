// Package mcp serves Perekat's devices as tools for MCP clients over stdio or
// Streamable HTTP.
//
// The server does not start a daemon: it talks to the running one through the
// local API and reports "daemon is not running" as a tool error. Standard
// output carries only MCP messages; everything else goes to standard error.
package mcp

import (
	"context"
	"fmt"
	"strings"
	"time"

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
	Audit(ctx context.Context, offset, limit int) ([]agentpolicy.AuditEntry, error)
	Authorize(ctx context.Context, req agentpolicy.Request) (agentpolicy.Result, error)
}

// Options configures the MCP server.
type Options struct {
	// Instructions are shown to a client after initialization. Empty uses a
	// short text about Perekat.
	Instructions string
	// KeepAlive pings the client at this interval and closes the session
	// after failed pings. Zero leaves it off, which keeps stdio clients that
	// do not answer pings working as before.
	KeepAlive time.Duration
}

// Server is the MCP server that exposes the tools, resources and prompts.
type Server struct {
	daemon Daemon
	sdk    *sdk.Server
	files  *resourceBudget
}

const defaultInstructions = "Perekat connects this computer with phones, tablets and other computers. " +
	"List devices first, read the UI tree before a gesture, and remember that every action goes through the owner's permission broker."

// New builds the MCP server for a daemon.
func New(daemon Daemon) *Server {
	return NewWithOptions(daemon, Options{})
}

// NewWithOptions builds the MCP server with explicit options.
func NewWithOptions(daemon Daemon, opts Options) *Server {
	instructions := opts.Instructions
	if instructions == "" {
		instructions = defaultInstructions
	}
	s := &Server{
		daemon: daemon,
		sdk: sdk.NewServer(&sdk.Implementation{Name: "perekat", Version: version.Version}, &sdk.ServerOptions{
			Instructions: instructions,
			KeepAlive:    opts.KeepAlive,
		}),
		files: newResourceBudget(fileReadsPerWindow, fileBytesPerWindow, fileBudgetWindow),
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
	return s.authorizeFor(ctx, nil, tool, action, device, path)
}

// authorizeFor is authorize with the calling request, so the broker sees which
// agent asked and the refusal can tell the agent what to do next.
func (s *Server) authorizeFor(ctx context.Context, req *sdk.CallToolRequest, tool string, action agentpolicy.Action, device, path string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("cancelled before %s: %w", tool, err)
	}
	ar := agentpolicy.Request{
		Tool: tool, Action: action, DeviceID: s.policyDevice(ctx, device), Path: path,
		Summary: requestSummary(tool, action, device, path),
	}
	if tag := clientTag(req); tag != "" {
		ar.Client = tag
	}
	res, err := s.daemon.Authorize(ctx, ar)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fmt.Errorf("cancelled while asking permission for %s: %w", tool, ctxErr)
		}
		return fmt.Errorf("the permission broker could not decide %s: %w", tool, err)
	}
	if res.Decision != agentpolicy.Allow {
		return deniedError(tool, action, device, path, res)
	}
	return nil
}

// requestSummary is the human-readable line of the approval card. It holds
// names and paths only, never file contents, clipboard text or arguments.
func requestSummary(tool string, action agentpolicy.Action, device, path string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s (%s)", tool, action)
	if device != "" {
		fmt.Fprintf(&b, " on %s", device)
	}
	if path != "" {
		fmt.Fprintf(&b, " at %s", path)
	}
	return b.String()
}

// deniedError explains a refusal and the way out, instead of a bare "not
// authorized". Nothing was changed by a refused request.
func deniedError(tool string, action agentpolicy.Action, device, path string, res agentpolicy.Result) error {
	where := ""
	if device != "" {
		where += " on " + device
	}
	if path != "" {
		where += " at " + path
	}
	switch {
	case res.Approval != nil && res.Approval.Decision == agentpolicy.Deny:
		return fmt.Errorf("permission denied for %s%s: the owner declined approval %s. Nothing was changed. "+
			"Ask the owner to approve this request in Perekat, or retry with a narrower path or a read-only tool",
			tool, where, res.Approval.ID)
	case res.Approval != nil:
		return fmt.Errorf("permission not granted for %s%s: the approval %s is %s. Nothing was changed. "+
			"Ask the owner to decide it in Perekat, then retry",
			tool, where, res.Approval.ID, res.Approval.Decision)
	default:
		return fmt.Errorf("the access profile does not allow %s (%s)%s. Nothing was changed. "+
			"Ask the owner to raise the agent profile (read-only, workspace, interactive) in Perekat, "+
			"check that the path is inside the allowed roots, or use a read-only tool",
			tool, action, where)
	}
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
