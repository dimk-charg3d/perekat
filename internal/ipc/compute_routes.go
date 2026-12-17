package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/charg3d/perekat/internal/compute"
	"github.com/charg3d/perekat/internal/core"
)

// computeBackend is the local or remote compute API the routes expose.
type computeBackend interface {
	Recipes(context.Context) ([]compute.Info, error)
	Submit(context.Context, compute.SubmitRequest) (compute.Task, error)
	Status(context.Context, string) (compute.Task, error)
	Logs(context.Context, string, int64, int) ([]byte, bool, error)
	Cancel(context.Context, string) error
}

// localCompute runs on this device's manager.
type localCompute struct{ m *compute.Manager }

func (l localCompute) Recipes(context.Context) ([]compute.Info, error) {
	return l.m.Catalog().List(), nil
}
func (l localCompute) Submit(_ context.Context, req compute.SubmitRequest) (compute.Task, error) {
	return l.m.Submit(req)
}
func (l localCompute) Status(_ context.Context, id string) (compute.Task, error) {
	task, ok := l.m.Status(id)
	if !ok {
		return compute.Task{}, errors.New("no such task")
	}
	return task, nil
}
func (l localCompute) Logs(_ context.Context, id string, offset int64, limit int) ([]byte, bool, error) {
	return l.m.Logs(id, offset, limit)
}
func (l localCompute) Cancel(_ context.Context, id string) error { return l.m.Cancel(id) }

// remoteCompute runs on another Perekat device over compute.v1.
type remoteCompute struct{ c *compute.RemoteClient }

func (r remoteCompute) Recipes(ctx context.Context) ([]compute.Info, error) {
	return r.c.Recipes(ctx)
}
func (r remoteCompute) Submit(ctx context.Context, req compute.SubmitRequest) (compute.Task, error) {
	return r.c.Submit(ctx, req)
}
func (r remoteCompute) Status(ctx context.Context, id string) (compute.Task, error) {
	return r.c.Status(ctx, id)
}
func (r remoteCompute) Logs(ctx context.Context, id string, offset int64, limit int) ([]byte, bool, error) {
	var out []byte
	more := false
	err := r.c.Logs(ctx, id, offset, limit, false, func(ev compute.RemoteEvent) error {
		out = append(out, ev.Data...)
		more = ev.More
		return nil
	})
	return out, more, err
}
func (r remoteCompute) Cancel(ctx context.Context, id string) error { return r.c.Cancel(ctx, id) }

// computeBackendFor picks the device the request names: this device (or an
// empty name) uses the manager, another Perekat device uses compute.v1.
func computeBackendFor(c *core.Core, m *compute.Manager, device string) (computeBackend, error) {
	if device == "" || device == core.SelfDevice {
		if m == nil {
			return nil, errors.New("compute is not configured")
		}
		return localCompute{m: m}, nil
	}
	if strings.HasPrefix(device, "adb:") {
		return nil, errors.New("compute is not available over adb")
	}
	return remoteCompute{c: &compute.RemoteClient{Mux: c.StreamOpener(device)}}, nil
}

// registerComputeRoutes exposes the compute manager locally and the remote
// compute of another device. A nil manager (a build without compute) answers
// 503 for this device instead of panicking.
func registerComputeRoutes(c *core.Core, m *compute.Manager) []route {
	backend := func(w http.ResponseWriter, r *http.Request) (computeBackend, bool) {
		b, err := computeBackendFor(c, m, r.URL.Query().Get("device"))
		if err != nil {
			status := http.StatusBadRequest
			if err.Error() == "compute is not configured" {
				status = http.StatusServiceUnavailable
			}
			WriteError(w, status, "unavailable", err.Error())
			return nil, false
		}
		return b, true
	}
	return []route{
		{http.MethodGet, "/compute/recipes", func(w http.ResponseWriter, r *http.Request) {
			b, ok := backend(w, r)
			if !ok {
				return
			}
			recipes, err := b.Recipes(r.Context())
			if err != nil {
				WriteError(w, http.StatusBadRequest, "bad_request", err.Error())
				return
			}
			writeJSON(w, recipes)
		}},
		{http.MethodPost, "/compute/submit", func(w http.ResponseWriter, r *http.Request) {
			b, ok := backend(w, r)
			if !ok {
				return
			}
			var req compute.SubmitRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				WriteError(w, http.StatusBadRequest, "bad_request", err.Error())
				return
			}
			task, err := b.Submit(r.Context(), req)
			if err != nil {
				WriteError(w, http.StatusBadRequest, "bad_request", err.Error())
				return
			}
			writeJSON(w, task)
		}},
		{http.MethodGet, "/compute/tasks", func(w http.ResponseWriter, r *http.Request) {
			// The task list is local state; compute.v1 has no list operation.
			b, ok := backend(w, r)
			if !ok {
				return
			}
			if _, local := b.(localCompute); !local {
				WriteError(w, http.StatusBadRequest, "bad_request", "the task list is only available on this device")
				return
			}
			writeJSON(w, m.List())
		}},
		{http.MethodGet, "/compute/tasks/{id}", func(w http.ResponseWriter, r *http.Request) {
			b, ok := backend(w, r)
			if !ok {
				return
			}
			task, err := b.Status(r.Context(), r.PathValue("id"))
			if err != nil {
				WriteError(w, http.StatusNotFound, "not_found", err.Error())
				return
			}
			writeJSON(w, task)
		}},
		{http.MethodGet, "/compute/tasks/{id}/logs", func(w http.ResponseWriter, r *http.Request) {
			b, ok := backend(w, r)
			if !ok {
				return
			}
			offset, _ := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
			limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
			data, more, err := b.Logs(r.Context(), r.PathValue("id"), offset, limit)
			if err != nil {
				WriteError(w, http.StatusNotFound, "not_found", err.Error())
				return
			}
			writeJSON(w, map[string]any{"data": data, "more": more})
		}},
		{http.MethodPost, "/compute/tasks/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
			b, ok := backend(w, r)
			if !ok {
				return
			}
			if err := b.Cancel(r.Context(), r.PathValue("id")); err != nil {
				WriteError(w, http.StatusConflict, "conflict", err.Error())
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}},
	}
}
