package ipc

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/charg3d/perekat/internal/agentpolicy"
)

// registerAgentRoutes exposes the permission broker and its audit log.
func registerAgentRoutes(b *agentpolicy.Broker) []route {
	return []route{
		{http.MethodGet, "/agent/policy", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]any{"profile": b.Profile(), "roots": b.Roots()})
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
				Choice string `json:"choice"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				WriteError(w, http.StatusBadRequest, "bad_request", err.Error())
				return
			}
			choice, err := agentpolicy.ParseChoice(body.Choice)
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
