package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/charg3d/perekat/internal/agentpolicy"
	"github.com/charg3d/perekat/internal/compute"
	"github.com/charg3d/perekat/internal/core"
	"github.com/charg3d/perekat/internal/task"
)

// AgentPolicy is the access policy the Agents page shows and edits. Profile
// and Policy carry the same value: the first is the daemon's name for it, the
// second is what the page sends back.
type AgentPolicy struct {
	Profile string   `json:"profile"`
	Policy  string   `json:"policy"`
	Roots   []string `json:"roots"`
	Recipes []string `json:"recipes"`
}

// AgentTasks is the combined state of compute jobs, stream tasks being handled
// now, and the task services this daemon offers.
type AgentTasks struct {
	Compute  []compute.Task `json:"compute"`
	Tasks    []task.Running `json:"tasks"`
	Services []string       `json:"services"`
}

// MCPStatus describes the daemon's MCP over HTTP endpoint.
type MCPStatus struct {
	HTTP  bool   `json:"http"`
	Addr  string `json:"addr,omitempty"`
	Token string `json:"token,omitempty"`
}

// MCPCheck is the result of a self-check of the MCP HTTP endpoint.
type MCPCheck struct {
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

// MCPBridge is the daemon's MCP over HTTP endpoint, as the agent routes use
// it. A nil bridge answers 503.
type MCPBridge interface {
	Status() MCPStatus
	SetHTTP(on bool) (MCPStatus, error)
	Check(ctx context.Context) MCPCheck
}

// agentPolicy renders the broker's policy in the shape of the page.
func agentPolicy(b *agentpolicy.Broker) AgentPolicy {
	p := b.Policy()
	return AgentPolicy{
		Profile: string(p.Profile),
		Policy:  string(p.Profile),
		Roots:   p.Roots,
		Recipes: p.AllowedTools,
	}
}

// registerAgentRoutes exposes the permission broker, its audit log, the MCP
// bridge and the combined task state.
func registerAgentRoutes(c *core.Core, b *agentpolicy.Broker, m *compute.Manager, bridge MCPBridge) []route {
	mcpUnavailable := func(w http.ResponseWriter) bool {
		if bridge != nil {
			return false
		}
		WriteError(w, http.StatusServiceUnavailable, "unavailable", "MCP over HTTP is not configured")
		return true
	}
	return []route{
		{http.MethodGet, "/agent/policy", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, agentPolicy(b))
		}},
		{http.MethodPut, "/agent/policy", func(w http.ResponseWriter, r *http.Request) {
			var req AgentPolicy
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				WriteError(w, http.StatusBadRequest, "bad_request", err.Error())
				return
			}
			profile := req.Policy
			if profile == "" {
				profile = req.Profile
			}
			if profile == "" {
				WriteError(w, http.StatusBadRequest, "bad_request", "no access profile given")
				return
			}
			p := b.Policy()
			policy := agentpolicy.Policy{Profile: agentpolicy.Profile(profile), Roots: p.Roots, AllowedTools: p.AllowedTools}
			// A missing field keeps the current value; an explicit empty
			// list clears it.
			if req.Roots != nil {
				policy.Roots = req.Roots
			}
			if req.Recipes != nil {
				policy.AllowedTools = req.Recipes
			}
			if err := b.SetPolicy(policy); err != nil {
				WriteError(w, http.StatusBadRequest, "bad_request", err.Error())
				return
			}
			writeJSON(w, agentPolicy(b))
		}},
		{http.MethodGet, "/agent/tasks", func(w http.ResponseWriter, r *http.Request) {
			out := AgentTasks{
				Compute:  []compute.Task{},
				Tasks:    []task.Running{},
				Services: c.Tasks().Services(),
			}
			if m != nil {
				if list := m.List(); list != nil {
					out.Compute = list
				}
			}
			if list := c.Tasks().Running(); list != nil {
				out.Tasks = list
			}
			writeJSON(w, out)
		}},
		{http.MethodGet, "/agent/mcp", func(w http.ResponseWriter, r *http.Request) {
			if mcpUnavailable(w) {
				return
			}
			writeJSON(w, bridge.Status())
		}},
		{http.MethodPut, "/agent/mcp", func(w http.ResponseWriter, r *http.Request) {
			if mcpUnavailable(w) {
				return
			}
			var body struct {
				HTTP bool `json:"http"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				WriteError(w, http.StatusBadRequest, "bad_request", err.Error())
				return
			}
			status, err := bridge.SetHTTP(body.HTTP)
			if err != nil {
				WriteError(w, http.StatusBadRequest, "bad_request", err.Error())
				return
			}
			writeJSON(w, status)
		}},
		{http.MethodPost, "/agent/mcp/check", func(w http.ResponseWriter, r *http.Request) {
			if mcpUnavailable(w) {
				return
			}
			writeJSON(w, bridge.Check(r.Context()))
		}},
		{http.MethodGet, "/agent/approvals", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, b.Pending())
		}},
		{http.MethodGet, "/agent/approvals/{id}", func(w http.ResponseWriter, r *http.Request) {
			a, ok := b.Approval(r.PathValue("id"))
			if !ok {
				WriteError(w, http.StatusNotFound, "not_found", "no such approval")
				return
			}
			writeJSON(w, a)
		}},
		// Authorizing is a long poll: the call returns when the action is
		// allowed at once or a person decides, and the connection's context
		// ends the wait if the client goes away.
		{http.MethodPost, "/agent/approvals", func(w http.ResponseWriter, r *http.Request) {
			var req agentpolicy.Request
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				WriteError(w, http.StatusBadRequest, "bad_request", err.Error())
				return
			}
			res, err := b.AuthorizeResult(r.Context(), req)
			if err != nil && res.Approval == nil {
				WriteError(w, http.StatusBadRequest, "bad_request", err.Error())
				return
			}
			writeJSON(w, res)
		}},
		{http.MethodPost, "/agent/approvals/{id}/decide", func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				Choice   string `json:"choice"`
				Decision string `json:"decision"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				WriteError(w, http.StatusBadRequest, "bad_request", err.Error())
				return
			}
			answer := body.Choice
			if answer == "" {
				answer = body.Decision
			}
			choice, err := agentpolicy.ParseChoice(answer)
			if err != nil {
				WriteError(w, http.StatusBadRequest, "bad_request", err.Error())
				return
			}
			if err := b.Decide(r.PathValue("id"), choice); err != nil {
				WriteError(w, http.StatusNotFound, "not_found", err.Error())
				return
			}
			a, _ := b.Approval(r.PathValue("id"))
			writeJSON(w, a)
		}},
		{http.MethodGet, "/agent/audit", func(w http.ResponseWriter, r *http.Request) {
			offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
			limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
			entries, err := b.AuditEntries(offset, limit)
			if err != nil {
				WriteError(w, http.StatusInternalServerError, "internal", err.Error())
				return
			}
			writeJSON(w, entries)
		}},
	}
}

// writeJSON answers with JSON and a proper content type.
func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil && !errors.Is(err, http.ErrHandlerTimeout) {
		// The status is already sent; there is nothing left but to stop.
		return
	}
}
