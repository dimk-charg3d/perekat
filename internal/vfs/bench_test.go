package vfs

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func benchFile(b *testing.B, size int) (string, *Service) {
	b.Helper()
	dir := b.TempDir()
	path := filepath.Join(dir, "data.bin")
	data := make([]byte, size)
	for i := range data {
		data[i] = byte(i)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		b.Fatal(err)
	}
	return path, &Service{}
}

// BenchmarkRead measures one chunk read at the default chunk size and at a
// small one, which is the cost of every fs.v1 read answer.
func BenchmarkRead(b *testing.B) {
	for _, size := range []int{64 << 10, DefaultChunk} {
		path, svc := benchFile(b, size)
		b.Run(fmt.Sprintf("%dKiB", size>>10), func(b *testing.B) {
			b.SetBytes(int64(size))
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				data, err := svc.Read(context.Background(), path, 0, size)
				if err != nil {
					b.Fatal(err)
				}
				if len(data) != size {
					b.Fatalf("read %d bytes", len(data))
				}
			}
		})
	}
}

// BenchmarkWrite measures writing one chunk back to a file.
func BenchmarkWrite(b *testing.B) {
	path, svc := benchFile(b, DefaultChunk)
	data := make([]byte, DefaultChunk)
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if err := svc.Write(context.Background(), path, data, 0); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkList measures a listing of a thousand files.
func BenchmarkList(b *testing.B) {
	dir := b.TempDir()
	for i := 0; i < 1000; i++ {
		name := filepath.Join(dir, fmt.Sprintf("file-%04d.txt", i))
		if err := os.WriteFile(name, nil, 0o600); err != nil {
			b.Fatal(err)
		}
	}
	svc := &Service{}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		res, err := svc.List(context.Background(), dir)
		if err != nil {
			b.Fatal(err)
		}
		if len(res.Entries) != 1000 {
			b.Fatalf("listed %d entries", len(res.Entries))
		}
	}
}

// BenchmarkCopyTree measures a 4 MiB file copy, the path that moves whole
// folders between devices.
func BenchmarkCopyTree(b *testing.B) {
	dir := b.TempDir()
	from := filepath.Join(dir, "from.bin")
	if err := os.WriteFile(from, make([]byte, 4<<20), 0o600); err != nil {
		b.Fatal(err)
	}
	b.SetBytes(4 << 20)
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		to := filepath.Join(dir, fmt.Sprintf("to-%d.bin", i))
		if err := copyTree(context.Background(), from, to); err != nil {
			b.Fatal(err)
		}
	}
}
