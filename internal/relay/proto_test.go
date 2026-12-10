package relay

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/charg3d/perekat/internal/protocol"
)

func TestConfigCodeRoundtrip(t *testing.T) {
	fp := Fingerprint([]byte("certificate"))
	cases := []Config{
		{Host: "relay.example.com", Port: 17160, Key: "s3cret", Fingerprint: fp},
		{Host: "127.0.0.1", Port: 1, Key: "k", Fingerprint: strings.Repeat("ab", 32)},
		{Host: "::1", Port: 65535, Key: "ключ", Fingerprint: fp},
	}
	for _, want := range cases {
		code := want.Code()
		if !strings.HasPrefix(code, "perekat://") {
			t.Fatalf("Code() = %q, want a perekat link", code)
		}
		got, err := ParseCode(code)
		if err != nil {
			t.Fatalf("ParseCode(%q): %v", code, err)
		}
		if got != want {
			t.Fatalf("roundtrip of %+v through %q gave %+v", want, code, got)
		}
	}
}

func TestParseCodeErrors(t *testing.T) {
	fp := strings.Repeat("a", sha256.Size*2)
	cases := map[string]string{
		"empty":            "",
		"wrong scheme":     "https://example.com:17160?key=k&fp=" + fp,
		"no scheme":        "example.com:17160?key=k&fp=" + fp,
		"missing port":     "perekat://example.com?key=k&fp=" + fp,
		"missing host":     "perekat://:17160?key=k&fp=" + fp,
		"missing key":      "perekat://example.com:17160?fp=" + fp,
		"missing fp":       "perekat://example.com:17160?key=k",
		"short fp":         "perekat://example.com:17160?key=k&fp=abcd",
		"bad escape":       "perekat://%zz:17160?key=k&fp=" + fp,
		"non numeric port": "perekat://example.com:notaport?key=k&fp=" + fp,
	}
	for name, code := range cases {
		t.Run(name, func(t *testing.T) {
			if got, err := ParseCode(code); err == nil {
				t.Fatalf("ParseCode(%q) = %+v, want an error", code, got)
			}
		})
	}
}

func TestParseCodeSpecificErrors(t *testing.T) {
	_, err := ParseCode("https://example.com:1")
	if err == nil || err.Error() != "this is not a perekat link" {
		t.Fatalf("wrong scheme error = %v", err)
	}
	_, err = ParseCode("perekat://example.com")
	if err == nil || err.Error() != "the link has no port" {
		t.Fatalf("missing port error = %v", err)
	}
	_, err = ParseCode("perekat://example.com:1?key=k")
	if err == nil || err.Error() != "the link is incomplete" {
		t.Fatalf("incomplete link error = %v", err)
	}
}

func TestFingerprint(t *testing.T) {
	der := []byte("some certificate bytes")
	sum := sha256.Sum256(der)
	want := hex.EncodeToString(sum[:])
	if got := Fingerprint(der); got != want {
		t.Fatalf("Fingerprint() = %q, want %q", got, want)
	}
	if len(Fingerprint(nil)) != sha256.Size*2 {
		t.Fatal("fingerprint is not a hex encoded sha256")
	}
	if Fingerprint(der) != Fingerprint(append([]byte(nil), der...)) {
		t.Fatal("fingerprint is not deterministic")
	}
	if Fingerprint(der) == Fingerprint([]byte("other")) {
		t.Fatal("different certificates share a fingerprint")
	}
}

func TestWriteReadMessageRoundtrip(t *testing.T) {
	identity := protocol.Identity{DeviceID: "device", DeviceName: "laptop", DeviceType: "desktop", TCPPort: 1716}
	want := message{
		Op:       "incoming",
		Key:      "key",
		Identity: &identity,
		Peers:    []protocol.Identity{identity, {DeviceID: "other"}},
		ID:       "id",
		From:     "from",
		To:       "to",
		Label:    "label",
		Session:  "session",
		Error:    "error",
	}
	var buf bytes.Buffer
	if err := writeMessage(&buf, want); err != nil {
		t.Fatalf("writeMessage: %v", err)
	}
	if !bytes.HasSuffix(buf.Bytes(), []byte("\n")) {
		t.Fatal("message is not newline terminated")
	}
	got, err := readMessage(&buf)
	if err != nil {
		t.Fatalf("readMessage: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("readMessage = %+v, want %+v", got, want)
	}
	if buf.Len() != 0 {
		t.Fatalf("%d bytes left after reading one message", buf.Len())
	}
}

func TestReadMessageLeavesFollowingBytes(t *testing.T) {
	r := strings.NewReader(`{"op":"ok"}` + "\nraw stream bytes")
	m, err := readMessage(r)
	if err != nil {
		t.Fatalf("readMessage: %v", err)
	}
	if m.Op != "ok" {
		t.Fatalf("op = %q, want ok", m.Op)
	}
	rest, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("reading remainder: %v", err)
	}
	if string(rest) != "raw stream bytes" {
		t.Fatalf("remainder = %q, want the bytes after the message", rest)
	}
}

func TestReadMessageTooLong(t *testing.T) {
	line := bytes.Repeat([]byte("a"), maxMessage+1)
	r := bytes.NewReader(append(line, '\n'))
	_, err := readMessage(r)
	if err == nil || err.Error() != "message too long" {
		t.Fatalf("readMessage of oversized line = %v, want \"message too long\"", err)
	}
}

func TestReadMessageAtLimitIsAccepted(t *testing.T) {
	// A JSON string padded to exactly maxMessage bytes must not be rejected.
	payload := `{"op":"` + strings.Repeat("x", maxMessage-len(`{"op":""}`)) + `"}`
	if len(payload) != maxMessage {
		t.Fatalf("test payload is %d bytes, want %d", len(payload), maxMessage)
	}
	m, err := readMessage(strings.NewReader(payload + "\n"))
	if err != nil {
		t.Fatalf("readMessage at the limit: %v", err)
	}
	if m.Op != strings.Repeat("x", maxMessage-len(`{"op":""}`)) {
		t.Fatal("op was not read intact")
	}
}

func TestReadMessageInvalidJSON(t *testing.T) {
	_, err := readMessage(strings.NewReader("not json\n"))
	if err == nil || !strings.Contains(err.Error(), "bad message") {
		t.Fatalf("readMessage of invalid JSON = %v, want a bad message error", err)
	}
}

func TestReadMessageEOF(t *testing.T) {
	if _, err := readMessage(strings.NewReader("")); !errors.Is(err, io.EOF) {
		t.Fatalf("readMessage of empty input = %v, want io.EOF", err)
	}
	if _, err := readMessage(strings.NewReader(`{"op":"ok"}`)); err == nil {
		t.Fatal("readMessage of an unterminated line should fail")
	}
}

type errorWriter struct{}

func (errorWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

func TestWriteMessageError(t *testing.T) {
	if err := writeMessage(errorWriter{}, message{Op: "ok"}); err == nil {
		t.Fatal("writeMessage should return the writer error")
	}
}
