package core

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/charg3d/perekat/internal/identity"
	"github.com/charg3d/perekat/internal/link"
	"github.com/charg3d/perekat/internal/protocol"
	"github.com/charg3d/perekat/internal/trust"
)

// benchStream is a duplex in-memory stream: requests come from in, answers are
// collected in out. bytes.Buffer alone cannot serve both directions because
// serveFSStream writes its answers into the same stream it reads requests from.
type benchStream struct {
	in  io.Reader
	out bytes.Buffer
}

func (b *benchStream) Read(p []byte) (int, error)  { return b.in.Read(p) }
func (b *benchStream) Write(p []byte) (int, error) { return b.out.Write(p) }
func (b *benchStream) Close() error                { return nil }
func (b *benchStream) Context() context.Context    { return context.Background() }
func (b *benchStream) ID() uint64                  { return 1 }
func (b *benchStream) Service() string             { return fsService }
func (b *benchStream) Reset(error) error           { return nil }
func (b *benchStream) CloseWrite() error           { return nil }

// discardStream is a benchStream whose answers are dropped instead of kept in
// a growing buffer: a benchmark measures the server, not the collection of its
// output, and the buffer otherwise dominates the allocation profile.
type discardStream struct{ *benchStream }

func (d discardStream) Write(p []byte) (int, error) { return len(p), nil }

// newBenchCore builds a Core for benchmarks. It mirrors newTestCore, which
// takes a *testing.T and cannot be reused from a benchmark.
func newBenchCore(b *testing.B) *Core {
	b.Helper()
	dir := b.TempDir()
	cert, err := identity.LoadOrCreateCert(b.TempDir(), testDeviceID)
	if err != nil {
		b.Fatalf("certificate: %v", err)
	}
	store, err := trust.Open(filepath.Join(dir, "paired.json"))
	if err != nil {
		b.Fatalf("trust store: %v", err)
	}
	c, err := New(slog.New(slog.NewTextHandler(io.Discard, nil)), link.Config{
		Self: protocol.Identity{
			DeviceID:             testDeviceID,
			DeviceName:           "bench-device",
			DeviceType:           "desktop",
			ProtocolVersion:      protocol.Version,
			IncomingCapabilities: protocol.Capabilities,
			OutgoingCapabilities: protocol.Capabilities,
		},
		Cert: cert,
	}, store, dir)
	if err != nil {
		b.Fatalf("new core: %v", err)
	}
	b.Cleanup(c.Close)
	return c
}

// repeatReader replays the same bytes forever, so a benchmark of the line
// reader does not have to keep b.N copies of the line in memory.
type repeatReader struct {
	data []byte
	off  int
}

func (r *repeatReader) Read(p []byte) (int, error) {
	n := copy(p, r.data[r.off:])
	r.off += n
	if r.off == len(r.data) {
		r.off = 0
	}
	return n, nil
}

// BenchmarkReadStreamLine measures how a request line of a given size is
// assembled by the fs.v1 loop before it can be decoded.
func BenchmarkReadStreamLine(b *testing.B) {
	for _, size := range []int{128, 8 << 10, 512 << 10} {
		line := append(bytes.Repeat([]byte("x"), size-1), '\n')
		b.Run(sizeName(size), func(b *testing.B) {
			br := bufio.NewReaderSize(&repeatReader{data: line}, 64<<10)
			b.SetBytes(int64(size))
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				if _, err := readStreamLine(br, maxStreamHeader); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkFSStreamRead measures one read request through the whole fs.v1
// loop: decode the request, read the file, encode the answer.
func BenchmarkFSStreamRead(b *testing.B) {
	c := newBenchCore(b)
	path := filepath.Join(b.TempDir(), "data.bin")
	if err := os.WriteFile(path, make([]byte, 512<<10), 0o600); err != nil {
		b.Fatal(err)
	}
	for _, length := range []int{64 << 10, 512 << 10} {
		line, err := json.Marshal(FSRequest{ID: "1", Op: "read", Path: path, Length: length})
		if err != nil {
			b.Fatal(err)
		}
		line = append(line, '\n')
		b.Run(sizeName(length), func(b *testing.B) {
			b.SetBytes(int64(length))
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				s := discardStream{&benchStream{in: bytes.NewReader(line)}}
				if err := c.serveFSStream(context.Background(), nil, s); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkFSStreamWrite measures one write request of a chunk through the
// same loop, including the base64 decode of the payload.
func BenchmarkFSStreamWrite(b *testing.B) {
	c := newBenchCore(b)
	path := filepath.Join(b.TempDir(), "data.bin")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		b.Fatal(err)
	}
	data := make([]byte, 512<<10)
	for i := range data {
		data[i] = byte(i)
	}
	line, err := json.Marshal(FSRequest{ID: "1", Op: "write", Path: path, Data: data})
	if err != nil {
		b.Fatal(err)
	}
	line = append(line, '\n')
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		s := discardStream{&benchStream{in: bytes.NewReader(line)}}
		if err := c.serveFSStream(context.Background(), nil, s); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkFSResultEncode measures the answer side: a chunk of file content
// marshalled as JSON, which is where base64 and escaping happen.
func BenchmarkFSResultEncode(b *testing.B) {
	data := make([]byte, 512<<10)
	for i := range data {
		data[i] = byte(i)
	}
	res := FSResult{ID: "1", Data: data}
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if err := json.NewEncoder(io.Discard).Encode(res); err != nil {
			b.Fatal(err)
		}
	}
}

func sizeName(n int) string {
	switch {
	case n >= 1<<20:
		return strconv.Itoa(n>>20) + "MiB"
	case n >= 1<<10:
		return strconv.Itoa(n>>10) + "KiB"
	default:
		return strconv.Itoa(n) + "B"
	}
}
