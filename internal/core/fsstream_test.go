package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/stream"
)

// openFSStream opens the file service from a to b and returns the stream.
func openFSStream(t *testing.T, a, b *Core) stream.Stream {
	t.Helper()
	m := muxOf(t, a, b.Self().DeviceID)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	s, err := m.Open(ctx, stream.OpenOptions{Service: fsService})
	if err != nil {
		t.Fatalf("open fs stream: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// roundTrip sends one request and decodes the answer.
func roundTrip(t *testing.T, s stream.Stream, req FSRequest) FSResult {
	t.Helper()
	if err := json.NewEncoder(s).Encode(req); err != nil {
		t.Fatalf("send request: %v", err)
	}
	var res FSResult
	if err := json.NewDecoder(s).Decode(&res); err != nil {
		t.Fatalf("read result: %v", err)
	}
	return res
}

func TestFSStreamListAndRead(t *testing.T) {
	a := newTestCoreID(t, "aaaaaaaa_aaaa_4aaa_aaaa_aaaaaaaaaaaa")
	b := newTestCoreID(t, "bbbbbbbb_bbbb_4bbb_bbbb_bbbbbbbbbbbb")
	pairCores(t, a, b)
	connectCores(t, a, b)

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte("привет"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := openFSStream(t, a, b)

	res := roundTrip(t, s, FSRequest{ID: "1", Op: "list", Path: dir})
	if res.ID != "1" || res.Error != "" {
		t.Fatalf("list result = %#v", res)
	}
	var names []string
	for _, e := range res.Entries {
		names = append(names, e.Name)
	}
	if len(names) != 1 || names[0] != "note.txt" {
		t.Fatalf("entries = %v", names)
	}

	res = roundTrip(t, s, FSRequest{ID: "2", Op: "read", Path: filepath.Join(dir, "note.txt"), Length: 64})
	if res.Error != "" || string(res.Data) != "привет" {
		t.Fatalf("read result = %#v, data %q", res, res.Data)
	}
}

func TestFSStreamHonoursPolicy(t *testing.T) {
	a := newTestCoreID(t, "aaaaaaaa_aaaa_4aaa_aaaa_aaaaaaaaaaaa")
	b := newTestCoreID(t, "bbbbbbbb_bbbb_4bbb_bbbb_bbbbbbbbbbbb")
	pairCores(t, a, b)
	connectCores(t, a, b)

	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("no home directory: %v", err)
	}
	s := openFSStream(t, a, b)

	// The home folder is readable but never removable.
	res := roundTrip(t, s, FSRequest{ID: "1", Op: "purge", Path: home})
	if res.Error == "" {
		t.Fatalf("purge of the home folder was allowed: %#v", res)
	}

	// A file operation that needs a side connection is refused with a hint.
	res = roundTrip(t, s, FSRequest{ID: "2", Op: "send", Path: filepath.Join(home, "x")})
	if res.Error == "" {
		t.Fatalf("send over fs.v1 was allowed: %#v", res)
	}
}

func TestFSStreamRespectsFileAccessOff(t *testing.T) {
	a := newTestCoreID(t, "aaaaaaaa_aaaa_4aaa_aaaa_aaaaaaaaaaaa")
	b := newTestCoreID(t, "bbbbbbbb_bbbb_4bbb_bbbb_bbbbbbbbbbbb")
	pairCores(t, a, b)
	connectCores(t, a, b)

	b.settingsMu.Lock()
	b.stored.FileAccessOff = true
	b.settingsMu.Unlock()

	dir := t.TempDir()
	s := openFSStream(t, a, b)
	res := roundTrip(t, s, FSRequest{ID: "1", Op: "list", Path: dir})
	if res.Error == "" {
		t.Fatalf("listing was allowed with file access off: %#v", res)
	}
}

func TestFSStreamRejectsOversizedRequest(t *testing.T) {
	c := newTestCore(t)
	s := &bufferStream{}
	s.WriteString(strings.Repeat("x", maxStreamHeader+1))
	if err := c.serveFSStream(context.Background(), nil, s); !errors.Is(err, errStreamHeaderTooLarge) {
		t.Fatalf("serveFSStream = %v, want errStreamHeaderTooLarge", err)
	}
}

func TestFSStreamRejectsBrokenRequest(t *testing.T) {
	c := newTestCore(t)
	s := &bufferStream{}
	s.WriteString(`{"op":"list"` + "\n")
	if err := c.serveFSStream(context.Background(), nil, s); err == nil {
		t.Fatal("a broken request was accepted")
	}
}
