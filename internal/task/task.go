// Package task runs request/update jobs over a stream.
//
// A task stream carries newline-delimited JSON: one Request, then Updates from
// the handler until a final state. Progress updates flow back to the caller as
// they are emitted, so a slow consumer applies backpressure through the stream
// instead of growing a buffer.
package task

import (
	"context"
	"encoding/json"
)

// State is the lifecycle state of a task.
type State string

const (
	StateQueued   State = "queued"
	StateRunning  State = "running"
	StateDone     State = "done"
	StateFailed   State = "failed"
	StateCanceled State = "canceled"
)

// Request starts a task.
type Request struct {
	ID      string            `json:"id"`
	Service string            `json:"service"`
	Method  string            `json:"method"`
	Args    json.RawMessage   `json:"args,omitempty"`
	Meta    map[string]string `json:"meta,omitempty"`
}

// Update reports task progress or its final outcome.
type Update struct {
	ID       string          `json:"id"`
	State    State           `json:"state"`
	Progress float64         `json:"progress,omitempty"` // 0..1, -1 means unknown
	Message  string          `json:"message,omitempty"`
	Result   json.RawMessage `json:"result,omitempty"`
	Err      string          `json:"err,omitempty"`
}

// IsFinal reports whether the update ends the task.
func (u Update) IsFinal() bool {
	switch u.State {
	case StateDone, StateFailed, StateCanceled:
		return true
	}
	return false
}

// Handler runs one request. It may emit progress updates synchronously; emit
// is safe for concurrent use and blocks while the stream is not writable.
type Handler func(ctx context.Context, req Request, emit func(Update)) (json.RawMessage, error)
