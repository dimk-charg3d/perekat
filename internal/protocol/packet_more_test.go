package protocol

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

func TestValidDeviceID(t *testing.T) {
	valid := []string{
		strings.Repeat("a", 32),
		strings.Repeat("Z", 38),
		"0f8fad5b_d9cb_469f_a165_70867728950e",
		"ABCdef0123456789_ABCdef0123456789",
	}
	for _, id := range valid {
		if !ValidDeviceID(id) {
			t.Errorf("ValidDeviceID(%q) = false, want true", id)
		}
	}

	invalid := []string{
		"",
		strings.Repeat("a", 31),
		strings.Repeat("a", 39),
		"0f8fad5b-d9cb-469f-a165-70867728950e",
		"0f8fad5b d9cb 469f a165 70867728950e",
		"0f8fad5b_d9cb_469f_a165_70867728950!",
		"0f8fad5b_d9cb_469f_a165_70867728950é",
	}
	for _, id := range invalid {
		if ValidDeviceID(id) {
			t.Errorf("ValidDeviceID(%q) = true, want false", id)
		}
	}
}

func TestNewMarshalError(t *testing.T) {
	if _, err := New(TypePing, make(chan int)); err == nil {
		t.Fatal("expected an error marshalling an unmarshalable body")
	}
}

func TestEncodeMarshalError(t *testing.T) {
	p := Packet{Type: TypePing, Body: json.RawMessage(`{not json`)}
	if _, err := p.Encode(); err == nil {
		t.Fatal("expected an error encoding an invalid raw body")
	}
}

func TestDecodeRejectsMalformed(t *testing.T) {
	cases := map[string]string{
		"empty":       "",
		"not json":    "hello",
		"truncated":   `{"id":1,"type":"kdeconnect.ping"`,
		"no type":     `{"id":1,"body":{}}`,
		"empty type":  `{"id":1,"type":"","body":{}}`,
		"null":        `null`,
		"wrong types": `{"id":"one","type":5}`,
	}
	for name, wire := range cases {
		if _, err := Decode([]byte(wire)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestDecodeTrimsWhitespace(t *testing.T) {
	wire := []byte("  \n{\"id\":1,\"type\":\"kdeconnect.ping\"}\r\n\t")
	p, err := Decode(wire)
	if err != nil {
		t.Fatal(err)
	}
	if p.Type != TypePing || p.ID != 1 {
		t.Fatalf("unexpected packet: %+v", p)
	}
}

func TestIdentityPortBoundaries(t *testing.T) {
	const id = "0f8fad5b_d9cb_469f_a165_70867728950e"
	cases := []struct {
		port int
		ok   bool
	}{
		{0, true},
		{DefaultPort, true},
		{MaxPort, true},
		{DefaultPort - 1, false},
		{MaxPort + 1, false},
		{-1, false},
	}
	for _, c := range cases {
		p := Packet{
			Type: TypeIdentity,
			Body: json.RawMessage(`{"deviceId":"` + id + `","tcpPort":` + strconv.Itoa(c.port) + `}`),
		}
		got, err := p.Identity()
		if c.ok {
			if err != nil {
				t.Errorf("port %d: unexpected error: %v", c.port, err)
			} else if got.TCPPort != c.port {
				t.Errorf("port %d: got %d", c.port, got.TCPPort)
			}
		} else if err == nil {
			t.Errorf("port %d: expected an error", c.port)
		}
	}
}

func TestIdentityMalformedBody(t *testing.T) {
	p := Packet{Type: TypeIdentity, Body: json.RawMessage(`{`)}
	if _, err := p.Identity(); err == nil {
		t.Fatal("expected an error decoding a malformed identity body")
	}
}

func TestIdentityInvalidDeviceID(t *testing.T) {
	for _, id := range []string{"", "abc", "0f8fad5b-d9cb-469f-a165-70867728950e"} {
		p := Packet{Type: TypeIdentity, Body: json.RawMessage(`{"deviceId":"` + id + `"}`)}
		if _, err := p.Identity(); err == nil {
			t.Errorf("device id %q: expected an error", id)
		}
	}
}

func TestPayloadRoundTrip(t *testing.T) {
	p := Packet{
		ID:                  7,
		Type:                TypeShare,
		Body:                json.RawMessage(`{"filename":"a.txt"}`),
		PayloadSize:         11,
		PayloadTransferInfo: &PayloadTransfer{Port: 1739},
	}
	wire, err := p.Encode()
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(wire)
	if err != nil {
		t.Fatal(err)
	}
	if got.PayloadSize != p.PayloadSize || got.PayloadTransferInfo == nil || got.PayloadTransferInfo.Port != 1739 {
		t.Fatalf("unexpected payload fields: %+v", got)
	}
}

func TestEncodeOmitsEmptyPayload(t *testing.T) {
	p := Packet{ID: 1, Type: TypePing, Body: json.RawMessage(`{}`)}
	wire, err := p.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(wire), "payloadSize") || strings.Contains(string(wire), "payloadTransferInfo") {
		t.Fatalf("unexpected payload fields in %s", wire)
	}
}

func TestCapabilitiesAreUniqueAndNamespaced(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range Capabilities {
		if c == "" {
			t.Error("empty capability")
		}
		if !strings.HasPrefix(c, "kdeconnect.") && !strings.HasPrefix(c, "perekat.") {
			t.Errorf("capability %q has an unexpected prefix", c)
		}
		if seen[c] {
			t.Errorf("duplicate capability %q", c)
		}
		seen[c] = true
	}
}

func TestPairBody(t *testing.T) {
	p, err := New(TypePair, Pair{Pair: true})
	if err != nil {
		t.Fatal(err)
	}
	wire, err := p.Encode()
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(wire)
	if err != nil {
		t.Fatal(err)
	}
	var pair Pair
	if err := json.Unmarshal(got.Body, &pair); err != nil {
		t.Fatal(err)
	}
	if !pair.Pair || pair.Timestamp != 0 {
		t.Fatalf("unexpected pair body: %+v", pair)
	}
}

func TestPairBodyKeyRoundTrip(t *testing.T) {
	p, err := New(TypePair, Pair{Pair: true, Key: "ABCD1234"})
	if err != nil {
		t.Fatal(err)
	}
	wire, err := p.Encode()
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(wire)
	if err != nil {
		t.Fatal(err)
	}
	var pair Pair
	if err := json.Unmarshal(got.Body, &pair); err != nil {
		t.Fatal(err)
	}
	if !pair.Pair || pair.Key != "ABCD1234" {
		t.Fatalf("unexpected pair body: %+v", pair)
	}
}

// A KDE Connect peer knows nothing about the perekat key field: its pair body
// must still decode, and ours must not require it there.
func TestPairBodyWithoutKeyIsAccepted(t *testing.T) {
	p, err := Decode([]byte(`{"id":1,"type":"kdeconnect.pair","body":{"pair":true,"timestamp":1700000000}}`))
	if err != nil {
		t.Fatal(err)
	}
	var pair Pair
	if err := json.Unmarshal(p.Body, &pair); err != nil {
		t.Fatal(err)
	}
	if !pair.Pair || pair.Timestamp != 1700000000 || pair.Key != "" {
		t.Fatalf("unexpected pair body: %+v", pair)
	}
}
