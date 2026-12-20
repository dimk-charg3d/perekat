package qa

// The soak test is long and is not part of the normal suite. It runs only when
// PEREKAT_SOAK is set:
//
//	PEREKAT_SOAK=1 PEREKAT_SOAK_DURATION=15m go test ./internal/qa -run TestSoak -count=1 -v -timeout 25m
//
// It hammers the local hot paths and one MCP session for the whole duration
// and samples goroutines, file descriptors, heap and RSS, so a leak shows up
// as a trend instead of a guess.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/core"
	"github.com/charg3d/perekat/internal/macros"
	"github.com/charg3d/perekat/internal/protocol"
	"github.com/charg3d/perekat/internal/screen"
)

// soakSample is one measurement of the process.
type soakSample struct {
	at         time.Duration
	cycles     int
	goroutines int
	fds        int
	heapAlloc  uint64
	heapInUse  uint64
	heapObject uint64
	rss        uint64
}

func (s soakSample) String() string {
	return fmt.Sprintf("t=%s cycles=%d goroutines=%d fds=%d heap=%s inuse=%s objects=%d rss=%s",
		s.at.Round(time.Second), s.cycles, s.goroutines, s.fds,
		bytesString(s.heapAlloc), bytesString(s.heapInUse), s.heapObject, bytesString(s.rss))
}

func bytesString(n uint64) string {
	return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
}

// soakDuration reads the run time from the environment; zero means skip.
func soakDuration(t *testing.T) time.Duration {
	t.Helper()
	if os.Getenv("PEREKAT_SOAK") == "" || testing.Short() {
		return 0
	}
	raw := os.Getenv("PEREKAT_SOAK_DURATION")
	if raw == "" {
		return 15 * time.Minute
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < time.Second {
		t.Fatalf("PEREKAT_SOAK_DURATION = %q", raw)
	}
	return d
}

// countFDs is how many file descriptors this process has open.
func countFDs() int {
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return -1
	}
	return len(entries)
}

// rssBytes is the resident set size from /proc/self/statm.
func rssBytes() uint64 {
	data, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(data))
	if len(fields) < 2 {
		return 0
	}
	pages, err := strconv.ParseUint(fields[1], 10, 64)
	if err != nil {
		return 0
	}
	return pages * uint64(os.Getpagesize())
}

// takeSample measures the process now. cycles is the work done so far.
func takeSample(start time.Time, cycles int) soakSample {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	return soakSample{
		at:         time.Since(start),
		cycles:     cycles,
		goroutines: runtime.NumGoroutine(),
		fds:        countFDs(),
		heapAlloc:  mem.HeapAlloc,
		heapInUse:  mem.HeapInuse,
		heapObject: mem.HeapObjects,
		rss:        rssBytes(),
	}
}

// TestSoak is the 15-20 minute run: many cycles of encoding, tree and macro
// parsing, packet decoding, input handling and MCP requests, sampled for
// goroutines, descriptors, heap and RSS. It fails on leaked goroutines or
// descriptors, and reports (does not fail on) heap and RSS, which move with
// caches and the allocator.
func TestSoak(t *testing.T) {
	duration := soakDuration(t)
	if duration == 0 {
		t.Skip("set PEREKAT_SOAK=1 to run the soak")
	}

	addr, token := startMCPHTTP(t)
	client := &http.Client{Timeout: 10 * time.Second}
	session, version, err := mcpHandshakeClient(client, addr, token)
	if err != nil {
		t.Fatal(err)
	}

	picture := makePNG(320, 180)
	tree := []byte(`<hierarchy rotation="0"><node package="com.example.chat" bounds="[0,0][1080,2400]">` +
		`<node password="true" bounds="[20,300][1000,400]"/><node text="hi" bounds="[0,0][100,50]"/></node></hierarchy>`)
	jsonTree := []byte(`{"package":"com.example.chat","children":[{"password":true,"bounds":[1,2,30,40]},{"bounds":[0,0,5,5]}]}`)
	macro := []byte("name: soak\nsteps:\n  - op: tap\n    x: 1\n    y: 2\n  - op: wait_for_text\n    text: Ready\n    timeout_ms: 1000\n")
	packet := []byte(`{"id":"1","type":"kdeconnect.ping","body":{}}`)
	inputLine := `{"op":"tap","x":10,"y":20}` + "\n"
	mcpBody := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)

	allow := func(context.Context, core.InputRequest) error { return nil }
	inject := func(context.Context, core.InputRequest) (json.RawMessage, error) {
		return json.RawMessage(`{"ok":true}`), nil
	}
	handler := core.InputHandler(allow, inject)

	start := time.Now()
	deadline := start.Add(duration)
	nextSample := start.Add(10 * time.Second)
	lastMCP := time.Time{}
	cycles := 0
	var samples []soakSample
	mcpRequests := 0
	for time.Now().Before(deadline) {
		// Encoding a real picture is the most expensive of these, so it is
		// the one that would show a per-call leak fastest.
		_, _, _, _ = core.EncodeScreen(picture, 320, 180, 1<<20, "jpeg", 70)
		_, _, _, _ = core.EncodeScreen(picture, 320, 180, 1<<20, "png", 0)
		_, _ = screen.ParseUITree(tree)
		_, _ = screen.ParseUITree(jsonTree)
		_, _ = macros.Parse(macro)
		_, _ = protocol.Decode(packet)
		s := newTestStream(context.Background(), inputLine)
		_ = handler(context.Background(), s)

		// The MCP session is rate limited to 20 requests a second; one every
		// 50 ms is exactly at the limit and stays useful.
		if time.Since(lastMCP) >= 50*time.Millisecond {
			status, err := mcpPost(client, addr, token, session, version, mcpBody)
			if err != nil || status == http.StatusNotFound {
				session, version, err = mcpHandshakeClient(client, addr, token)
				if err != nil {
					t.Fatalf("re-handshake: %v", err)
				}
			}
			mcpRequests++
			lastMCP = time.Now()
		}
		cycles++

		if time.Now().After(nextSample) {
			sample := takeSample(start, cycles)
			samples = append(samples, sample)
			t.Logf("sample %s", sample)
			nextSample = nextSample.Add(10 * time.Second)
		}
	}

	// Let in-flight requests settle, then measure the final state.
	time.Sleep(time.Second)
	runtime.GC()
	time.Sleep(500 * time.Millisecond)
	runtime.GC()
	final := takeSample(start, cycles)
	t.Logf("final  %s", final)

	// The baseline is the first sample: the warmup (server, HTTP client,
	// pools) is already done by then.
	if len(samples) == 0 {
		t.Fatal("the soak was too short to sample")
	}
	base := samples[0]
	t.Logf("baseline %s", base)
	t.Logf("%d cycles, %d MCP requests, %d samples in %s", cycles, mcpRequests, len(samples), duration)

	if delta := final.goroutines - base.goroutines; delta > 8 {
		t.Errorf("goroutines grew by %d: %d -> %d (leak?)", delta, base.goroutines, final.goroutines)
	}
	if final.fds >= 0 && base.fds >= 0 {
		if delta := final.fds - base.fds; delta > 8 {
			t.Errorf("file descriptors grew by %d: %d -> %d (leak?)", delta, base.fds, final.fds)
		}
	}
	// Heap is reported, and only a clear, large leak fails: after two GCs a
	// live-set that tripled and grew by more than 64 MiB is not a cache.
	if final.heapAlloc > base.heapAlloc*3 && final.heapAlloc > base.heapAlloc+64<<20 {
		t.Errorf("heap grew from %s to %s after GC (leak?)", bytesString(base.heapAlloc), bytesString(final.heapAlloc))
	}
	t.Logf("trend: goroutines %+d, fds %+d, heap %+d MiB, rss %+d MiB",
		final.goroutines-base.goroutines, final.fds-base.fds,
		int64(final.heapAlloc-base.heapAlloc)>>20, int64(final.rss-base.rss)>>20)
}
