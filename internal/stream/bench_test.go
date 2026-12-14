package stream

import (
	"context"
	"io"
	"net"
	"testing"

	"github.com/charg3d/perekat/internal/protocol"
)

// BenchmarkStreamTransfer compares the multiplexed stream with a plain copy
// over the same kind of in-memory pipe, so the cost of framing and credit is
// visible. Run with -benchmem to see the allocations on the hot path.
func BenchmarkStreamTransfer(b *testing.B) {
	const chunk = 64 << 10
	buf := make([]byte, chunk)

	b.Run("direct", func(b *testing.B) {
		c1, c2 := net.Pipe()
		done := make(chan struct{})
		go func() {
			_, _ = io.Copy(io.Discard, c2)
			close(done)
		}()
		b.SetBytes(chunk)
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			if _, err := c1.Write(buf); err != nil {
				b.Fatal(err)
			}
		}
		b.StopTimer()
		c1.Close()
		<-done
	})

	b.Run("mux", func(b *testing.B) {
		la, lb := newPipePair()
		cfg := func(l Link, self, peer string) Config {
			return Config{
				Link:        l,
				Self:        protocol.Identity{DeviceID: self},
				Peer:        protocol.Identity{DeviceID: peer},
				Window:      1 << 20,
				FrameData:   MaxFrameData,
				IdleTimeout: -1,
			}
		}
		ma, err := New(cfg(la, "aaaaaaaa", "bbbbbbbb"))
		if err != nil {
			b.Fatal(err)
		}
		defer ma.Close()
		mb, err := New(cfg(lb, "bbbbbbbb", "aaaaaaaa"))
		if err != nil {
			b.Fatal(err)
		}
		defer mb.Close()

		go func() {
			for {
				s, err := mb.Accept()
				if err != nil {
					return
				}
				go func() {
					_, _ = io.Copy(io.Discard, s)
					s.Close()
				}()
			}
		}()

		s, err := ma.Open(context.Background(), OpenOptions{Service: "bench.data"})
		if err != nil {
			b.Fatal(err)
		}
		b.SetBytes(chunk)
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			if _, err := s.Write(buf); err != nil {
				b.Fatal(err)
			}
		}
		b.StopTimer()
		s.CloseWrite()
	})
}
