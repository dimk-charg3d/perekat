package core

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/charg3d/perekat/internal/link"
	"github.com/charg3d/perekat/internal/stream"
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
	br := bufio.NewReaderSize(s, 64<<10)
	enc := json.NewEncoder(s)
	for {
		line, err := readStreamLine(br, maxStreamHeader)
		if errors.Is(err, io.EOF) {
			if len(line) == 0 {
				return nil
			}
			return io.ErrUnexpectedEOF
		}
		if err != nil {
			return err
		}
		var req FSRequest
		if err := json.Unmarshal(line, &req); err != nil {
			return fmt.Errorf("fs stream: decode request: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		res := c.fsStreamRequest(ctx, l, req)
		if err := enc.Encode(res); err != nil {
			return err
		}
	}
}

// fsStreamRequest carries out one request of a stream client and always
// answers with the request id, so the client can match it.
func (c *Core) fsStreamRequest(ctx context.Context, l *link.Link, req FSRequest) FSResult {
	if supported, known := fsStreamOps[req.Op]; known && !supported {
		return FSResult{ID: req.ID, Error: "operation is not available over fs.v1; use read and write"}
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
