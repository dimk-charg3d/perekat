package core

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/charg3d/perekat/internal/stream"
)

// --- input.v1: gestures and the UI tree of a device --------------------------

// InputOp names one operation on a device's screen.
type InputOp string

const (
	InputTap    InputOp = "tap"
	InputSwipe  InputOp = "swipe"
	InputKey    InputOp = "key"
	InputText   InputOp = "text"
	InputUITree InputOp = "ui_tree"
)

// InputOps lists every operation input.v1 serves.
func InputOps() []InputOp {
	return []InputOp{InputTap, InputSwipe, InputKey, InputText, InputUITree}
}

// gesture reports whether the operation changes the screen and so needs the
// interactive profile and an approval. Reading the UI tree does not.
func (op InputOp) gesture() bool { return op != InputUITree }

// InputRequest is the one JSON line of an input.v1 stream.
type InputRequest struct {
	Op         InputOp `json:"op"`
	X          int     `json:"x,omitempty"`
	Y          int     `json:"y,omitempty"`
	X2         int     `json:"x2,omitempty"`
	Y2         int     `json:"y2,omitempty"`
	DurationMs int     `json:"durationMs,omitempty"`
	Key        string  `json:"key,omitempty"`
	Text       string  `json:"text,omitempty"`
	// FrameID names the screenshot the gesture was drawn on, and Orientation
	// is what the client believed the screen was. Both are optional: an old
	// client sends neither and is checked only against the screen size.
	FrameID     string `json:"frameId,omitempty"`
	Orientation string `json:"orientation,omitempty"`
	// Device is filled by the daemon with the peer that asked, for the policy
	// and the audit; a peer cannot set it.
	Device string `json:"-"`
}

// InputResult is the answer line: a UI tree for ui_tree, or an error.
type InputResult struct {
	OK    bool            `json:"ok"`
	Tree  json.RawMessage `json:"tree,omitempty"`
	Error string          `json:"error,omitempty"`
}

// MaxInputText is the longest text input.v1 types in one request.
const MaxInputText = 4096

// validate rejects a malformed request before it reaches the policy.
func (req InputRequest) validate() error {
	switch req.Op {
	case InputTap:
		if req.X < 0 || req.Y < 0 {
			return errors.New("tap coordinates must not be negative")
		}
	case InputSwipe:
		if req.X < 0 || req.Y < 0 || req.X2 < 0 || req.Y2 < 0 {
			return errors.New("swipe coordinates must not be negative")
		}
		if req.DurationMs < 0 || req.DurationMs > 60000 {
			return errors.New("a swipe lasts between 0 and 60000 ms")
		}
	case InputKey:
		if req.Key == "" {
			return errors.New("no key given")
		}
	case InputText:
		if req.Text == "" {
			return errors.New("no text given")
		}
		if len(req.Text) > MaxInputText {
			return fmt.Errorf("text is longer than %d bytes", MaxInputText)
		}
	case InputUITree:
	case "":
		return errors.New("no operation given")
	default:
		return fmt.Errorf("unknown input operation %q", req.Op)
	}
	return nil
}

// InputHandler serves input.v1. Every request goes through authorize, which
// the daemon binds to the agent policy and the peer; inject carries out an
// allowed request and returns the UI tree for ui_tree. A nil authorize refuses
// everything: remote control is off unless the daemon installs a policy.
func InputHandler(authorize func(context.Context, InputRequest) error, inject func(context.Context, InputRequest) (json.RawMessage, error)) stream.ServiceHandler {
	return func(ctx context.Context, s stream.Stream) error {
		br := bufio.NewReaderSize(s, 4096)
		line, err := readStreamLine(br, maxStreamHeader)
		if err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("input stream: read request: %w", err)
		}
		var req InputRequest
		if err := json.Unmarshal(line, &req); err != nil {
			return fmt.Errorf("input stream: decode request: %w", err)
		}
		reply := func(res InputResult) error {
			if err := json.NewEncoder(s).Encode(res); err != nil {
				return err
			}
			return s.CloseWrite()
		}
		fail := func(err error) error { return reply(InputResult{Error: err.Error()}) }
		if err := req.validate(); err != nil {
			return fail(err)
		}
		if authorize == nil {
			return fail(errors.New("remote control is not allowed on this device"))
		}
		if err := authorize(ctx, req); err != nil {
			return fail(err)
		}
		if inject == nil {
			return fail(errors.New("this device has no way to carry out the request"))
		}
		tree, err := inject(ctx, req)
		if err != nil {
			return fail(err)
		}
		return reply(InputResult{OK: true, Tree: tree})
	}
}

// RequestInput sends one operation over an input.v1 stream and reads the
// answer.
func RequestInput(ctx context.Context, s stream.Stream, req InputRequest) (InputResult, error) {
	if err := json.NewEncoder(s).Encode(req); err != nil {
		return InputResult{}, fmt.Errorf("input: send request: %w", err)
	}
	line, err := readStreamLine(bufio.NewReaderSize(s, 64<<10), maxStreamHeader)
	if err != nil && !errors.Is(err, io.EOF) {
		return InputResult{}, fmt.Errorf("input: read answer: %w", err)
	}
	var res InputResult
	if err := json.Unmarshal(line, &res); err != nil {
		return InputResult{}, fmt.Errorf("input: decode answer: %w", err)
	}
	if res.Error != "" {
		return res, errors.New(res.Error)
	}
	return res, nil
}
