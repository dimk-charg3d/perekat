package task

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"sync"

	"github.com/charg3d/perekat/internal/stream"
)

// ErrUnknownService is returned when no handler is registered for a request.
var ErrUnknownService = errors.New("unknown task service")

// MaxRequestBytes bounds one task request. A stream has no packet limit, so
// without it a peer could grow the decoder's buffer until memory runs out.
const MaxRequestBytes = 32 << 20

// ErrRequestTooLarge is returned for a request above MaxRequestBytes.
var ErrRequestTooLarge = errors.New("task: request is too large")

// Registry maps service names to handlers. It is safe for concurrent use.
type Registry struct {
	mu       sync.RWMutex
	handlers map[string]Handler
	active   map[string]Running
}

// Running is one task a dispatch is handling now.
type Running struct {
	ID       string  `json:"id"`
	Service  string  `json:"service"`
	State    State   `json:"state"`
	Progress float64 `json:"progress,omitempty"`
	Message  string  `json:"message,omitempty"`
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{handlers: make(map[string]Handler), active: make(map[string]Running)}
}

// Services lists the registered service names, sorted.
func (r *Registry) Services() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.handlers))
	for name := range r.handlers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Running lists the tasks being handled now, sorted by id.
func (r *Registry) Running() []Running {
	r.mu.RLock()
	defer r.mu.RUnlock()
	list := make([]Running, 0, len(r.active))
	for _, task := range r.active {
		list = append(list, task)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	return list
}

// track records the latest update of a task; a final state removes it.
func (r *Registry) track(req Request, u Update) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if u.IsFinal() {
		delete(r.active, req.ID)
		return
	}
	r.active[req.ID] = Running{ID: req.ID, Service: req.Service, State: u.State, Progress: u.Progress, Message: u.Message}
}

// forget drops a task that ended without a final update.
func (r *Registry) forget(id string) {
	r.mu.Lock()
	delete(r.active, id)
	r.mu.Unlock()
}

// Register adds a handler. Registering a service twice is an error.
func (r *Registry) Register(service string, h Handler) error {
	if service == "" {
		return errors.New("task: empty service name")
	}
	if h == nil {
		return errors.New("task: nil handler")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.handlers[service]; ok {
		return fmt.Errorf("task: handler for %s already registered", service)
	}
	r.handlers[service] = h
	return nil
}

func (r *Registry) handler(service string) (Handler, bool) {
	r.mu.RLock()
	h, ok := r.handlers[service]
	r.mu.RUnlock()
	return h, ok
}

// Serve runs the request arriving on s. It is Dispatch under the name the
// stream service uses.
func (r *Registry) Serve(ctx context.Context, s stream.Stream) error {
	return r.Dispatch(ctx, s)
}

// Dispatch reads a Request from s, runs its handler and writes Updates back
// until a final state, then half-closes the stream.
func (r *Registry) Dispatch(ctx context.Context, s stream.Stream) error {
	return r.DispatchObserved(ctx, s, nil)
}

// limitedReader stops a decoder after a fixed number of bytes instead of
// letting it buffer whatever the peer sends.
type limitedReader struct {
	r    io.Reader
	left int64
}

func (l *limitedReader) Read(p []byte) (int, error) {
	if l.left <= 0 {
		// At the limit only EOF is acceptable: a request of exactly
		// MaxRequestBytes ends here, while one more byte is too large.
		var one [1]byte
		n, err := l.r.Read(one[:])
		if n > 0 {
			return 0, ErrRequestTooLarge
		}
		return 0, err
	}
	if int64(len(p)) > l.left {
		p = p[:l.left]
	}
	n, err := l.r.Read(p)
	l.left -= int64(n)
	return n, err
}

// DispatchObserved is Dispatch with a hook that sees every Update before it is
// written to the stream. The hook runs on the dispatch goroutine, so it must
// not block; publishing an event is the intended use.
func (r *Registry) DispatchObserved(ctx context.Context, s stream.Stream, observe func(Update)) error {
	dec := json.NewDecoder(&limitedReader{r: s, left: MaxRequestBytes})
	var req Request
	if err := dec.Decode(&req); err != nil {
		return fmt.Errorf("task: decode request: %w", err)
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Forget the task however the dispatch ends.
	defer r.forget(req.ID)
	// The stream context ends on reset, close or link death.
	go func() {
		select {
		case <-s.Context().Done():
			cancel()
		case <-ctx.Done():
		}
	}()

	var emu sync.Mutex
	emit := func(u Update) {
		u.ID = req.ID
		r.track(req, u)
		emu.Lock()
		defer emu.Unlock()
		if observe != nil {
			observe(u)
		}
		_ = json.NewEncoder(s).Encode(u)
	}

	h, ok := r.handler(req.Service)
	if !ok {
		emit(Update{State: StateFailed, Err: ErrUnknownService.Error()})
		_ = s.CloseWrite()
		return ErrUnknownService
	}

	emit(Update{State: StateRunning})
	result, err := h(ctx, req, emit)

	switch {
	case ctx.Err() != nil:
		emit(Update{State: StateCanceled, Err: ctx.Err().Error()})
	case err != nil:
		emit(Update{State: StateFailed, Err: err.Error()})
	default:
		emit(Update{State: StateDone, Result: result})
	}
	_ = s.CloseWrite()
	return err
}
