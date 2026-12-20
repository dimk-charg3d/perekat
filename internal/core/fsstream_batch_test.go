package core

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/link"
	"github.com/charg3d/perekat/internal/protocol"
	"github.com/charg3d/perekat/internal/vfs"
)

// fsStreamExchange sends one request through the fs.v1 loop and decodes the
// single answer.
func fsStreamExchange(t *testing.T, c *Core, l *link.Link, req fsStreamMessage) FSResult {
	t.Helper()
	line, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	s := &benchStream{in: bytes.NewReader(append(line, '\n'))}
	if err := c.serveFSStream(context.Background(), l, s); err != nil {
		t.Fatalf("serveFSStream: %v", err)
	}
	var res FSResult
	if err := json.Unmarshal(bytes.TrimSpace(s.out.Bytes()), &res); err != nil {
		t.Fatalf("decode answer %q: %v", s.out.Bytes(), err)
	}
	return res
}

func writeBenchFile(t *testing.T, content []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "data.bin")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestFSStreamReadBatch(t *testing.T) {
	c := newTestCore(t)
	path := writeBenchFile(t, []byte("0123456789abcdef"))
	res := fsStreamExchange(t, c, nil, fsStreamMessage{
		FSRequest: FSRequest{ID: "b1", Op: fsOpReadBatch, Path: path},
		Ranges:    []fsRange{{Offset: 0, Length: 4}, {Offset: 8, Length: 4}},
	})
	if res.ID != "b1" || res.Error != "" {
		t.Fatalf("read batch = %#v", res)
	}
	if string(res.Data) != "012389ab" {
		t.Fatalf("read batch data = %q", res.Data)
	}

	// The last range runs past the end: it returns what is there and stops.
	res = fsStreamExchange(t, c, nil, fsStreamMessage{
		FSRequest: FSRequest{ID: "b2", Op: fsOpReadBatch, Path: path},
		Ranges:    []fsRange{{Offset: 14, Length: 4}, {Offset: 0, Length: 4}},
	})
	if res.Error != "" || string(res.Data) != "ef" {
		t.Fatalf("short read batch = %#v", res)
	}
}

func TestFSStreamReadBatchHonoursPolicy(t *testing.T) {
	c := newTestCore(t)
	c.settingsMu.Lock()
	c.stored.FileAccessOff = true
	c.settingsMu.Unlock()
	path := writeBenchFile(t, []byte("secret"))
	res := fsStreamExchange(t, c, nil, fsStreamMessage{
		FSRequest: FSRequest{ID: "b1", Op: fsOpReadBatch, Path: path},
		Ranges:    []fsRange{{Offset: 0, Length: 4}},
	})
	if res.Error == "" {
		t.Fatalf("read batch was allowed with file access off: %#v", res)
	}
}

func TestFSStreamWriteBatch(t *testing.T) {
	c := newTestCore(t)
	path := writeBenchFile(t, make([]byte, 16))
	res := fsStreamExchange(t, c, nil, fsStreamMessage{
		FSRequest: FSRequest{ID: "w1", Op: fsOpWriteBatch, Path: path},
		Writes:    []fsWrite{{Offset: 0, Data: []byte("hello")}, {Offset: 10, Data: []byte("world")}},
	})
	if res.ID != "w1" || res.Error != "" {
		t.Fatalf("write batch = %#v", res)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := append([]byte("hello"), make([]byte, 5)...)
	want = append(want, []byte("world")...)
	want = append(want, 0) // the rest of the 16-byte file is untouched
	if !bytes.Equal(got, want) {
		t.Fatalf("file = %q, want %q", got, want)
	}
}

func TestFSStreamBatchRefusals(t *testing.T) {
	c := newTestCore(t)
	path := writeBenchFile(t, []byte("data"))
	cases := []struct {
		name string
		req  fsStreamMessage
		hint string
	}{
		{
			name: "empty read batch",
			req:  fsStreamMessage{FSRequest: FSRequest{Op: fsOpReadBatch, Path: path}},
			hint: "at least one range",
		},
		{
			name: "zero length",
			req: fsStreamMessage{
				FSRequest: FSRequest{Op: fsOpReadBatch, Path: path},
				Ranges:    []fsRange{{Offset: 0, Length: 0}},
			},
			hint: "positive length",
		},
		{
			name: "read batch too large",
			req: fsStreamMessage{
				FSRequest: FSRequest{Op: fsOpReadBatch, Path: path},
				Ranges:    []fsRange{{Offset: 0, Length: fsBatchMax}, {Offset: 0, Length: 1}},
			},
			hint: "at most",
		},
		{
			name: "write batch too large",
			req: fsStreamMessage{
				FSRequest: FSRequest{Op: fsOpWriteBatch, Path: path},
				Writes:    []fsWrite{{Data: make([]byte, fsBatchMax+1)}},
			},
			hint: "at most",
		},
		{
			name: "empty write batch",
			req:  fsStreamMessage{FSRequest: FSRequest{Op: fsOpWriteBatch, Path: path}},
			hint: "at least one range",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := fsStreamExchange(t, c, nil, tc.req)
			if !strings.Contains(res.Error, tc.hint) {
				t.Fatalf("error = %q, want it to mention %q", res.Error, tc.hint)
			}
		})
	}
}

func TestFSStreamUnknownOpStillRefused(t *testing.T) {
	c := newTestCore(t)
	path := writeBenchFile(t, []byte("data"))
	res := fsStreamExchange(t, c, nil, fsStreamMessage{FSRequest: FSRequest{ID: "1", Op: "nonsense", Path: path}})
	if !strings.Contains(res.Error, "unknown file operation") {
		t.Fatalf("error = %q", res.Error)
	}
	// An older peer is what the batch fallback depends on: it must answer
	// with an ordinary error, not break the stream.
	res = fsStreamExchange(t, c, nil, fsStreamMessage{FSRequest: FSRequest{ID: "2", Op: fsOpReadBatch, Path: "/"}, Ranges: []fsRange{{Length: 1}}})
	if res.Error == "" {
		t.Fatal("reading a root folder as a batch succeeded")
	}
}

func TestFSStreamReadUsesSuggestedChunk(t *testing.T) {
	peerTransportStats.Reset()
	t.Cleanup(peerTransportStats.Reset)
	const fast, slow = "peer-fast", "peer-slow"
	for i := 0; i < 8; i++ {
		peerTransportStats.Observe(fast, 1<<20, 100*time.Millisecond)
		peerTransportStats.Observe(slow, 16<<10, time.Second)
	}
	if got := SuggestedReadChunk(fast); got != vfs.DefaultChunk {
		t.Fatalf("fast peer chunk = %d, want the one-chunk ceiling %d", got, vfs.DefaultChunk)
	}
	if got := SuggestedReadChunk(slow); got != MinTransferChunk {
		t.Fatalf("slow peer chunk = %d, want %d", got, MinTransferChunk)
	}
	c := newTestCore(t)
	path := writeBenchFile(t, make([]byte, 3<<20))
	slowLink := &link.Link{Peer: protocol.Identity{DeviceID: slow}}
	// No length: the server picks the measured chunk.
	res := fsStreamExchange(t, c, slowLink, fsStreamMessage{FSRequest: FSRequest{ID: "1", Op: "read", Path: path}})
	if res.Error != "" {
		t.Fatalf("read = %#v", res)
	}
	if len(res.Data) != MinTransferChunk {
		t.Fatalf("read %d bytes, want the suggested %d", len(res.Data), MinTransferChunk)
	}
	// An explicit length is respected.
	res = fsStreamExchange(t, c, slowLink, fsStreamMessage{FSRequest: FSRequest{ID: "2", Op: "read", Path: path, Length: 4096}})
	if len(res.Data) != 4096 {
		t.Fatalf("explicit read = %d bytes", len(res.Data))
	}
}

// TestFSStreamReusesReaderBuffer guards the pool: serving a stream must not
// allocate a fresh 64 KiB reader each time. TotalAlloc counts every byte ever
// allocated, so a lost buffer shows up even after the garbage collector runs.
func TestFSStreamReusesReaderBuffer(t *testing.T) {
	c := newTestCore(t)
	dir := t.TempDir()
	line := []byte(`{"id":"1","op":"list","path":"` + dir + `"}` + "\n")
	run := func() {
		s := &benchStream{in: bytes.NewReader(line)}
		if err := c.serveFSStream(context.Background(), nil, s); err != nil {
			t.Fatal(err)
		}
	}
	run() // fill the pool once
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	const rounds = 50
	for i := 0; i < rounds; i++ {
		run()
	}
	runtime.ReadMemStats(&after)
	perRun := (after.TotalAlloc - before.TotalAlloc) / rounds
	// A fresh 64 KiB reader per stream would put this well above the bound.
	if perRun > 32<<10 {
		t.Fatalf("%d bytes allocated per stream, want the reader buffer reused", perRun)
	}
}

func TestReadStreamLineIntoReusesBuffer(t *testing.T) {
	br := bufio.NewReaderSize(strings.NewReader("one\ntwo\n"), 64<<10)
	first, err := readStreamLineInto(br, 32, nil)
	if err != nil || string(first) != "one\n" {
		t.Fatalf("first line = %q, %v", first, err)
	}
	second, err := readStreamLineInto(br, 32, first)
	if err != nil || string(second) != "two\n" {
		t.Fatalf("second line = %q, %v", second, err)
	}
	if &first[0] != &second[0] {
		t.Fatal("the line buffer was not reused")
	}
}
