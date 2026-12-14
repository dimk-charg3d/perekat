package ipc

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/charg3d/perekat/internal/compute"
)

// registerComputeRoutes exposes the compute manager. A nil manager (a build
// without compute) answers 503 instead of panicking.
func registerComputeRoutes(m *compute.Manager) []route {
	unavailable := func(w http.ResponseWriter) bool {
		if m != nil {
			return false
		}
		WriteError(w, http.StatusServiceUnavailable, "unavailable", "compute is not configured")
		return true
	}
	return []route{
		{http.MethodGet, "/compute/recipes", func(w http.ResponseWriter, r *http.Request) {
			if unavailable(w) {
				return
			}
			writeJSON(w, m.Catalog().List())
		}},
		{http.MethodPost, "/compute/submit", func(w http.ResponseWriter, r *http.Request) {
			if unavailable(w) {
				return
			}
			var req compute.SubmitRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				WriteError(w, http.StatusBadRequest, "bad_request", err.Error())
				return
			}
			task, err := m.Submit(req)
			if err != nil {
				WriteError(w, http.StatusBadRequest, "bad_request", err.Error())
				return
			}
			writeJSON(w, task)
		}},
		{http.MethodGet, "/compute/tasks", func(w http.ResponseWriter, r *http.Request) {
			if unavailable(w) {
				return
			}
			writeJSON(w, m.List())
		}},
		{http.MethodGet, "/compute/tasks/{id}", func(w http.ResponseWriter, r *http.Request) {
			if unavailable(w) {
				return
			}
			task, ok := m.Status(r.PathValue("id"))
			if !ok {
				WriteError(w, http.StatusNotFound, "not_found", "no such task")
				return
			}
			writeJSON(w, task)
		}},
		{http.MethodGet, "/compute/tasks/{id}/logs", func(w http.ResponseWriter, r *http.Request) {
			if unavailable(w) {
				return
			}
			offset, _ := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
			limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
			data, more, err := m.Logs(r.PathValue("id"), offset, limit)
			if err != nil {
				WriteError(w, http.StatusNotFound, "not_found", err.Error())
				return
			}
			writeJSON(w, map[string]any{"data": data, "more": more})
		}},
		{http.MethodPost, "/compute/tasks/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
			if unavailable(w) {
				return
			}
			if err := m.Cancel(r.PathValue("id")); err != nil {
				WriteError(w, http.StatusConflict, "conflict", err.Error())
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}},
	}
}
