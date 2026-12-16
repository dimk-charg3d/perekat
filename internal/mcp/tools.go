package mcp

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"unicode/utf8"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/charg3d/perekat/internal/agentpolicy"
	"github.com/charg3d/perekat/internal/compute"
)

// addTools registers every tool of the server.
func (s *Server) addTools() {
	ro := readOnly()

	sdk.AddTool(s.sdk, &sdk.Tool{Name: "perekat_devices_list", Description: "List the devices of this Perekat network.", Annotations: ro}, s.devicesList)
	sdk.AddTool(s.sdk, &sdk.Tool{Name: "perekat_device_info", Description: "Show one device of this Perekat network.", Annotations: ro}, s.deviceInfo)
	sdk.AddTool(s.sdk, &sdk.Tool{Name: "perekat_fs_list", Description: "List a folder on a device, with pagination.", Annotations: ro}, s.fsList)
	sdk.AddTool(s.sdk, &sdk.Tool{Name: "perekat_fs_read", Description: "Read a bounded part of a file on a device, from an offset.", Annotations: ro}, s.fsRead)
	sdk.AddTool(s.sdk, &sdk.Tool{Name: "perekat_fs_search", Description: "Search for file names in a folder on a device.", Annotations: ro}, s.fsSearch)
	sdk.AddTool(s.sdk, &sdk.Tool{Name: "perekat_fs_write", Description: "Write or append text to a file on a device.", Annotations: writeTool(true)}, s.fsWrite)
	sdk.AddTool(s.sdk, &sdk.Tool{Name: "perekat_fs_mkdir", Description: "Create a folder on a device.", Annotations: writeTool(false)}, s.fsMkdir)
	sdk.AddTool(s.sdk, &sdk.Tool{Name: "perekat_fs_move", Description: "Rename or move a file or folder on a device.", Annotations: writeTool(true)}, s.fsMove)
	sdk.AddTool(s.sdk, &sdk.Tool{Name: "perekat_fs_transfer", Description: "Copy or move files straight between two devices.", Annotations: writeTool(true)}, s.fsTransfer)
	sdk.AddTool(s.sdk, &sdk.Tool{Name: "perekat_clipboard_history", Description: "Show the recent clipboard history of this device.", Annotations: ro}, s.clipboardHistory)
	sdk.AddTool(s.sdk, &sdk.Tool{Name: "perekat_clipboard_get", Description: "Read the newest clipboard entry, skipping sensitive ones.", Annotations: ro}, s.clipboardGet)
	sdk.AddTool(s.sdk, &sdk.Tool{Name: "perekat_clipboard_set", Description: "Put text on this device's clipboard.", Annotations: writeTool(true)}, s.clipboardSet)
	sdk.AddTool(s.sdk, &sdk.Tool{Name: "perekat_notify_send", Description: "Show a notification here, or on a device.", Annotations: writeTool(false)}, s.notifySend)
	sdk.AddTool(s.sdk, &sdk.Tool{Name: "perekat_ui_open", Description: "Open a file or folder on a device in its viewer.", Annotations: writeTool(false)}, s.uiOpen)
	sdk.AddTool(s.sdk, &sdk.Tool{Name: "perekat_screen_capture", Description: "Capture this device's screen as a bounded PNG.", Annotations: writeTool(false)}, s.screenCapture)
	sdk.AddTool(s.sdk, &sdk.Tool{Name: "perekat_command_list", Description: "List the commands a device offers.", Annotations: ro}, s.commandList)
	sdk.AddTool(s.sdk, &sdk.Tool{Name: "perekat_command_run", Description: "Run one of the commands a device offers.", Annotations: writeTool(true)}, s.commandRun)
	sdk.AddTool(s.sdk, &sdk.Tool{Name: "perekat_compute_recipes", Description: "List the compute recipes this device accepts.", Annotations: ro}, s.computeRecipes)
	sdk.AddTool(s.sdk, &sdk.Tool{Name: "perekat_compute_submit", Description: "Start a compute recipe on this device.", Annotations: writeTool(false)}, s.computeSubmit)
	sdk.AddTool(s.sdk, &sdk.Tool{Name: "perekat_compute_status", Description: "Show the state of a compute task.", Annotations: ro}, s.computeStatus)
	sdk.AddTool(s.sdk, &sdk.Tool{Name: "perekat_compute_logs", Description: "Read the output of a compute task from an offset.", Annotations: ro}, s.computeLogs)
	sdk.AddTool(s.sdk, &sdk.Tool{Name: "perekat_compute_cancel", Description: "Stop a compute task.", Annotations: writeTool(true)}, s.computeCancel)
}

// --- devices ---------------------------------------------------------------

type noInput struct{}

type devicesOut struct {
	Devices []Device `json:"devices" jsonschema:"the devices of the network"`
}

func (s *Server) devicesList(ctx context.Context, _ *sdk.CallToolRequest, _ noInput) (*sdk.CallToolResult, devicesOut, error) {
	if err := s.authorize(ctx, "devices_list", agentpolicy.ActionRead, "", ""); err != nil {
		return nil, devicesOut{}, err
	}
	devices, err := s.daemon.Devices(ctx)
	if err != nil {
		return nil, devicesOut{}, err
	}
	if devices == nil {
		devices = []Device{}
	}
	return nil, devicesOut{Devices: devices}, nil
}

type deviceIn struct {
	Device string `json:"device" jsonschema:"the device id or name"`
}

func (s *Server) deviceInfo(ctx context.Context, _ *sdk.CallToolRequest, in deviceIn) (*sdk.CallToolResult, Device, error) {
	if err := s.authorize(ctx, "device_info", agentpolicy.ActionRead, in.Device, ""); err != nil {
		return nil, Device{}, err
	}
	devices, err := s.daemon.Devices(ctx)
	if err != nil {
		return nil, Device{}, err
	}
	for _, d := range devices {
		if d.ID == in.Device || strings.EqualFold(d.Name, in.Device) {
			return nil, d, nil
		}
	}
	return nil, Device{}, fmt.Errorf("no device named %q", in.Device)
}

// --- files -----------------------------------------------------------------

type listIn struct {
	Device string `json:"device" jsonschema:"the device id or name"`
	Path   string `json:"path" jsonschema:"the absolute path of the folder"`
	Offset int    `json:"offset,omitempty" jsonschema:"how many entries to skip; default 0"`
	Limit  int    `json:"limit,omitempty" jsonschema:"how many entries to return; default 200, at most 2000"`
}

func (s *Server) fsList(ctx context.Context, _ *sdk.CallToolRequest, in listIn) (*sdk.CallToolResult, Listing, error) {
	if err := s.authorize(ctx, "fs_list", agentpolicy.ActionRead, in.Device, in.Path); err != nil {
		return nil, Listing{}, err
	}
	listing, err := s.daemon.List(ctx, in.Device, in.Path, in.Offset, clamp(in.Limit, defaultListLimit, maxListLimit))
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
	Offset   int64  `json:"offset,omitempty" jsonschema:"how many bytes to skip; default 0"`
	MaxBytes int64  `json:"maxBytes,omitempty" jsonschema:"how many bytes to return; default 512 KiB, at most 1 MiB"`
}

type readOut struct {
	Device     string `json:"device"`
	Path       string `json:"path"`
	Offset     int64  `json:"offset"`
	NextOffset int64  `json:"nextOffset" jsonschema:"where the next read starts"`
	Bytes      int    `json:"bytes" jsonschema:"how many bytes were returned"`
	Truncated  bool   `json:"truncated" jsonschema:"whether the file is longer than returned"`
	Text       string `json:"text,omitempty" jsonschema:"the file content when it is text"`
	Note       string `json:"note,omitempty" jsonschema:"why the content is not shown"`
}

func (s *Server) fsRead(ctx context.Context, _ *sdk.CallToolRequest, in readIn) (*sdk.CallToolResult, readOut, error) {
	if in.Offset < 0 {
		in.Offset = 0
	}
	if err := s.authorize(ctx, "fs_read", agentpolicy.ActionRead, in.Device, in.Path); err != nil {
		return nil, readOut{}, err
	}
	maxBytes := clamp64(in.MaxBytes, defaultReadBytes, maxReadBytes)
	chunk, err := s.daemon.Read(ctx, in.Device, in.Path, in.Offset, maxBytes)
	if err != nil {
		return nil, readOut{}, err
	}
	out := readOut{
		Device: in.Device, Path: in.Path, Offset: in.Offset,
		NextOffset: in.Offset + int64(len(chunk.Data)),
		Bytes:      len(chunk.Data), Truncated: chunk.Truncated,
	}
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
	if err := s.authorize(ctx, "fs_search", agentpolicy.ActionRead, in.Device, in.Path); err != nil {
		return nil, searchOut{}, err
	}
	entries, err := s.daemon.Search(ctx, in.Device, in.Path, in.Query, clamp(in.Limit, defaultSearchLimit, maxSearchLimit))
	if err != nil {
		return nil, searchOut{}, err
	}
	if entries == nil {
		entries = []Entry{}
	}
	return nil, searchOut{Entries: entries}, nil
}

type writeIn struct {
	Device   string `json:"device" jsonschema:"the device id or name"`
	Path     string `json:"path" jsonschema:"the absolute path of the file"`
	Text     string `json:"text" jsonschema:"the content to write"`
	Append   bool   `json:"append,omitempty" jsonschema:"append instead of replacing"`
	Encoding string `json:"encoding,omitempty" jsonschema:"utf8 (default) or base64"`
}

type writeOut struct {
	Path  string `json:"path"`
	Bytes int    `json:"bytes" jsonschema:"how many bytes were written"`
}

func (s *Server) fsWrite(ctx context.Context, _ *sdk.CallToolRequest, in writeIn) (*sdk.CallToolResult, writeOut, error) {
	data := []byte(in.Text)
	if in.Encoding == "base64" {
		decoded, err := base64.StdEncoding.DecodeString(in.Text)
		if err != nil {
			return nil, writeOut{}, fmt.Errorf("bad base64: %w", err)
		}
		data = decoded
	} else if in.Encoding != "" && in.Encoding != "utf8" {
		return nil, writeOut{}, fmt.Errorf("unknown encoding %q", in.Encoding)
	}
	if len(data) > maxReadBytes {
		return nil, writeOut{}, fmt.Errorf("content is longer than %d bytes", maxReadBytes)
	}
	if err := s.authorize(ctx, "fs_write", agentpolicy.ActionWrite, in.Device, in.Path); err != nil {
		return nil, writeOut{}, err
	}
	if err := s.daemon.Write(ctx, in.Device, in.Path, data, in.Append); err != nil {
		return nil, writeOut{}, err
	}
	return nil, writeOut{Path: in.Path, Bytes: len(data)}, nil
}

type mkdirIn struct {
	Device string `json:"device" jsonschema:"the device id or name"`
	Path   string `json:"path" jsonschema:"the absolute path of the new folder"`
}

type pathOut struct {
	Path string `json:"path"`
}

func (s *Server) fsMkdir(ctx context.Context, _ *sdk.CallToolRequest, in mkdirIn) (*sdk.CallToolResult, pathOut, error) {
	if err := s.authorize(ctx, "fs_mkdir", agentpolicy.ActionWrite, in.Device, in.Path); err != nil {
		return nil, pathOut{}, err
	}
	if err := s.daemon.Mkdir(ctx, in.Device, in.Path); err != nil {
		return nil, pathOut{}, err
	}
	return nil, pathOut{Path: in.Path}, nil
}

type moveIn struct {
	Device string `json:"device" jsonschema:"the device id or name"`
	From   string `json:"from" jsonschema:"the current absolute path"`
	To     string `json:"to" jsonschema:"the new absolute path or destination folder"`
}

func (s *Server) fsMove(ctx context.Context, _ *sdk.CallToolRequest, in moveIn) (*sdk.CallToolResult, pathOut, error) {
	if err := s.authorize(ctx, "fs_move", agentpolicy.ActionWrite, in.Device, in.From); err != nil {
		return nil, pathOut{}, err
	}
	if err := s.authorize(ctx, "fs_move", agentpolicy.ActionWrite, in.Device, in.To); err != nil {
		return nil, pathOut{}, err
	}
	if err := s.daemon.Move(ctx, in.Device, in.From, in.To); err != nil {
		return nil, pathOut{}, err
	}
	return nil, pathOut{Path: in.To}, nil
}

type transferIn struct {
	From  string   `json:"from" jsonschema:"the device the files are on"`
	Paths []string `json:"paths" jsonschema:"absolute paths of the files or folders"`
	To    string   `json:"to" jsonschema:"the device that receives them"`
	Dir   string   `json:"dir,omitempty" jsonschema:"the destination folder"`
	Move  bool     `json:"move,omitempty" jsonschema:"move instead of copying"`
}

type transferOut struct {
	From  string   `json:"from"`
	To    string   `json:"to"`
	Paths []string `json:"paths"`
	Move  bool     `json:"move"`
}

func (s *Server) fsTransfer(ctx context.Context, _ *sdk.CallToolRequest, in transferIn) (*sdk.CallToolResult, transferOut, error) {
	if len(in.Paths) == 0 {
		return nil, transferOut{}, fmt.Errorf("no paths to transfer")
	}
	for _, p := range in.Paths {
		if err := s.authorize(ctx, "fs_transfer", agentpolicy.ActionWrite, in.From, p); err != nil {
			return nil, transferOut{}, err
		}
	}
	if err := s.authorize(ctx, "fs_transfer", agentpolicy.ActionWrite, in.To, in.Dir); err != nil {
		return nil, transferOut{}, err
	}
	if err := s.daemon.Transfer(ctx, in.From, in.Paths, in.To, in.Dir, in.Move); err != nil {
		return nil, transferOut{}, err
	}
	return nil, transferOut{From: in.From, To: in.To, Paths: in.Paths, Move: in.Move}, nil
}

// --- clipboard, notifications, screen --------------------------------------

type clipsIn struct {
	Limit int `json:"limit,omitempty" jsonschema:"how many entries to return; default 20, at most 100"`
}

type clipsOut struct {
	Clips []Clip `json:"clips" jsonschema:"the recent clipboard entries, newest first"`
}

func (s *Server) clipboardHistory(ctx context.Context, _ *sdk.CallToolRequest, in clipsIn) (*sdk.CallToolResult, clipsOut, error) {
	if err := s.authorize(ctx, "clipboard_history", agentpolicy.ActionRead, "", ""); err != nil {
		return nil, clipsOut{}, err
	}
	clips, err := s.daemon.Clips(ctx, clamp(in.Limit, defaultClipsLimit, maxClipsLimit))
	if err != nil {
		return nil, clipsOut{}, err
	}
	if clips == nil {
		clips = []Clip{}
	}
	return nil, clipsOut{Clips: safeClips(clips)}, nil
}

type clipOut struct {
	Found bool `json:"found" jsonschema:"whether a non-sensitive entry exists"`
	Clip
}

func (s *Server) clipboardGet(ctx context.Context, _ *sdk.CallToolRequest, _ noInput) (*sdk.CallToolResult, clipOut, error) {
	if err := s.authorize(ctx, "clipboard_get", agentpolicy.ActionRead, "", ""); err != nil {
		return nil, clipOut{}, err
	}
	clips, err := s.daemon.Clips(ctx, maxClipsLimit)
	if err != nil {
		return nil, clipOut{}, err
	}
	for _, c := range clips {
		if !Sensitive(c.Text) {
			return nil, clipOut{Found: true, Clip: c}, nil
		}
	}
	return nil, clipOut{Found: false}, nil
}

type setClipIn struct {
	Text string `json:"text" jsonschema:"the text to put on the clipboard"`
}

func (s *Server) clipboardSet(ctx context.Context, _ *sdk.CallToolRequest, in setClipIn) (*sdk.CallToolResult, noInput, error) {
	if strings.TrimSpace(in.Text) == "" {
		return nil, noInput{}, fmt.Errorf("empty text")
	}
	if err := s.authorize(ctx, "clipboard_set", agentpolicy.ActionWrite, "", ""); err != nil {
		return nil, noInput{}, err
	}
	if err := s.daemon.SetClip(ctx, in.Text); err != nil {
		return nil, noInput{}, err
	}
	return nil, noInput{}, nil
}

type notifyIn struct {
	Device string `json:"device,omitempty" jsonschema:"the device to ping; empty shows the notification here"`
	Title  string `json:"title" jsonschema:"the notification title"`
	Body   string `json:"body,omitempty" jsonschema:"the notification body"`
}

func (s *Server) notifySend(ctx context.Context, _ *sdk.CallToolRequest, in notifyIn) (*sdk.CallToolResult, noInput, error) {
	if err := s.authorize(ctx, "notify_send", agentpolicy.ActionWrite, in.Device, ""); err != nil {
		return nil, noInput{}, err
	}
	if err := s.daemon.Notify(ctx, in.Device, in.Title, in.Body); err != nil {
		return nil, noInput{}, err
	}
	return nil, noInput{}, nil
}

type openIn struct {
	Device string `json:"device" jsonschema:"the device id or name"`
	Path   string `json:"path" jsonschema:"the absolute path to open"`
}

func (s *Server) uiOpen(ctx context.Context, _ *sdk.CallToolRequest, in openIn) (*sdk.CallToolResult, noInput, error) {
	if err := s.authorize(ctx, "ui_open", agentpolicy.ActionWrite, in.Device, in.Path); err != nil {
		return nil, noInput{}, err
	}
	if err := s.daemon.Open(ctx, in.Device, in.Path); err != nil {
		return nil, noInput{}, err
	}
	return nil, noInput{}, nil
}

type captureIn struct {
	Device    string `json:"device,omitempty" jsonschema:"the device to capture; only this device is supported"`
	MaxWidth  int    `json:"maxWidth,omitempty" jsonschema:"the widest image returned; default 1920"`
	MaxHeight int    `json:"maxHeight,omitempty" jsonschema:"the tallest image returned; default 1080"`
}

type captureOut struct {
	Device  string `json:"device"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Bytes   int    `json:"bytes"`
	Summary string `json:"summary"`
}

func (s *Server) screenCapture(ctx context.Context, _ *sdk.CallToolRequest, in captureIn) (*sdk.CallToolResult, captureOut, error) {
	if err := s.authorize(ctx, "screen_capture", agentpolicy.ActionExecute, in.Device, ""); err != nil {
		return nil, captureOut{}, err
	}
	raw, err := s.daemon.Screen(ctx, in.Device, 16<<20)
	if err != nil {
		return nil, captureOut{}, err
	}
	maxW := clamp(in.MaxWidth, defaultCaptureWidth, defaultCaptureWidth)
	maxH := clamp(in.MaxHeight, defaultCaptureHeight, defaultCaptureHeight)
	png, w, h, err := boundPNG(raw, maxW, maxH, maxCaptureBytes)
	if err != nil {
		return nil, captureOut{}, err
	}
	res := &sdk.CallToolResult{Content: []sdk.Content{
		&sdk.ImageContent{Data: png, MIMEType: "image/png"},
	}}
	return res, captureOut{
		Device: in.Device, Width: w, Height: h, Bytes: len(png),
		Summary: fmt.Sprintf("%dx%d PNG, %d bytes", w, h, len(png)),
	}, nil
}

// --- commands --------------------------------------------------------------

func (s *Server) commandList(ctx context.Context, _ *sdk.CallToolRequest, in deviceIn) (*sdk.CallToolResult, []Command, error) {
	if err := s.authorize(ctx, "command_list", agentpolicy.ActionRead, in.Device, ""); err != nil {
		return nil, nil, err
	}
	commands, err := s.daemon.Commands(ctx, in.Device)
	if err != nil {
		return nil, nil, err
	}
	if commands == nil {
		commands = []Command{}
	}
	return nil, commands, nil
}

type runIn struct {
	Device  string `json:"device" jsonschema:"the device id or name"`
	Command string `json:"command" jsonschema:"the name of a command the device offers"`
}

func (s *Server) commandRun(ctx context.Context, _ *sdk.CallToolRequest, in runIn) (*sdk.CallToolResult, noInput, error) {
	if err := s.authorize(ctx, "command_run", agentpolicy.ActionExecute, in.Device, ""); err != nil {
		return nil, noInput{}, err
	}
	if err := s.daemon.Run(ctx, in.Device, in.Command); err != nil {
		return nil, noInput{}, err
	}
	return nil, noInput{}, nil
}

// --- compute ---------------------------------------------------------------

func (s *Server) computeRecipes(ctx context.Context, _ *sdk.CallToolRequest, _ noInput) (*sdk.CallToolResult, []compute.Info, error) {
	if err := s.authorize(ctx, "compute_recipes", agentpolicy.ActionRead, "", ""); err != nil {
		return nil, nil, err
	}
	recipes, err := s.daemon.ComputeRecipes(ctx)
	if err != nil {
		return nil, nil, err
	}
	if recipes == nil {
		recipes = []compute.Info{}
	}
	return nil, recipes, nil
}

type submitIn struct {
	Recipe string            `json:"recipe" jsonschema:"the recipe name from perekat_compute_recipes"`
	Args   map[string]string `json:"args,omitempty" jsonschema:"the recipe inputs"`
}

func (s *Server) computeSubmit(ctx context.Context, _ *sdk.CallToolRequest, in submitIn) (*sdk.CallToolResult, compute.Task, error) {
	if err := s.authorize(ctx, "compute_submit", agentpolicy.ActionExecute, "", ""); err != nil {
		return nil, compute.Task{}, err
	}
	task, err := s.daemon.ComputeSubmit(ctx, compute.SubmitRequest{Recipe: in.Recipe, Args: in.Args})
	if err != nil {
		return nil, compute.Task{}, err
	}
	return nil, task, nil
}

type taskIn struct {
	ID string `json:"id" jsonschema:"the compute task id"`
}

func (s *Server) computeStatus(ctx context.Context, _ *sdk.CallToolRequest, in taskIn) (*sdk.CallToolResult, compute.Task, error) {
	if err := s.authorize(ctx, "compute_status", agentpolicy.ActionRead, "", ""); err != nil {
		return nil, compute.Task{}, err
	}
	task, err := s.daemon.ComputeStatus(ctx, in.ID)
	if err != nil {
		return nil, compute.Task{}, err
	}
	return nil, task, nil
}

type logsIn struct {
	ID       string `json:"id" jsonschema:"the compute task id"`
	Offset   int64  `json:"offset,omitempty" jsonschema:"how many bytes to skip; default 0"`
	MaxBytes int    `json:"maxBytes,omitempty" jsonschema:"how many bytes to return; default 64 KiB, at most 1 MiB"`
}

type logsOut struct {
	ID         string `json:"id"`
	Offset     int64  `json:"offset"`
	NextOffset int64  `json:"nextOffset"`
	Data       string `json:"data" jsonschema:"the output"`
	More       bool   `json:"more" jsonschema:"whether more output is left"`
}

func (s *Server) computeLogs(ctx context.Context, _ *sdk.CallToolRequest, in logsIn) (*sdk.CallToolResult, logsOut, error) {
	if in.Offset < 0 {
		in.Offset = 0
	}
	if err := s.authorize(ctx, "compute_logs", agentpolicy.ActionRead, "", ""); err != nil {
		return nil, logsOut{}, err
	}
	data, more, err := s.daemon.ComputeLogs(ctx, in.ID, in.Offset, clamp(in.MaxBytes, defaultLogBytes, maxLogBytes))
	if err != nil {
		return nil, logsOut{}, err
	}
	return nil, logsOut{ID: in.ID, Offset: in.Offset, NextOffset: in.Offset + int64(len(data)), Data: string(data), More: more}, nil
}

func (s *Server) computeCancel(ctx context.Context, _ *sdk.CallToolRequest, in taskIn) (*sdk.CallToolResult, noInput, error) {
	if err := s.authorize(ctx, "compute_cancel", agentpolicy.ActionExecute, "", ""); err != nil {
		return nil, noInput{}, err
	}
	if err := s.daemon.ComputeCancel(ctx, in.ID); err != nil {
		return nil, noInput{}, err
	}
	return nil, noInput{}, nil
}
