package protocol

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"
	"testing"
)

// pingOfSize builds a valid ping packet whose wire form, newline included, is
// exactly size bytes.
func pingOfSize(t *testing.T, size int) []byte {
	t.Helper()
	const head = `{"id":1,"type":"kdeconnect.ping","body":{"m":"`
	const tail = `"}}` + "\n"
	if size < len(head)+len(tail) {
		t.Fatalf("size %d is too small for a ping packet", size)
	}
	wire := head + strings.Repeat("x", size-len(head)-len(tail)) + tail
	if len(wire) != size {
		t.Fatalf("built %d bytes, want %d", len(wire), size)
	}
	return []byte(wire)
}

func TestReadPacketSizeBoundaries(t *testing.T) {
	const limit = 128
	atLimit := pingOfSize(t, limit)

	p, err := ReadPacket(bufio.NewReader(bytes.NewReader(atLimit)), limit)
	if err != nil {
		t.Fatalf("ReadPacket(exactly at the limit): %v", err)
	}
	if p.Type != TypePing {
		t.Fatalf("type = %q, want %q", p.Type, TypePing)
	}

	if _, err := ReadPacket(bufio.NewReader(bytes.NewReader(pingOfSize(t, limit+1))), limit); !errors.Is(err, ErrPacketTooLarge) {
		t.Fatalf("ReadPacket(one over the limit) = %v, want ErrPacketTooLarge", err)
	}

	// A newline exactly at the limit is accepted even if more data follows:
	// only the packet line counts.
	withTrailing := append(append([]byte{}, atLimit...), []byte("trailing")...)
	if _, err := ReadPacket(bufio.NewReader(bytes.NewReader(withTrailing)), limit); err != nil {
		t.Fatalf("ReadPacket(with trailing data): %v", err)
	}
}

// countingReader produces n bytes without allocating them, so a test can tell
// how much of a huge declared input was actually consumed.
type countingReader struct {
	n int64
}

func (r *countingReader) Read(p []byte) (int, error) {
	if r.n <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > r.n {
		p = p[:r.n]
	}
	for i := range p {
		p[i] = 'a'
	}
	r.n -= int64(len(p))
	return len(p), nil
}

func TestReadPacketHugeInputStopsAtTheLimit(t *testing.T) {
	const limit = 1024
	src := &countingReader{n: 1 << 30}
	_, err := ReadPacket(bufio.NewReaderSize(src, 256), limit)
	if !errors.Is(err, ErrPacketTooLarge) {
		t.Fatalf("ReadPacket(1 GiB without a newline) = %v, want ErrPacketTooLarge", err)
	}
	consumed := int64(1<<30) - src.n
	if max := int64(limit + 2*256); consumed > max {
		t.Fatalf("consumed %d bytes, want at most %d: the limit must be checked while reading", consumed, max)
	}
}

func TestDecodePayloadSizeLimits(t *testing.T) {
	cases := []struct {
		name string
		size int64
		ok   bool
	}{
		{"zero", 0, true},
		{"exactly at the limit", MaxPayloadSize, true},
		{"one over", MaxPayloadSize + 1, false},
		{"negative", -1, false},
		{"huge declared", math.MaxInt64, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			wire := []byte(`{"id":1,"type":"kdeconnect.share.request","body":{},"payloadSize":` + strconv.FormatInt(c.size, 10) + `}`)
			_, err := Decode(wire)
			if c.ok && err != nil {
				t.Fatalf("Decode(payloadSize %d): %v", c.size, err)
			}
			if !c.ok && err == nil {
				t.Fatalf("Decode(payloadSize %d) was accepted", c.size)
			}
		})
	}
}

func TestDecodePayloadPortLimits(t *testing.T) {
	for _, port := range []int{-1, 65536} {
		wire := []byte(`{"id":1,"type":"kdeconnect.share.request","body":{},"payloadTransferInfo":{"port":` + strconv.Itoa(port) + `}}`)
		if _, err := Decode(wire); err == nil {
			t.Errorf("port %d was accepted", port)
		}
	}
	for _, port := range []int{0, 1739, 65535} {
		wire := []byte(`{"id":1,"type":"kdeconnect.share.request","body":{},"payloadTransferInfo":{"port":` + strconv.Itoa(port) + `}}`)
		if _, err := Decode(wire); err != nil {
			t.Errorf("port %d was rejected: %v", port, err)
		}
	}
}

func TestDecodePacketSizeLimit(t *testing.T) {
	// Decode is the last line of defence for callers that already hold a
	// buffer: it refuses one larger than the wire limit instead of parsing it.
	big := make([]byte, MaxPacketSize+1)
	for i := range big {
		big[i] = ' '
	}
	big[len(big)-1] = '\n'
	if _, err := Decode(big); !errors.Is(err, ErrPacketTooLarge) {
		t.Fatalf("Decode(oversized) = %v, want ErrPacketTooLarge", err)
	}
}
