// Package stream multiplexes bidirectional streams over one established link.
//
// A stream is a byte pipe with credit-based flow control: the sender may only
// write as many bytes as the receiver has granted, and the receiver returns
// credit only after the application has read the bytes. This bounds memory per
// stream by the receive window instead of by what the peer sends.
package stream

import (
	"context"
	"io"
	"strconv"
	"time"

	"github.com/charg3d/perekat/internal/protocol"
)

// TypeStream is the packet type that carries a Frame in its body.
const TypeStream = protocol.TypeStream

// DefaultIdleTimeout is how long a stream may go without data or window
// traffic before it is reset, when Config.IdleTimeout is left zero.
const DefaultIdleTimeout = 5 * time.Minute

// Stream is one multiplexed byte stream.
type Stream interface {
	io.ReadWriteCloser
	Context() context.Context // canceled on reset, close and link death
	ID() uint64
	Service() string
	Reset(err error) error
	CloseWrite() error
}

// OpenOptions configures Mux.Open.
type OpenOptions struct {
	Service string
	Header  []byte // optional first data payload
	Window  int    // 0 means the mux's effective window
}

// ServiceHandler serves an accepted stream. It owns the stream until it
// returns; the mux resets the stream if the handler returns an error.
type ServiceHandler func(ctx context.Context, s Stream) error

// StreamInfo describes an accepted stream for audit hooks.
type StreamInfo struct {
	Peer    protocol.Identity
	Stream  uint64
	Service string
}

// Link is the subset of link.Link the mux needs. *link.Link satisfies it.
type Link interface {
	Send(protocol.Packet) error
	Receive() (protocol.Packet, error)
	Done() <-chan struct{}
	Close() error
}

// Config configures a Mux. Zero values fall back to the package defaults.
type Config struct {
	Link Link
	Peer protocol.Identity
	// Self is used only to pick stream ID parity: the side with the smaller
	// device id opens odd IDs, the other even ones.
	Self       protocol.Identity
	MaxStreams int
	Window     int
	FrameData  int
	Authorize  func(peer protocol.Identity, service string) error
	OnOpen     func(StreamInfo)
	// WriteTimeout bounds one link write when the link supports deadlines.
	WriteTimeout time.Duration
	// IdleTimeout resets a stream with no data or window traffic for this
	// long. Zero uses DefaultIdleTimeout; a negative value disables the
	// reaper (useful in tests).
	IdleTimeout time.Duration
}

// StreamError carries the stream id and a machine-readable code.
type StreamError struct {
	Stream uint64
	Code   string
	Err    error
}

func (e *StreamError) Error() string {
	if e.Err != nil {
		return "stream " + strconv.FormatUint(e.Stream, 10) + " " + e.Code + ": " + e.Err.Error()
	}
	return "stream " + strconv.FormatUint(e.Stream, 10) + ": " + e.Code
}

func (e *StreamError) Unwrap() error { return e.Err }
