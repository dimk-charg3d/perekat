package ipc

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"github.com/charg3d/perekat/internal/compute"
)

// ComputeRecipes lists the recipes this device accepts.
func (c *Client) ComputeRecipes(ctx context.Context) ([]compute.Info, error) {
	var out []compute.Info
	err := c.do(ctx, http.MethodGet, "/compute/recipes", nil, &out)
	return out, err
}

// ComputeSubmit starts a recipe.
func (c *Client) ComputeSubmit(ctx context.Context, req compute.SubmitRequest) (compute.Task, error) {
	var out compute.Task
	err := c.do(ctx, http.MethodPost, "/compute/submit", req, &out)
	return out, err
}

// ComputeTasks lists the tasks of this device.
func (c *Client) ComputeTasks(ctx context.Context) ([]compute.Task, error) {
	var out []compute.Task
	err := c.do(ctx, http.MethodGet, "/compute/tasks", nil, &out)
	return out, err
}

// ComputeStatus returns one task.
func (c *Client) ComputeStatus(ctx context.Context, id string) (compute.Task, error) {
	var out compute.Task
	err := c.do(ctx, http.MethodGet, "/compute/tasks/"+url.PathEscape(id), nil, &out)
	return out, err
}

// ComputeLogs reads a task's output from offset and reports whether more is
// left.
func (c *Client) ComputeLogs(ctx context.Context, id string, offset int64, limit int) ([]byte, bool, error) {
	q := url.Values{"offset": {strconv.FormatInt(offset, 10)}, "limit": {strconv.Itoa(limit)}}
	var out struct {
		Data []byte `json:"data"`
		More bool   `json:"more"`
	}
	err := c.do(ctx, http.MethodGet, "/compute/tasks/"+url.PathEscape(id)+"/logs?"+q.Encode(), nil, &out)
	return out.Data, out.More, err
}

// ComputeCancel stops a task.
func (c *Client) ComputeCancel(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, "/compute/tasks/"+url.PathEscape(id)+"/cancel", nil, nil)
}

// Screen returns this device's screen as a PNG, at most maxBytes.
func (c *Client) Screen(ctx context.Context, device string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = 16 << 20
	}
	q := url.Values{"device": {device}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://perekat/screen?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, errorFromResponse(resp)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, ErrTooLarge
	}
	return data, nil
}

// ErrTooLarge is returned when an answer is bigger than the caller allows.
var ErrTooLarge = errors.New("the answer is too large")
