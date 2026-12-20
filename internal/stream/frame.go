package stream

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
)

const (
	// MaxFrameData is the largest payload a single data frame may carry.
	MaxFrameData = 64 << 10
	// DefaultWindow is the default per-stream receive window in bytes.
	DefaultWindow = 1 << 20
	// DefaultMaxStreams is the default number of concurrent streams per peer.
	DefaultMaxStreams = 64
	// maxPacketSize mirrors the link's packet limit.
	maxPacketSize = 32 << 20
)

// Kind is the type of a stream frame.
type Kind string

const (
	KindOpen   Kind = "open"
	KindData   Kind = "data"
	KindClose  Kind = "close"
	KindReset  Kind = "reset"
	KindWindow Kind = "window"
)

// Frame is one message of the stream protocol. It travels inside a
// protocol.Packet body, so Data is base64 in JSON.
type Frame struct {
	Stream  uint64 `json:"stream"`
	Kind    Kind   `json:"kind"`
	Service string `json:"service,omitempty"`
	Seq     uint64 `json:"seq,omitempty"`
	Data    []byte `json:"data,omitempty"`
	Credit  int    `json:"credit,omitempty"`
	Error   string `json:"error,omitempty"`
}

var (
	// ErrProtocol is returned for a frame that violates the stream protocol.
	ErrProtocol = errors.New("stream protocol violation")
	// ErrFrameTooLarge is returned for a frame above the configured limit.
	ErrFrameTooLarge = errors.New("stream frame too large")
)

// Validate checks the frame on its own, without stream state.
func (f Frame) Validate() error {
	if f.Stream == 0 {
		return fmt.Errorf("%w: stream id 0 is reserved", ErrProtocol)
	}
	switch f.Kind {
	case KindOpen:
		if f.Service == "" {
			return fmt.Errorf("%w: open without service", ErrProtocol)
		}
		if !validService(f.Service) {
			return fmt.Errorf("%w: invalid service %q", ErrProtocol, f.Service)
		}
		if f.Seq != 0 {
			return fmt.Errorf("%w: open with sequence %d", ErrProtocol, f.Seq)
		}
		if f.Credit < 0 {
			return fmt.Errorf("%w: negative credit %d", ErrProtocol, f.Credit)
		}
	case KindData:
		if f.Seq == 0 {
			return fmt.Errorf("%w: data without sequence", ErrProtocol)
		}
		if len(f.Data) > MaxFrameData {
			return fmt.Errorf("%w: %d bytes of data", ErrFrameTooLarge, len(f.Data))
		}
	case KindClose:
		if len(f.Data) != 0 {
			return fmt.Errorf("%w: close with data", ErrProtocol)
		}
	case KindReset:
	case KindWindow:
		if f.Credit < 0 {
			return fmt.Errorf("%w: negative credit %d", ErrProtocol, f.Credit)
		}
	default:
		return fmt.Errorf("%w: unknown kind %q", ErrProtocol, f.Kind)
	}
	return nil
}

// EncodeFrame validates and serialises a frame.
func EncodeFrame(f Frame) ([]byte, error) {
	if err := f.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(f)
}

// encodeDataFrame builds the JSON of a data frame straight from p. It is the
// hot path of Write: it avoids the copy of p into a Frame and the reflection
// of the generic encoder. Its result is byte for byte what
// EncodeFrame(Frame{Stream: id, Kind: KindData, Seq: seq, Data: p}) returns,
// which the tests check.
func encodeDataFrame(id, seq uint64, p []byte) []byte {
	var prefix [64]byte
	b := prefix[:0]
	b = append(b, `{"stream":`...)
	b = strconv.AppendUint(b, id, 10)
	b = append(b, `,"kind":"data","seq":`...)
	b = strconv.AppendUint(b, seq, 10)
	b = append(b, `,"data":"`...)

	enc := base64.StdEncoding.EncodedLen(len(p))
	out := make([]byte, 0, len(b)+enc+2)
	out = append(out, b...)
	off := len(out)
	out = out[:off+enc]
	base64.StdEncoding.Encode(out[off:], p)
	return append(out, '"', '}')
}

// DecodeFrame parses and validates a frame. Unknown JSON fields are ignored so
// newer peers can add fields without breaking older ones.
func DecodeFrame(data []byte) (Frame, error) {
	if len(data) > maxPacketSize {
		return Frame{}, fmt.Errorf("%w: %d-byte frame", ErrFrameTooLarge, len(data))
	}
	var f Frame
	if err := json.Unmarshal(data, &f); err != nil {
		return Frame{}, fmt.Errorf("%w: %v", ErrProtocol, err)
	}
	if err := f.Validate(); err != nil {
		return Frame{}, err
	}
	return f, nil
}

func validService(s string) bool {
	dot := false
	segment := false
	for _, c := range s {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
			segment = true
		case c == '.':
			if !segment {
				return false
			}
			dot = true
			segment = false
		default:
			return false
		}
	}
	return dot && segment
}
