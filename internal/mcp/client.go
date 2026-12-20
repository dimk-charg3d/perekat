package mcp

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/charg3d/perekat/internal/agentpolicy"
	"github.com/charg3d/perekat/internal/compute"
	"github.com/charg3d/perekat/internal/core"
	"github.com/charg3d/perekat/internal/ipc"
)

// Client adapts the daemon's local API to the tools.
type Client struct {
	api *ipc.Client
}

// NewClient wraps a local API client.
func NewClient(api *ipc.Client) *Client {
	return &Client{api: api}
}

func (c *Client) Devices(context.Context) ([]Device, error) {
	list, err := c.api.Devices()
	if err != nil {
		return nil, err
	}
	out := make([]Device, 0, len(list))
	for _, d := range list {
		battery := 0
		if d.Battery != nil {
			battery = d.Battery.Charge
		}
		commands := make([]Command, 0, len(d.Commands))
		for _, cmd := range d.Commands {
			commands = append(commands, Command{Name: cmd.Name, Command: cmd.Command})
		}
		out = append(out, Device{
			ID: d.ID, Name: d.Name, Type: d.Type,
			Connected: d.Connected, Paired: d.Paired, Relayed: d.Relayed, Battery: battery,
			Commands: commands,
		})
	}
	return out, nil
}

func (c *Client) List(_ context.Context, device, path string, offset, limit int) (Listing, error) {
	res, err := c.api.FS(device, core.FSRequest{Op: "list", Path: path})
	if err != nil {
		return Listing{}, err
	}
	all := entries(res.Entries)
	if offset < 0 {
		offset = 0
	}
	if offset > len(all) {
		offset = len(all)
	}
	end := len(all)
	if limit > 0 && offset+limit < end {
		end = offset + limit
	}
	page := all[offset:end]
	return Listing{
		Path: res.Path, Parent: res.Parent, Entries: page,
		Truncated: res.Truncated || end < len(all),
	}, nil
}

func (c *Client) Read(ctx context.Context, device, path string, offset, maxBytes int64) (Chunk, error) {
	data, truncated, err := c.api.ReadFileAt(ctx, device, path, offset, maxBytes)
	if err != nil {
		return Chunk{}, err
	}
	return Chunk{Data: data, Truncated: truncated}, nil
}

func (c *Client) Write(_ context.Context, device, path string, data []byte, appendTo bool) error {
	var offset int64
	if appendTo {
		if res, err := c.api.FS(device, core.FSRequest{Op: "stat", Path: path}); err == nil && res.Entry != nil {
			offset = res.Entry.Size
		} else if _, err := c.api.FS(device, core.FSRequest{Op: "create", Path: path}); err != nil {
			return err
		}
	} else if _, err := c.api.FS(device, core.FSRequest{Op: "create", Path: path}); err != nil {
		return err
	}
	_, err := c.api.FS(device, core.FSRequest{Op: "write", Path: path, Offset: offset, Data: data})
	return err
}

func (c *Client) Mkdir(_ context.Context, device, path string) error {
	_, err := c.api.FS(device, core.FSRequest{Op: "mkdir", Path: path})
	return err
}

// Move renames or moves a file or folder: an existing folder is a
// destination to move into, anything else is a new name in the same folder.
func (c *Client) Move(_ context.Context, device, from, to string) error {
	if res, err := c.api.FS(device, core.FSRequest{Op: "stat", Path: to}); err == nil && res.Entry != nil && res.Entry.Dir {
		_, err := c.api.FS(device, core.FSRequest{Op: "move", Path: from, To: to})
		return err
	}
	if filepath.Dir(to) != filepath.Dir(from) {
		return fmt.Errorf("%q is not an existing folder", to)
	}
	name := filepath.Base(to)
	if name == "." || name == string(filepath.Separator) || name == "" {
		return fmt.Errorf("%q is not a file name", to)
	}
	_, err := c.api.FS(device, core.FSRequest{Op: "rename", Path: from, To: name})
	return err
}

func (c *Client) Search(_ context.Context, device, path, query string, limit int) ([]Entry, error) {
	res, err := c.api.FS(device, core.FSRequest{Op: "search", Path: path, To: query})
	if err != nil {
		return nil, err
	}
	found := entries(res.Entries)
	if len(found) > limit {
		found = found[:limit]
	}
	return found, nil
}

func (c *Client) Transfer(_ context.Context, src string, paths []string, dst, dir string, move bool) error {
	return c.api.FSPaste(ipc.Paste{Src: src, Paths: paths, Dst: dst, Dir: dir, Move: move})
}

func (c *Client) Clips(_ context.Context, limit int) ([]Clip, error) {
	list, err := c.api.Clips()
	if err != nil {
		return nil, err
	}
	if len(list) > limit {
		list = list[:limit]
	}
	out := make([]Clip, 0, len(list))
	for _, entry := range list {
		out = append(out, Clip{Text: entry.Text, From: entry.From, Time: entry.Time})
	}
	return out, nil
}

func (c *Client) SetClip(ctx context.Context, text string) error {
	return c.api.SetClip(ctx, text)
}

func (c *Client) Notify(ctx context.Context, device, title, body string) error {
	return c.api.Notify(ctx, device, title, body)
}

func (c *Client) Open(_ context.Context, device, path string) error {
	return c.api.FSOpen(device, path)
}

func (c *Client) Screen(ctx context.Context, device string, maxWidth int, maxBytes int64) ([]byte, error) {
	return c.api.Screen(ctx, device, maxWidth, maxBytes)
}

func (c *Client) Commands(_ context.Context, device string) ([]Command, error) {
	list, err := c.api.Devices()
	if err != nil {
		return nil, err
	}
	for _, d := range list {
		if d.ID != device && !strings.EqualFold(d.Name, device) {
			continue
		}
		out := make([]Command, 0, len(d.Commands))
		for _, cmd := range d.Commands {
			out = append(out, Command{Name: cmd.Name, Command: cmd.Command})
		}
		return out, nil
	}
	return nil, &unknownDevice{device}
}

func (c *Client) Run(_ context.Context, device, command string) error {
	return c.api.Run(device, command)
}

func (c *Client) ComputeRecipes(ctx context.Context, device string) ([]compute.Info, error) {
	return c.api.ComputeRecipes(ctx, device)
}

func (c *Client) ComputeSubmit(ctx context.Context, device string, req compute.SubmitRequest) (compute.Task, error) {
	return c.api.ComputeSubmit(ctx, device, req)
}

func (c *Client) ComputeStatus(ctx context.Context, device, id string) (compute.Task, error) {
	return c.api.ComputeStatus(ctx, device, id)
}

func (c *Client) ComputeLogs(ctx context.Context, device, id string, offset int64, limit int) ([]byte, bool, error) {
	return c.api.ComputeLogs(ctx, device, id, offset, limit)
}

func (c *Client) ComputeCancel(ctx context.Context, device, id string) error {
	return c.api.ComputeCancel(ctx, device, id)
}

func (c *Client) Gesture(ctx context.Context, g ipc.DeviceGesture) error {
	return c.api.Gesture(ctx, g)
}

func (c *Client) UITree(ctx context.Context, device string) (ipc.UITreeAnswer, error) {
	return c.api.UITree(ctx, device)
}

func (c *Client) Audit(ctx context.Context, offset, limit int) ([]agentpolicy.AuditEntry, error) {
	return c.api.AgentAudit(ctx, offset, limit)
}

func (c *Client) Authorize(ctx context.Context, req agentpolicy.Request) (agentpolicy.Result, error) {
	return c.api.AgentAuthorize(ctx, req)
}

func entries(list []core.FSEntry) []Entry {
	out := make([]Entry, 0, len(list))
	for _, e := range list {
		out = append(out, Entry{Name: e.Name, Path: e.Path, Dir: e.Dir, Size: e.Size})
	}
	return out
}

// unknownDevice is a device id or name that is not in the list.
type unknownDevice struct{ name string }

func (e *unknownDevice) Error() string { return "no device named " + e.name }
