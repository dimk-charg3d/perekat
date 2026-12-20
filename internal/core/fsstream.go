package core

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/charg3d/perekat/internal/link"
	"github.com/charg3d/perekat/internal/stream"
	"github.com/charg3d/perekat/internal/vfs"
)

// fsService is the stream service that carries file requests. One stream
// carries a sequence of requests: the client writes an FSRequest as a JSON
// line and reads one FSResult line back before sending the next. Long reads
// and writes are split by the client into offset/length requests, so the
// stream's credit window bounds memory on both sides.
const fsService = "fs.v1"

// fsStreamOps are the operations that make sense on a stream. Sending and
// receiving a whole file use a side payload connection, which a stream does
// not have; the client transfers content with read and write instead.
var fsStreamOps = map[string]bool{
	"send": false, "recv": false,
}

// The batch operations carry several reads or writes in one request, so a
// transfer of many chunks costs one round trip instead of one per chunk.
// They are an extension of fs.v1: an older peer answers "unknown file
// operation" and the client falls back to single requests. Every range still
// goes through serveFS, so policy, shares and protected paths are checked for
// each one exactly as for a single request.
const (
	fsOpReadBatch  = "read.batch"
	fsOpWriteBatch = "write.batch"
	// fsBatchMax bounds the content one batch may carry, so a peer cannot
	// make the daemon hold more than a couple of chunks at once.
	fsBatchMax = 2 << 20
)

// fsStreamMessage is an FSRequest with the optional fields of the batch
// operations. Unknown fields are ignored, which is what keeps the old
// single-request format valid.
type fsStreamMessage struct {
	FSRequest
	Ranges []fsRange `json:"ranges,omitempty"`
	Writes []fsWrite `json:"writes,omitempty"`
}

// fsRange is one read of a batch: length bytes from offset.
type fsRange struct {
	Offset int64 `json:"offset"`
	Length int   `json:"length"`
}

// fsWrite is one write of a batch: data at offset.
type fsWrite struct {
	Offset int64  `json:"offset"`
	Data   []byte `json:"data"`
}

// fsReaders reuses the buffered reader of a stream: every fs.v1 stream would
// otherwise allocate 64 KiB for the lifetime of one connection.
var fsReaders = sync.Pool{New: func() any { return bufio.NewReaderSize(emptyReader{}, 64<<10) }}

// fsLineKeep is the largest request line a stream keeps between requests. A
// one-off huge write should not pin its buffer for the life of the stream.
const fsLineKeep = 1 << 20

// fsLines reuses the request-line buffer across streams. It starts empty and
// keeps whatever a stream grew: a small request stays small, a 512 KiB write
// (about 700 KiB of base64 JSON) pays for its buffer once per process instead
// of once per connection.
var fsLines = sync.Pool{New: func() any { return new([]byte) }}

// registerFSStream makes the file service reachable on a mux. The service is
// authorized by the same policy as the packet path: serveFS applies file
// access, per-device settings, shares and protected paths to every request.
func (c *Core) registerFSStream(l *link.Link, m *stream.Mux) error {
	return m.Handle(fsService, func(ctx context.Context, s stream.Stream) error {
		return c.serveFSStream(ctx, l, s)
	})
}

// serveFSStream reads requests from a stream until the client closes its
// write side, and answers each with one result.
func (c *Core) serveFSStream(ctx context.Context, l *link.Link, s stream.Stream) error {
	br := fsReaders.Get().(*bufio.Reader)
	br.Reset(s)
	defer func() {
		br.Reset(emptyReader{}) // drop the stream, keep the buffer
		fsReaders.Put(br)
	}()
	lineBuf := fsLines.Get().(*[]byte)
	line := (*lineBuf)[:0]
	defer func() {
		// Keep the buffer for the next stream unless one request made it
		// bigger than fsLineKeep. A failed read may have dropped the slice; the
		// pool entry still holds the previous one.
		if cap(line) > fsLineKeep {
			return
		}
		if cap(line) > 0 {
			*lineBuf = line
		}
		fsLines.Put(lineBuf)
	}()
	enc := json.NewEncoder(s)
	peer := ""
	if l != nil {
		peer = l.Peer.DeviceID
	}
	for {
		var err error
		line, err = readStreamLineInto(br, maxStreamHeader, line)
		if errors.Is(err, io.EOF) {
			if len(line) == 0 {
				return nil
			}
			return io.ErrUnexpectedEOF
		}
		if err != nil {
			return err
		}
		var msg fsStreamMessage
		if err := json.Unmarshal(line, &msg); err != nil {
			return fmt.Errorf("fs stream: decode request: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		start := time.Now()
		res := c.fsStreamRequest(ctx, l, msg)
		if err := enc.Encode(res); err != nil {
			return err
		}
		// The answer is out, so its size and the time it took are a real
		// sample of what this peer costs. Nothing is sent to the peer.
		peerTransportStats.Observe(peer, len(line)+len(res.Data), time.Since(start))
		if cap(line) > fsLineKeep {
			line = nil
		}
	}
}

// fsStreamRequest carries out one request of a stream client and always
// answers with the request id, so the client can match it.
func (c *Core) fsStreamRequest(ctx context.Context, l *link.Link, msg fsStreamMessage) FSResult {
	req := msg.FSRequest
	switch req.Op {
	case fsOpReadBatch:
		return c.fsReadBatch(ctx, l, req, msg.Ranges)
	case fsOpWriteBatch:
		return c.fsWriteBatch(ctx, l, req, msg.Writes)
	}
	if supported, known := fsStreamOps[req.Op]; known && !supported {
		return FSResult{ID: req.ID, Error: "operation is not available over fs.v1; use read and write"}
	}
	// A read without a length asks for the default chunk. The measured
	// throughput of this peer picks it inside the one-chunk ceiling of
	// Service.Read, so a slow link carries less per request and stays
	// responsive to cancels.
	if req.Op == "read" && req.Length <= 0 && l != nil {
		req.Length = peerTransportStats.SuggestedChunk(l.Peer.DeviceID, MinTransferChunk, vfs.DefaultChunk)
	}
	res, err := c.serveFS(ctx, l, req, false)
	res.ID = req.ID
	if err != nil {
		return FSResult{ID: req.ID, Error: err.Error()}
	}
	if res.Entries == nil {
		res.Entries = []FSEntry{}
	}
	return res
}

// fsReadBatch answers several ranges of one file in one result. The ranges
// are read in order and glued together; a short read ends the batch, since the
// rest is past the end of the file.
func (c *Core) fsReadBatch(ctx context.Context, l *link.Link, req FSRequest, ranges []fsRange) FSResult {
	if len(ranges) == 0 {
		return FSResult{ID: req.ID, Error: "a read batch needs at least one range"}
	}
	total := 0
	for _, r := range ranges {
		if r.Length <= 0 {
			return FSResult{ID: req.ID, Error: "every range needs a positive length"}
		}
		if r.Length > fsBatchMax-total {
			return FSResult{ID: req.ID, Error: fmt.Sprintf("a read batch carries at most %d bytes", fsBatchMax)}
		}
		total += r.Length
	}
	data := make([]byte, 0, total)
	for _, r := range ranges {
		res, err := c.serveFS(ctx, l, FSRequest{Op: "read", Path: req.Path, Offset: r.Offset, Length: r.Length}, false)
		if err != nil {
			return FSResult{ID: req.ID, Error: err.Error()}
		}
		data = append(data, res.Data...)
		if len(res.Data) < r.Length {
			break
		}
	}
	return FSResult{ID: req.ID, Data: data}
}

// fsWriteBatch writes several ranges of one file in order. It stops at the
// first refusal, so a denied range leaves the earlier ones written, exactly
// like a client sending them one by one.
func (c *Core) fsWriteBatch(ctx context.Context, l *link.Link, req FSRequest, writes []fsWrite) FSResult {
	if len(writes) == 0 {
		return FSResult{ID: req.ID, Error: "a write batch needs at least one range"}
	}
	total := 0
	for _, w := range writes {
		total += len(w.Data)
		if total > fsBatchMax {
			return FSResult{ID: req.ID, Error: fmt.Sprintf("a write batch carries at most %d bytes", fsBatchMax)}
		}
	}
	for _, w := range writes {
		if _, err := c.serveFS(ctx, l, FSRequest{Op: "write", Path: req.Path, Offset: w.Offset, Data: w.Data}, false); err != nil {
			return FSResult{ID: req.ID, Error: err.Error()}
		}
	}
	return FSResult{ID: req.ID}
}

// SuggestedReadChunk is the chunk size the server would use for a default
// read from a peer right now. The daemon exposes it for diagnostics.
func SuggestedReadChunk(peer string) int {
	return peerTransportStats.SuggestedChunk(peer, MinTransferChunk, vfs.DefaultChunk)
}
