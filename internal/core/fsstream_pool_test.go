package core

import (
	"bytes"
	"context"
	"runtime"
	"strings"
	"testing"
)

// TestFSStreamReusesLineBuffer guards the request-line pool: a stream with a
// large request must give its buffer back, so the next stream does not grow one
// from zero. TotalAlloc counts every byte ever allocated, so a buffer that is
// dropped instead of returned shows up even after the garbage collector runs.
func TestFSStreamReusesLineBuffer(t *testing.T) {
	if raceDetector {
		t.Skip("allocation budgets are not meaningful under the race detector")
	}
	c := newTestCore(t)
	dir := t.TempDir()
	// An unknown field makes the line large without making the request do any
	// work: json.Unmarshal skips it.
	line := []byte(`{"id":"1","op":"stat","path":"` + dir + `","pad":"` + strings.Repeat("x", 256<<10) + `"}` + "\n")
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
	const rounds = 20
	for i := 0; i < rounds; i++ {
		run()
	}
	runtime.ReadMemStats(&after)
	perRun := (after.TotalAlloc - before.TotalAlloc) / rounds
	// Growing a 256 KiB line from zero would be several times the line size.
	if perRun > 128<<10 {
		t.Fatalf("%d bytes allocated per stream, want the line buffer reused", perRun)
	}
}
