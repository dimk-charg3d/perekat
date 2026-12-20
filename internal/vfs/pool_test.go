package vfs

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestReadInto(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.bin")
	content := []byte("0123456789abcdef")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	svc := &Service{}
	dst := make([]byte, 4)
	n, err := svc.ReadInto(context.Background(), path, 8, dst)
	if err != nil || n != 4 || string(dst) != "89ab" {
		t.Fatalf("ReadInto = %d, %v, %q", n, err, dst)
	}
	// Reading past the end returns what there is, like Read.
	n, err = svc.ReadInto(context.Background(), path, 14, dst)
	if err != nil || n != 2 || string(dst[:n]) != "ef" {
		t.Fatalf("ReadInto at the end = %d, %v, %q", n, err, dst[:n])
	}
	// An empty destination asks for nothing and touches no file.
	if n, err := svc.ReadInto(context.Background(), "/does/not/exist", 0, nil); n != 0 || err != nil {
		t.Fatalf("ReadInto(nil) = %d, %v", n, err)
	}
}

func TestReadIntoHonoursPolicyAndChunk(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.bin")
	if err := os.WriteFile(path, make([]byte, 3*DefaultChunk), 0o600); err != nil {
		t.Fatal(err)
	}
	svc := &Service{Allow: func(string) bool { return false }}
	if _, err := svc.ReadInto(context.Background(), path, 0, make([]byte, 16)); !errors.Is(err, ErrDenied) {
		t.Fatalf("ReadInto with a closed policy = %v", err)
	}

	// A destination bigger than one chunk is cut to one chunk.
	open := &Service{}
	dst := make([]byte, 2*DefaultChunk)
	n, err := open.ReadInto(context.Background(), path, 0, dst)
	if err != nil || n != DefaultChunk {
		t.Fatalf("ReadInto = %d, %v, want one chunk", n, err)
	}
}

func TestReadAndReadIntoAgree(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.bin")
	content := bytes.Repeat([]byte("perekat"), 5000)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	svc := &Service{}
	for _, offset := range []int64{0, 100, int64(len(content)) - 10} {
		want, err := svc.Read(context.Background(), path, offset, 4096)
		if err != nil {
			t.Fatal(err)
		}
		dst := make([]byte, 4096)
		n, err := svc.ReadInto(context.Background(), path, offset, dst)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(dst[:n], want) {
			t.Fatalf("offset %d: ReadInto %q != Read %q", offset, dst[:n], want)
		}
	}
}

func TestCopyBuffered(t *testing.T) {
	src := bytes.Repeat([]byte("x"), 3*copyBufSize+17)
	var dst bytes.Buffer
	n, err := copyBuffered(&dst, bytes.NewReader(src))
	if err != nil || n != int64(len(src)) || !bytes.Equal(dst.Bytes(), src) {
		t.Fatalf("copyBuffered = %d, %v", n, err)
	}

	// A failing writer must still surface the error.
	fail := &failingWriter{after: 10}
	if _, err := copyBuffered(fail, bytes.NewReader(src)); err == nil {
		t.Fatal("copyBuffered hid a write error")
	}
}

type failingWriter struct{ after int }

func (w *failingWriter) Write(p []byte) (int, error) {
	if w.after <= 0 {
		return 0, errors.New("no space")
	}
	if len(p) > w.after {
		p = p[:w.after]
	}
	w.after -= len(p)
	return len(p), nil
}
