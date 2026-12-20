package compute

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/charg3d/perekat/internal/agentpolicy"
	"github.com/charg3d/perekat/internal/stream"
)

// ServiceCompute is the stream service that carries remote compute requests.
const ServiceCompute = "compute.v1"

// RemoteVersion is the version of the remote compute protocol.
const RemoteVersion = 1

// maxRemoteRequest bounds the request line of one compute.v1 stream. A stream
// has no packet limit, so without it a peer could grow the decoder's buffer
// until memory runs out, before the policy is even asked.
const maxRemoteRequest = 1 << 20

// errRemoteRequestTooLarge is returned for a request above maxRemoteRequest.
var errRemoteRequestTooLarge = errors.New("compute: request is too large")

// readRemoteRequest reads one line of at most limit bytes, so a huge request
// is refused before it is buffered whole.
func readRemoteRequest(br *bufio.Reader, limit int) ([]byte, error) {
	var line []byte
	for {
		chunk, err := br.ReadSlice('\n')
		if len(line)+len(chunk) > limit {
			return nil, errRemoteRequestTooLarge
		}
		line = append(line, chunk...)
		switch err {
		case bufio.ErrBufferFull:
			continue
		case nil:
			return line, nil
		default:
			return line, err
		}
	}
}

// RemoteOp names one remote compute operation.
type RemoteOp string

const (
	OpRecipes RemoteOp = "recipes"
	OpSubmit  RemoteOp = "submit"
	OpStatus  RemoteOp = "status"
	OpLogs    RemoteOp = "logs"
	OpCancel  RemoteOp = "cancel"
)

// RemoteRequest is the first JSON line of a compute.v1 stream. The answer is a
// sequence of RemoteEvent lines until one with Done is set.
type RemoteRequest struct {
	Version int               `json:"version"`
	Op      RemoteOp          `json:"op"`
	Recipe  string            `json:"recipe,omitempty"`
	Args    map[string]string `json:"args,omitempty"`
	ID      string            `json:"id,omitempty"`
	// Offset and Max bound a logs request: Max bytes from Offset.
	Offset int64 `json:"offset,omitempty"`
	Max    int   `json:"max,omitempty"`
	// Follow keeps a logs stream open while the task is running.
	Follow bool `json:"follow,omitempty"`
	// Priority orders the queue of the receiving device.
	Priority int `json:"priority,omitempty"`
	// Limits may only narrow what the recipe allows.
	Limits *Limits `json:"limits,omitempty"`
}

// RemoteEvent is one line of the answer. Error ends the stream with a message;
// Done marks the last event of a successful one.
type RemoteEvent struct {
	Op         RemoteOp `json:"op"`
	Error      string   `json:"error,omitempty"`
	Recipes    []Info   `json:"recipes,omitempty"`
	Task       *Task    `json:"task,omitempty"`
	Data       []byte   `json:"data,omitempty"`
	Offset     int64    `json:"offset,omitempty"`
	NextOffset int64    `json:"nextOffset,omitempty"`
	More       bool     `json:"more,omitempty"`
	Done       bool     `json:"done,omitempty"`
}

// RemoteAuthorizer decides whether a remote compute request may run on this
// device. *agentpolicy.Broker satisfies it, and asking it blocks until a
// person approves or the request is denied.
type RemoteAuthorizer interface {
	Authorize(ctx context.Context, req agentpolicy.Request) (agentpolicy.Decision, error)
}

// RemoteServer serves compute.v1 for one peer. The manager runs the jobs; the
// authorizer is consulted before every operation, so a remote peer never
// bypasses the local agent policy.
type RemoteServer struct {
	Manager *Manager
	Policy  RemoteAuthorizer
	// Peer is the requesting device id, used for the policy and the audit.
	Peer string
	// Poll is how often a followed log waits for new output; zero means 50ms.
	Poll time.Duration
}

// Handle serves one compute.v1 stream.
func (r *RemoteServer) Handle(ctx context.Context, s stream.Stream) error {
	if r.Manager == nil {
		return errors.New("compute: no manager")
	}
	br := bufio.NewReaderSize(s, 64<<10)
	line, err := readRemoteRequest(br, maxRemoteRequest)
	if err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("compute: read request: %w", err)
	}
	var req RemoteRequest
	if err := json.Unmarshal(line, &req); err != nil {
		return fmt.Errorf("compute: decode request: %w", err)
	}
	if req.Version != RemoteVersion {
		r.reply(s, RemoteEvent{Op: req.Op, Error: fmt.Sprintf("unsupported compute protocol version %d", req.Version)})
		return nil
	}
	if err := r.authorize(ctx, req.Op); err != nil {
		r.reply(s, RemoteEvent{Op: req.Op, Error: err.Error()})
		return nil
	}
	switch req.Op {
	case OpRecipes:
		r.reply(s, RemoteEvent{Op: req.Op, Recipes: r.Manager.Catalog().List(), Done: true})
	case OpSubmit:
		task, err := r.Manager.Submit(SubmitRequest{Recipe: req.Recipe, Args: req.Args, Priority: req.Priority, Limits: req.Limits})
		if err != nil {
			r.reply(s, RemoteEvent{Op: req.Op, Error: err.Error()})
			return nil
		}
		r.reply(s, RemoteEvent{Op: req.Op, Task: &task, Done: true})
	case OpStatus:
		task, ok := r.Manager.Status(req.ID)
		if !ok {
			r.reply(s, RemoteEvent{Op: req.Op, Error: fmt.Sprintf("no compute task %q", req.ID)})
			return nil
		}
		r.reply(s, RemoteEvent{Op: req.Op, Task: &task, Done: true})
	case OpCancel:
		if err := r.Manager.Cancel(req.ID); err != nil {
			r.reply(s, RemoteEvent{Op: req.Op, Error: err.Error()})
			return nil
		}
		r.reply(s, RemoteEvent{Op: req.Op, Done: true})
	case OpLogs:
		return r.logs(ctx, s, req)
	default:
		r.reply(s, RemoteEvent{Op: req.Op, Error: fmt.Sprintf("unknown compute operation %q", req.Op)})
	}
	return nil
}

// logs streams the output of a task from Offset. Each chunk is written to the
// stream as soon as it is read, so a slow reader applies backpressure instead
// of buffering the whole output in memory.
func (r *RemoteServer) logs(ctx context.Context, s stream.Stream, req RemoteRequest) error {
	offset := req.Offset
	if offset < 0 {
		offset = 0
	}
	max := req.Max
	if max <= 0 {
		max = 64 << 10
	}
	if max > 1<<20 {
		max = 1 << 20
	}
	poll := r.Poll
	if poll <= 0 {
		poll = 50 * time.Millisecond
	}
	for {
		data, more, err := r.Manager.Logs(req.ID, offset, max)
		if err != nil {
			r.reply(s, RemoteEvent{Op: req.Op, Error: err.Error()})
			return nil
		}
		if len(data) > 0 {
			if !r.reply(s, RemoteEvent{Op: req.Op, Data: data, Offset: offset, NextOffset: offset + int64(len(data)), More: more}) {
				return nil
			}
			offset += int64(len(data))
			if !req.Follow {
				r.reply(s, RemoteEvent{Op: req.Op, Offset: offset, NextOffset: offset, Done: true, More: more})
				return nil
			}
			continue
		}
		if !req.Follow || finished(r.Manager, req.ID) {
			r.reply(s, RemoteEvent{Op: req.Op, Offset: offset, NextOffset: offset, Done: true, More: more})
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(poll):
		}
	}
}

// finished reports whether a task has ended.
func finished(m *Manager, id string) bool {
	task, ok := m.Status(id)
	if !ok {
		return true
	}
	switch task.State {
	case StateDone, StateFailed, StateCanceled:
		return true
	}
	return false
}

// authorize asks the local policy. A nil policy rejects everything: remote
// compute is off unless the daemon installs a broker.
func (r *RemoteServer) authorize(ctx context.Context, op RemoteOp) error {
	if r.Policy == nil {
		return errors.New("compute: remote compute is not allowed on this device")
	}
	action := agentpolicy.ActionRead
	switch op {
	case OpSubmit, OpCancel:
		action = agentpolicy.ActionExecute
	}
	decision, err := r.Policy.Authorize(ctx, agentpolicy.Request{
		DeviceID: r.Peer,
		Tool:     "compute_" + string(op),
		Action:   action,
	})
	if err != nil {
		return fmt.Errorf("compute: %s: %w", op, err)
	}
	if decision != agentpolicy.Allow {
		return fmt.Errorf("compute: %s is not allowed on this device", op)
	}
	return nil
}

// reply writes one event. It reports whether the stream accepted it; a broken
// stream ends the handler without an error, the peer is already gone.
func (r *RemoteServer) reply(s stream.Stream, ev RemoteEvent) bool {
	if err := json.NewEncoder(s).Encode(ev); err != nil {
		return false
	}
	return true
}

// RemoteMux is the part of stream.Mux a remote client needs.
type RemoteMux interface {
	Open(ctx context.Context, opts stream.OpenOptions) (stream.Stream, error)
}

// RemoteClient runs compute operations on another device over compute.v1.
type RemoteClient struct {
	Mux RemoteMux
}

func (c *RemoteClient) call(ctx context.Context, req RemoteRequest, onEvent func(RemoteEvent) error) error {
	if c.Mux == nil {
		return errors.New("compute: no stream mux")
	}
	req.Version = RemoteVersion
	s, err := c.Mux.Open(ctx, stream.OpenOptions{Service: ServiceCompute})
	if err != nil {
		return err
	}
	defer s.Close()
	if err := json.NewEncoder(s).Encode(req); err != nil {
		return fmt.Errorf("compute: send request: %w", err)
	}
	dec := json.NewDecoder(s)
	for {
		var ev RemoteEvent
		if err := dec.Decode(&ev); err != nil {
			if errors.Is(err, io.EOF) {
				// Every successful answer ends with a Done event; a stream
				// that just closes lost the rest of the answer.
				return errors.New("compute: the stream ended before the answer")
			}
			return err
		}
		if ev.Error != "" {
			return errors.New(ev.Error)
		}
		if onEvent != nil {
			if err := onEvent(ev); err != nil {
				return err
			}
		}
		if ev.Done {
			return nil
		}
	}
}

// Recipes lists the recipes of the remote device.
func (c *RemoteClient) Recipes(ctx context.Context) ([]Info, error) {
	var out []Info
	err := c.call(ctx, RemoteRequest{Op: OpRecipes}, func(ev RemoteEvent) error {
		out = ev.Recipes
		return nil
	})
	return out, err
}

// Submit starts a recipe on the remote device.
func (c *RemoteClient) Submit(ctx context.Context, req SubmitRequest) (Task, error) {
	var out Task
	err := c.call(ctx, RemoteRequest{Op: OpSubmit, Recipe: req.Recipe, Args: req.Args, Priority: req.Priority, Limits: req.Limits}, func(ev RemoteEvent) error {
		if ev.Task != nil {
			out = *ev.Task
		}
		return nil
	})
	return out, err
}

// Status reads one task of the remote device.
func (c *RemoteClient) Status(ctx context.Context, id string) (Task, error) {
	var out Task
	err := c.call(ctx, RemoteRequest{Op: OpStatus, ID: id}, func(ev RemoteEvent) error {
		if ev.Task != nil {
			out = *ev.Task
		}
		return nil
	})
	return out, err
}

// Cancel stops a task on the remote device.
func (c *RemoteClient) Cancel(ctx context.Context, id string) error {
	return c.call(ctx, RemoteRequest{Op: OpCancel, ID: id}, nil)
}

// Logs reads the output of a remote task from offset, calling onChunk for every
// chunk as it arrives. With follow it keeps reading while the task runs.
func (c *RemoteClient) Logs(ctx context.Context, id string, offset int64, max int, follow bool, onChunk func(RemoteEvent) error) error {
	return c.call(ctx, RemoteRequest{Op: OpLogs, ID: id, Offset: offset, Max: max, Follow: follow}, onChunk)
}
