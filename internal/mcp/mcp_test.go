package mcp

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type fakeDaemon struct {
	devices []Device
	listing Listing
	chunk   Chunk
	entries []Entry
	clips   []Clip
	err     error

	gotMaxBytes int64
	gotLimit    int
}

func (f *fakeDaemon) Devices(context.Context) ([]Device, error) { return f.devices, f.err }
func (f *fakeDaemon) List(context.Context, string, string) (Listing, error) {
	return f.listing, f.err
}
func (f *fakeDaemon) Read(_ context.Context, _, _ string, maxBytes int64) (Chunk, error) {
	f.gotMaxBytes = maxBytes
	return f.chunk, f.err
}
func (f *fakeDaemon) Search(_ context.Context, _, _, _ string, limit int) ([]Entry, error) {
	f.gotLimit = limit
	return f.entries, f.err
}
func (f *fakeDaemon) Clips(_ context.Context, limit int) ([]Clip, error) {
	f.gotLimit = limit
	return f.clips, f.err
}

func TestDevicesList(t *testing.T) {
	f := &fakeDaemon{devices: []Device{{ID: "a", Name: "laptop"}, {ID: "b", Name: "phone"}}}
	_, out, err := New(f).devicesList(context.Background(), nil, noInput{})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Devices) != 2 || out.Devices[1].Name != "phone" {
		t.Fatalf("devices = %+v", out.Devices)
	}
}

func TestReadText(t *testing.T) {
	f := &fakeDaemon{chunk: Chunk{Data: []byte("hello"), Truncated: true}}
	_, out, err := New(f).fsRead(context.Background(), nil, readIn{Device: "d", Path: "/a.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Text != "hello" || out.Bytes != 5 || !out.Truncated || out.Note != "" {
		t.Fatalf("out = %+v", out)
	}
}

func TestReadBinaryIsNotShown(t *testing.T) {
	f := &fakeDaemon{chunk: Chunk{Data: []byte{0, 1, 2, 0xff}}}
	_, out, err := New(f).fsRead(context.Background(), nil, readIn{Device: "d", Path: "/a.bin"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Text != "" || out.Note == "" || out.Bytes != 4 {
		t.Fatalf("out = %+v", out)
	}
}

func TestReadClampsMaxBytes(t *testing.T) {
	f := &fakeDaemon{}
	s := New(f)
	if _, _, err := s.fsRead(context.Background(), nil, readIn{Device: "d", Path: "/a", MaxBytes: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	if f.gotMaxBytes != maxReadBytes {
		t.Fatalf("maxBytes = %d, want %d", f.gotMaxBytes, maxReadBytes)
	}
	if _, _, err := s.fsRead(context.Background(), nil, readIn{Device: "d", Path: "/a"}); err != nil {
		t.Fatal(err)
	}
	if f.gotMaxBytes != defaultReadBytes {
		t.Fatalf("default maxBytes = %d, want %d", f.gotMaxBytes, defaultReadBytes)
	}
}

func TestSearchClampsLimit(t *testing.T) {
	f := &fakeDaemon{entries: []Entry{{Name: "x"}}}
	s := New(f)
	if _, _, err := s.fsSearch(context.Background(), nil, searchIn{Device: "d", Path: "/", Query: "x", Limit: 10000}); err != nil {
		t.Fatal(err)
	}
	if f.gotLimit != maxSearchLimit {
		t.Fatalf("limit = %d, want %d", f.gotLimit, maxSearchLimit)
	}
	if _, _, err := s.fsSearch(context.Background(), nil, searchIn{Device: "d", Path: "/", Query: "x"}); err != nil {
		t.Fatal(err)
	}
	if f.gotLimit != defaultSearchLimit {
		t.Fatalf("default limit = %d, want %d", f.gotLimit, defaultSearchLimit)
	}
}

func TestClipsClampLimit(t *testing.T) {
	f := &fakeDaemon{clips: []Clip{{Text: "secret"}}}
	s := New(f)
	if _, _, err := s.clipboardHistory(context.Background(), nil, clipsIn{Limit: 10000}); err != nil {
		t.Fatal(err)
	}
	if f.gotLimit != maxClipsLimit {
		t.Fatalf("limit = %d, want %d", f.gotLimit, maxClipsLimit)
	}
	if _, _, err := s.clipboardHistory(context.Background(), nil, clipsIn{}); err != nil {
		t.Fatal(err)
	}
	if f.gotLimit != defaultClipsLimit {
		t.Fatalf("default limit = %d, want %d", f.gotLimit, defaultClipsLimit)
	}
}

func TestDaemonErrorIsToolError(t *testing.T) {
	f := &fakeDaemon{err: errors.New("daemon is not running")}
	_, _, err := New(f).devicesList(context.Background(), nil, noInput{})
	if err == nil || !strings.Contains(err.Error(), "daemon is not running") {
		t.Fatalf("err = %v", err)
	}
}
