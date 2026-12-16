package ipc

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"github.com/charg3d/perekat/internal/agentpolicy"
)

// do is callBody with a context, for calls that may wait (an approval).
func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://perekat"+path, body)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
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

// AgentAuthorize asks the daemon's broker to allow one action. It blocks while
// a person decides, until ctx ends.
func (c *Client) AgentAuthorize(ctx context.Context, req agentpolicy.Request) (agentpolicy.Result, error) {
	var out agentpolicy.Result
	err := c.do(ctx, http.MethodPost, "/agent/approvals", req, &out)
	return out, err
}

// AgentApprovals lists the approvals that wait for a person.
func (c *Client) AgentApprovals(ctx context.Context) ([]agentpolicy.Approval, error) {
	var out []agentpolicy.Approval
	err := c.do(ctx, http.MethodGet, "/agent/approvals", nil, &out)
	return out, err
}

// AgentDecide answers an approval.
func (c *Client) AgentDecide(ctx context.Context, id string, choice agentpolicy.Choice) (agentpolicy.Approval, error) {
	var out agentpolicy.Approval
	err := c.do(ctx, http.MethodPost, "/agent/approvals/"+url.PathEscape(id)+"/decide",
		map[string]string{"choice": string(choice)}, &out)
	return out, err
}

// AgentAudit reads the audit log.
func (c *Client) AgentAudit(ctx context.Context, offset, limit int) ([]agentpolicy.AuditEntry, error) {
	q := url.Values{"offset": {strconv.Itoa(offset)}, "limit": {strconv.Itoa(limit)}}
	var out []agentpolicy.AuditEntry
	err := c.do(ctx, http.MethodGet, "/agent/audit?"+q.Encode(), nil, &out)
	return out, err
}

// AgentPolicy reads the access policy.
func (c *Client) AgentPolicy(ctx context.Context) (AgentPolicy, error) {
	var out AgentPolicy
	err := c.do(ctx, http.MethodGet, "/agent/policy", nil, &out)
	return out, err
}

// SaveAgentPolicy changes the access profile, roots or allowed recipes.
func (c *Client) SaveAgentPolicy(ctx context.Context, p AgentPolicy) (AgentPolicy, error) {
	var out AgentPolicy
	err := c.do(ctx, http.MethodPut, "/agent/policy", p, &out)
	return out, err
}

// AgentTasks reads the compute jobs, running stream tasks and task services.
func (c *Client) AgentTasks(ctx context.Context) (AgentTasks, error) {
	var out AgentTasks
	err := c.do(ctx, http.MethodGet, "/agent/tasks", nil, &out)
	return out, err
}

// AgentMCP reads the state of the MCP over HTTP endpoint.
func (c *Client) AgentMCP(ctx context.Context) (MCPStatus, error) {
	var out MCPStatus
	err := c.do(ctx, http.MethodGet, "/agent/mcp", nil, &out)
	return out, err
}

// SaveAgentMCP turns the MCP over HTTP endpoint on or off.
func (c *Client) SaveAgentMCP(ctx context.Context, on bool) (MCPStatus, error) {
	var out MCPStatus
	err := c.do(ctx, http.MethodPut, "/agent/mcp", map[string]bool{"http": on}, &out)
	return out, err
}

// CheckAgentMCP asks the daemon to test its MCP over HTTP endpoint.
func (c *Client) CheckAgentMCP(ctx context.Context) (MCPCheck, error) {
	var out MCPCheck
	err := c.do(ctx, http.MethodPost, "/agent/mcp/check", nil, &out)
	return out, err
}

// SetClip leaves text on this device's clipboard.
func (c *Client) SetClip(ctx context.Context, text string) error {
	return c.do(ctx, http.MethodPost, "/clipboard", map[string]string{"text": text}, nil)
}

// Notify shows a notification here, or pings a device when one is named.
func (c *Client) Notify(ctx context.Context, device, title, body string) error {
	return c.do(ctx, http.MethodPost, "/notify", map[string]string{"device": device, "title": title, "body": body}, nil)
}
