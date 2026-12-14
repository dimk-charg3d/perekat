package task

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/charg3d/perekat/internal/stream"
)

// ErrUnknownService is returned when no handler is registered for a request.
var ErrUnknownService = errors.New("unknown task service")

// Registry maps service names to handlers. It is safe for concurrent use.
type Registry struct {
	mu       sync.RWMutex
	handlers map[string]Handler
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{handlers: make(map[string]Handler)}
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

// DispatchObserved is Dispatch with a hook that sees every Update before it is
// written to the stream. The hook runs on the dispatch goroutine, so it must
// not block; publishing an event is the intended use.
func (r *Registry) DispatchObserved(ctx context.Context, s stream.Stream, observe func(Update)) error {
	dec := json.NewDecoder(s)
	var req Request
	if err := dec.Decode(&req); err != nil {
		return fmt.Errorf("task: decode request: %w", err)
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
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
		emu.Lock()
		defer emu.Unlock()
		u.ID = req.ID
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
