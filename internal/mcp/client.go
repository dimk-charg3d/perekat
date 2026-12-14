package mcp

import (
	"context"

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
		out = append(out, Device{
			ID: d.ID, Name: d.Name, Type: d.Type,
			Connected: d.Connected, Paired: d.Paired, Relayed: d.Relayed, Battery: battery,
		})
	}
	return out, nil
}

func (c *Client) List(_ context.Context, device, path string) (Listing, error) {
	res, err := c.api.FS(device, core.FSRequest{Op: "list", Path: path})
	if err != nil {
		return Listing{}, err
	}
	return Listing{Path: res.Path, Parent: res.Parent, Entries: entries(res.Entries), Truncated: res.Truncated}, nil
}

func (c *Client) Read(_ context.Context, device, path string, maxBytes int64) (Chunk, error) {
	data, truncated, err := c.api.ReadFile(device, path, maxBytes)
	if err != nil {
		return Chunk{}, err
	}
	return Chunk{Data: data, Truncated: truncated}, nil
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

func entries(list []core.FSEntry) []Entry {
	out := make([]Entry, 0, len(list))
	for _, e := range list {
		out = append(out, Entry{Name: e.Name, Path: e.Path, Dir: e.Dir, Size: e.Size})
	}
	return out
}
