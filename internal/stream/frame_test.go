package stream

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestFrameRoundTrip(t *testing.T) {
	frames := []Frame{
		{Stream: 1, Kind: KindOpen, Service: "compute.exec", Credit: 1024},
		{Stream: 3, Kind: KindData, Seq: 1, Data: []byte("hello")},
		{Stream: 3, Kind: KindWindow, Credit: 512},
		{Stream: 3, Kind: KindClose, Seq: 2},
		{Stream: 5, Kind: KindReset, Error: "canceled"},
	}
	for _, want := range frames {
		data, err := EncodeFrame(want)
		if err != nil {
			t.Fatalf("encode %+v: %v", want, err)
		}
		got, err := DecodeFrame(data)
		if err != nil {
			t.Fatalf("decode %+v: %v", want, err)
		}
		if got.Stream != want.Stream || got.Kind != want.Kind || got.Service != want.Service ||
			got.Seq != want.Seq || string(got.Data) != string(want.Data) ||
			got.Credit != want.Credit || got.Error != want.Error {
			t.Fatalf("round trip: got %+v, want %+v", got, want)
		}
	}
}

// TestEncodeDataFrameMatchesGeneric pins the hot-path encoder to the generic
// one: the bytes on the wire must not change.
func TestEncodeDataFrameMatchesGeneric(t *testing.T) {
	payloads := [][]byte{
		[]byte("x"),
		[]byte("hello"),
		make([]byte, 1),
		make([]byte, MaxFrameData),
	}
	for _, id := range []uint64{1, 2, 99, 1 << 40} {
		for _, seq := range []uint64{1, 7, 1 << 33} {
			for _, p := range payloads {
				want, err := EncodeFrame(Frame{Stream: id, Kind: KindData, Seq: seq, Data: p})
				if err != nil {
					t.Fatal(err)
				}
				if got := encodeDataFrame(id, seq, p); string(got) != string(want) {
					t.Fatalf("encodeDataFrame(%d, %d, %d bytes) = %q, want %q", id, seq, len(p), got, want)
				}
			}
		}
	}
}

func TestFrameDataIsBase64(t *testing.T) {
	data, err := EncodeFrame(Frame{Stream: 1, Kind: KindData, Seq: 1, Data: []byte("hi")})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"data":"aGk="`) {
		t.Fatalf("data is not base64: %s", data)
	}
}

func TestFrameUnknownFieldsIgnored(t *testing.T) {
	raw := `{"stream":1,"kind":"data","seq":1,"data":"aGk=","future":true}`
	if _, err := DecodeFrame([]byte(raw)); err != nil {
		t.Fatalf("unknown field rejected: %v", err)
	}
}

func TestFrameMalformed(t *testing.T) {
	cases := map[string]string{
		"not json":     `{`,
		"stream 0":     `{"stream":0,"kind":"data","seq":1}`,
		"unknown kind": `{"stream":1,"kind":"bogus"}`,
		"open no svc":  `{"stream":1,"kind":"open"}`,
		"bad service":  `{"stream":1,"kind":"open","service":"Compute.Exec"}`,
		"data no seq":  `{"stream":1,"kind":"data","data":"aGk="}`,
		"close data":   `{"stream":1,"kind":"close","seq":2,"data":"aGk="}`,
	}
	for name, raw := range cases {
		if _, err := DecodeFrame([]byte(raw)); !errors.Is(err, ErrProtocol) {
			t.Errorf("%s: got %v, want ErrProtocol", name, err)
		}
	}
}

func TestFrameOversized(t *testing.T) {
	f := Frame{Stream: 1, Kind: KindData, Seq: 1, Data: make([]byte, MaxFrameData+1)}
	if _, err := EncodeFrame(f); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("got %v, want ErrFrameTooLarge", err)
	}
	huge, _ := json.Marshal(Frame{Stream: 1, Kind: KindData, Seq: 1, Data: make([]byte, MaxFrameData)})
	padded := append(huge, []byte(strings.Repeat(" ", maxPacketSize+1))...)
	if _, err := DecodeFrame(padded); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("got %v, want ErrFrameTooLarge", err)
	}
}

func FuzzDecodeFrame(f *testing.F) {
	f.Add([]byte(`{"stream":1,"kind":"data","seq":1,"data":"aGk="}`))
	f.Add([]byte(`{"stream":2,"kind":"open","service":"compute.exec","credit":1024}`))
	f.Add([]byte(`{"stream":3,"kind":"window","credit":-1}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		fr, err := DecodeFrame(data)
		if err != nil {
			return
		}
		if fr.Stream == 0 {
			t.Fatal("accepted stream id 0")
		}
		if len(fr.Data) > MaxFrameData {
			t.Fatalf("accepted %d bytes of data", len(fr.Data))
		}
		if _, err := EncodeFrame(fr); err != nil {
			t.Fatalf("decoded frame does not re-encode: %v", err)
		}
	})
}
