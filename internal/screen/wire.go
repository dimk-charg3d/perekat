package screen

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// Limits of the screen.v1 header. A request is one JSON line; a broken or
// hostile peer must not be able to grow the reader's buffer.
const (
	// MaxHeader is the largest request or answer line accepted.
	MaxHeader = 1 << 20
	// DefaultTimeout bounds one capture when the client names none.
	DefaultTimeout = 15 * time.Second
	// MinTimeout and MaxTimeout bound what a client may ask.
	MinTimeout = time.Second
	MaxTimeout = 60 * time.Second
)

// Request is the header of a screen.v1 stream. The first fields are the
// original protocol and keep their meaning exactly; everything after them is
// optional, so an old peer ignores it and a new peer falls back to the old
// behaviour when it is absent.
type Request struct {
	MaxWidth  int    `json:"maxWidth,omitempty"`
	MaxHeight int    `json:"maxHeight,omitempty"`
	MaxBytes  int    `json:"maxBytes,omitempty"`
	Format    string `json:"format,omitempty"` // png or jpeg
	Quality   int    `json:"quality,omitempty"`
	TimeoutMs int    `json:"timeoutMs,omitempty"`

	// Profile picks a quality preset: tiny, balanced, crisp or raw.
	Profile string `json:"profile,omitempty"`
	// Region limits the picture to a part of the screen, in the pixels of the
	// capture (the sourceWidth/sourceHeight of an earlier answer).
	Region *Region `json:"region,omitempty"`
	// Full asks for the whole picture even when a delta is possible.
	Full bool `json:"full,omitempty"`
	// Tiles accepts a delta made of changed tiles.
	Tiles bool `json:"tiles,omitempty"`
	// LastFrameID is the frame the client already has. When the screen has
	// not changed, the answer is unchanged=true and carries no picture.
	LastFrameID string `json:"lastFrameId,omitempty"`
	// DisplayID selects a display; 0 is the main one.
	DisplayID int `json:"displayId,omitempty"`
	// Orientation is what the client believed the screen was. A capture that
	// disagrees is refused instead of being silently misread.
	Orientation string `json:"orientation,omitempty"`
}

// Validate rejects a request that cannot make sense before any capture.
func (r Request) Validate() error {
	if r.MaxWidth < 0 || r.MaxHeight < 0 || r.MaxBytes < 0 {
		return errors.New("screen limits must not be negative")
	}
	if r.Quality < 0 || r.Quality > 100 {
		return errors.New("quality must be between 0 and 100")
	}
	if r.TimeoutMs < 0 {
		return errors.New("timeoutMs must not be negative")
	}
	if r.Region != nil {
		if !r.Region.Valid() {
			return fmt.Errorf("region %s is not a valid part of a screen", r.Region)
		}
		if r.Region.W*r.Region.H > MaxPixels {
			return fmt.Errorf("region %s is larger than a screen", r.Region)
		}
	}
	if r.DisplayID < 0 {
		return errors.New("displayId must not be negative")
	}
	return nil
}

// Timeout is the capture budget of the request, clamped to the safe range.
func (r Request) Timeout() time.Duration {
	if r.TimeoutMs <= 0 {
		return DefaultTimeout
	}
	d := time.Duration(r.TimeoutMs) * time.Millisecond
	return min(max(d, MinTimeout), MaxTimeout)
}

// Response is the answer line of screen.v1. The original fields stay first
// and keep their meaning; the rest describe the frame and are absent for an
// old peer.
type Response struct {
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Bytes  int    `json:"bytes"`
	Format string `json:"format,omitempty"`
	Error  string `json:"error,omitempty"`

	// FrameID names the picture, or the one already held for unchanged.
	FrameID string `json:"frameId,omitempty"`
	// Unchanged says the client's LastFrameID is still current and no bytes
	// follow.
	Unchanged bool `json:"unchanged,omitempty"`
	// Hash is the hash of the picture bytes.
	Hash string `json:"hash,omitempty"`
	// Orientation is the orientation of the captured screen.
	Orientation string `json:"orientation,omitempty"`
	// Profile is the quality preset that was used.
	Profile string `json:"profile,omitempty"`
	// SourceWidth and SourceHeight are the size before scaling, for mapping
	// gestures back to the screen.
	SourceWidth  int `json:"sourceWidth,omitempty"`
	SourceHeight int `json:"sourceHeight,omitempty"`
	// Region is the part of the source the picture shows.
	Region *Region `json:"region,omitempty"`
	// Tiles lists the changed tiles of a delta, in order of the payload.
	Tiles []Tile `json:"tiles,omitempty"`
	// Full says the picture is a complete frame (not a delta or unchanged).
	Full bool `json:"full,omitempty"`
	// Redacted is how many areas were masked.
	Redacted int `json:"redacted,omitempty"`
	// DisplayID is the display the frame came from.
	DisplayID int `json:"displayId,omitempty"`
	// At is when the frame was captured, in RFC 3339.
	At string `json:"at,omitempty"`
}

// WriteRequest sends a request header.
func WriteRequest(w io.Writer, req Request) error {
	if err := json.NewEncoder(w).Encode(req); err != nil {
		return fmt.Errorf("screen: send request: %w", err)
	}
	return nil
}

// ReadRequest reads one request header from a buffered stream. An empty line is
// a request with every default, as the original protocol allowed.
func ReadRequest(br *bufio.Reader, limit int) (Request, error) {
	var req Request
	line, err := readLine(br, limit)
	if err != nil && !errors.Is(err, io.EOF) {
		return req, fmt.Errorf("screen: read request: %w", err)
	}
	if len(bytes.TrimSpace(line)) == 0 {
		return req, nil
	}
	if err := json.Unmarshal(line, &req); err != nil {
		return req, fmt.Errorf("screen: decode request: %w", err)
	}
	return req, nil
}

// WriteResponse sends the answer header and then the picture, if any.
func WriteResponse(w io.Writer, resp Response, data []byte) error {
	if resp.Bytes == 0 && len(data) > 0 {
		resp.Bytes = len(data)
	}
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		return fmt.Errorf("screen: send answer: %w", err)
	}
	if len(data) == 0 {
		return nil
	}
	if _, err := w.Write(data); err != nil {
		return fmt.Errorf("screen: send picture: %w", err)
	}
	return nil
}

// ReadResponse reads one answer and its picture. It bounds the claimed size so
// a broken peer cannot make the reader allocate more than the protocol allows.
func ReadResponse(br *bufio.Reader, limit int) (Response, []byte, error) {
	var resp Response
	line, err := readLine(br, limit)
	if err != nil && !errors.Is(err, io.EOF) {
		return resp, nil, fmt.Errorf("screen: read answer: %w", err)
	}
	if len(bytes.TrimSpace(line)) == 0 {
		return resp, nil, errors.New("screen: the answer is empty")
	}
	if err := json.Unmarshal(line, &resp); err != nil {
		return resp, nil, fmt.Errorf("screen: decode answer: %w", err)
	}
	if resp.Error != "" {
		return resp, nil, errors.New(resp.Error)
	}
	if resp.Bytes < 0 || resp.Bytes > MaxBytes {
		return resp, nil, fmt.Errorf("screen: the answer claims %d bytes", resp.Bytes)
	}
	if resp.Bytes == 0 {
		return resp, nil, nil
	}
	data := make([]byte, resp.Bytes)
	if _, err := io.ReadFull(br, data); err != nil {
		return resp, nil, fmt.Errorf("screen: read picture: %w", err)
	}
	return resp, data, nil
}

// readLine reads one line of at most limit bytes without buffering more.
func readLine(br *bufio.Reader, limit int) ([]byte, error) {
	if limit <= 0 {
		limit = MaxHeader
	}
	var line []byte
	for {
		chunk, err := br.ReadSlice('\n')
		if len(line)+len(chunk) > limit {
			return nil, fmt.Errorf("screen: header is larger than %d bytes", limit)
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

// NormalizeFormat lower-cases a picture format and keeps an unknown name for
// the encoder to refuse with a message.
func NormalizeFormat(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return "jpeg"
	}
	return name
}
