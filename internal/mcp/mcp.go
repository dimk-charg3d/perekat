// Package mcp serves Perekat's devices as tools for MCP clients over stdio.
//
// The server does not start a daemon: it talks to the running one through the
// local API and reports "daemon is not running" as a tool error. Standard
// output carries only MCP messages; everything else goes to standard error.
package mcp

import (
	"context"
	"unicode/utf8"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/charg3d/perekat/internal/version"
)

// Limits on what one tool answer may carry into a model's context.
const (
	defaultReadBytes   = 512 << 10
	maxReadBytes       = 1 << 20
	defaultSearchLimit = 50
	maxSearchLimit     = 500
	defaultClipsLimit  = 20
	maxClipsLimit      = 100
)

// Device is one device of the user's Perekat network.
type Device struct {
	ID        string `json:"id" jsonschema:"the device id"`
	Name      string `json:"name" jsonschema:"the device name"`
	Type      string `json:"type" jsonschema:"desktop, phone, tablet and so on"`
	Connected bool   `json:"connected" jsonschema:"whether the device is reachable now"`
	Paired    bool   `json:"paired" jsonschema:"whether it is paired with this one"`
	Relayed   bool   `json:"relayed,omitempty" jsonschema:"reached through the relay server"`
	Battery   int    `json:"battery,omitempty" jsonschema:"battery percentage, 0 when unknown"`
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
	Data      []byte `json:"data" jsonschema:"the first bytes of the file"`
	Truncated bool   `json:"truncated" jsonschema:"whether the file is longer than data"`
}

// Clip is one clipboard history entry.
type Clip struct {
	Text string `json:"text" jsonschema:"the copied text"`
	From string `json:"from,omitempty" jsonschema:"the device it was copied on"`
	Time int64  `json:"time,omitempty" jsonschema:"when it was copied, unix milliseconds"`
}

// Daemon is the part of the local Perekat API the tools use.
type Daemon interface {
	Devices(ctx context.Context) ([]Device, error)
	List(ctx context.Context, device, path string) (Listing, error)
	Read(ctx context.Context, device, path string, maxBytes int64) (Chunk, error)
	Search(ctx context.Context, device, path, query string, limit int) ([]Entry, error)
	Clips(ctx context.Context, limit int) ([]Clip, error)
}

// Server is the MCP server that exposes the tools.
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
	readOnly := &sdk.ToolAnnotations{ReadOnlyHint: true}
	sdk.AddTool(s.sdk, &sdk.Tool{Name: "perekat_devices_list", Description: "List the devices of this Perekat network.", Annotations: readOnly}, s.devicesList)
	sdk.AddTool(s.sdk, &sdk.Tool{Name: "perekat_fs_list", Description: "List a folder on a device.", Annotations: readOnly}, s.fsList)
	sdk.AddTool(s.sdk, &sdk.Tool{Name: "perekat_fs_read", Description: "Read a bounded part of a file on a device.", Annotations: readOnly}, s.fsRead)
	sdk.AddTool(s.sdk, &sdk.Tool{Name: "perekat_fs_search", Description: "Search for file names in a folder on a device.", Annotations: readOnly}, s.fsSearch)
	sdk.AddTool(s.sdk, &sdk.Tool{Name: "perekat_clipboard_history", Description: "Show the recent clipboard history of this device.", Annotations: readOnly}, s.clipboardHistory)
	return s
}

// Run serves over standard input and output until the client disconnects.
func (s *Server) Run(ctx context.Context) error {
	return s.sdk.Run(ctx, &sdk.StdioTransport{})
}

type noInput struct{}

type devicesOut struct {
	Devices []Device `json:"devices" jsonschema:"the devices of the network"`
}

func (s *Server) devicesList(ctx context.Context, _ *sdk.CallToolRequest, _ noInput) (*sdk.CallToolResult, devicesOut, error) {
	devices, err := s.daemon.Devices(ctx)
	if err != nil {
		return nil, devicesOut{}, err
	}
	if devices == nil {
		devices = []Device{}
	}
	return nil, devicesOut{Devices: devices}, nil
}

type listIn struct {
	Device string `json:"device" jsonschema:"the device id or name"`
	Path   string `json:"path" jsonschema:"the absolute path of the folder"`
}

func (s *Server) fsList(ctx context.Context, _ *sdk.CallToolRequest, in listIn) (*sdk.CallToolResult, Listing, error) {
	listing, err := s.daemon.List(ctx, in.Device, in.Path)
	if err != nil {
		return nil, Listing{}, err
	}
	if listing.Entries == nil {
		listing.Entries = []Entry{}
	}
	return nil, listing, nil
}

type readIn struct {
	Device   string `json:"device" jsonschema:"the device id or name"`
	Path     string `json:"path" jsonschema:"the absolute path of the file"`
	MaxBytes int64  `json:"maxBytes,omitempty" jsonschema:"how many bytes to return; default 512 KiB, at most 1 MiB"`
}

type readOut struct {
	Device    string `json:"device"`
	Path      string `json:"path"`
	Bytes     int    `json:"bytes" jsonschema:"how many bytes were returned"`
	Truncated bool   `json:"truncated" jsonschema:"whether the file is longer than returned"`
	Text      string `json:"text,omitempty" jsonschema:"the file content when it is text"`
	Note      string `json:"note,omitempty" jsonschema:"why the content is not shown"`
}

func (s *Server) fsRead(ctx context.Context, _ *sdk.CallToolRequest, in readIn) (*sdk.CallToolResult, readOut, error) {
	maxBytes := in.MaxBytes
	if maxBytes <= 0 {
		maxBytes = defaultReadBytes
	}
	if maxBytes > maxReadBytes {
		maxBytes = maxReadBytes
	}
	chunk, err := s.daemon.Read(ctx, in.Device, in.Path, maxBytes)
	if err != nil {
		return nil, readOut{}, err
	}
	out := readOut{Device: in.Device, Path: in.Path, Bytes: len(chunk.Data), Truncated: chunk.Truncated}
	// A binary file is not poured into the model's context.
	if utf8.Valid(chunk.Data) && !containsNUL(chunk.Data) {
		out.Text = string(chunk.Data)
	} else {
		out.Note = "binary file; the content is not shown"
	}
	return nil, out, nil
}

func containsNUL(data []byte) bool {
	for _, b := range data {
		if b == 0 {
			return true
		}
	}
	return false
}

type searchIn struct {
	Device string `json:"device" jsonschema:"the device id or name"`
	Path   string `json:"path" jsonschema:"the absolute path of the folder to search in"`
	Query  string `json:"query" jsonschema:"part of a file name"`
	Limit  int    `json:"limit,omitempty" jsonschema:"how many results to return; default 50, at most 500"`
}

type searchOut struct {
	Entries []Entry `json:"entries" jsonschema:"the files whose name matches"`
}

func (s *Server) fsSearch(ctx context.Context, _ *sdk.CallToolRequest, in searchIn) (*sdk.CallToolResult, searchOut, error) {
	limit := in.Limit
	if limit <= 0 {
		limit = defaultSearchLimit
	}
	if limit > maxSearchLimit {
		limit = maxSearchLimit
	}
	entries, err := s.daemon.Search(ctx, in.Device, in.Path, in.Query, limit)
	if err != nil {
		return nil, searchOut{}, err
	}
	if entries == nil {
		entries = []Entry{}
	}
	return nil, searchOut{Entries: entries}, nil
}

type clipsIn struct {
	Limit int `json:"limit,omitempty" jsonschema:"how many entries to return; default 20, at most 100"`
}

type clipsOut struct {
	Clips []Clip `json:"clips" jsonschema:"the recent clipboard entries, newest first"`
}

func (s *Server) clipboardHistory(ctx context.Context, _ *sdk.CallToolRequest, in clipsIn) (*sdk.CallToolResult, clipsOut, error) {
	limit := in.Limit
	if limit <= 0 {
		limit = defaultClipsLimit
	}
	if limit > maxClipsLimit {
		limit = maxClipsLimit
	}
	clips, err := s.daemon.Clips(ctx, limit)
	if err != nil {
		return nil, clipsOut{}, err
	}
	if clips == nil {
		clips = []Clip{}
	}
	return nil, clipsOut{Clips: clips}, nil
}
