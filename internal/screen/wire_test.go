package screen

import (
	"bufio"
	"bytes"
	"strings"
	"testing"
)

func TestRequestRoundTrip(t *testing.T) {
	region := Region{X: 1, Y: 2, W: 3, H: 4}
	req := Request{
		MaxWidth: 800, MaxHeight: 600, MaxBytes: 1000, Format: "png", Quality: 50, TimeoutMs: 2000,
		Profile: "tiny", Region: &region, Full: true, Tiles: true, LastFrameID: "f-1", DisplayID: 2, Orientation: "portrait",
	}
	var buf bytes.Buffer
	if err := WriteRequest(&buf, req); err != nil {
		t.Fatal(err)
	}
	got, err := ReadRequest(bufio.NewReader(&buf), MaxHeader)
	if err != nil {
		t.Fatal(err)
	}
	if got.MaxWidth != 800 || got.Format != "png" || got.Profile != "tiny" || got.Region == nil || *got.Region != region ||
		!got.Full || !got.Tiles || got.LastFrameID != "f-1" || got.DisplayID != 2 || got.Orientation != "portrait" {
		t.Fatalf("round trip = %+v", got)
	}
}

func TestReadRequestDefaultsAndErrors(t *testing.T) {
	req, err := ReadRequest(bufio.NewReader(strings.NewReader("\n")), MaxHeader)
	if err != nil || req != (Request{}) {
		t.Fatalf("empty request = %+v, %v", req, err)
	}
	if _, err := ReadRequest(bufio.NewReader(strings.NewReader("{bad\n")), MaxHeader); err == nil {
		t.Fatal("broken JSON was accepted")
	}
	long := strings.Repeat("x", 100) + "\n"
	if _, err := ReadRequest(bufio.NewReader(strings.NewReader(long)), 10); err == nil {
		t.Fatal("an oversized header was accepted")
	}
}

func TestResponseRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	resp := Response{Width: 10, Height: 20, Format: "jpeg", FrameID: "f-1", Orientation: "portrait", Full: true}
	if err := WriteResponse(&buf, resp, []byte("picture")); err != nil {
		t.Fatal(err)
	}
	got, data, err := ReadResponse(bufio.NewReader(&buf), MaxHeader)
	if err != nil {
		t.Fatal(err)
	}
	if got.Width != 10 || got.Height != 20 || got.FrameID != "f-1" || string(data) != "picture" {
		t.Fatalf("round trip = %+v, %q", got, data)
	}
}

func TestReadResponseBounds(t *testing.T) {
	br := bufio.NewReader(strings.NewReader(`{"width":1,"height":1,"bytes":999999999}` + "\n"))
	if _, _, err := ReadResponse(br, MaxHeader); err == nil {
		t.Fatal("an oversized answer was accepted")
	}
	br = bufio.NewReader(strings.NewReader(`{"error":"no screen"}` + "\n"))
	if _, _, err := ReadResponse(br, MaxHeader); err == nil || err.Error() != "no screen" {
		t.Fatalf("error answer = %v", err)
	}
	br = bufio.NewReader(strings.NewReader(`{"width":1,"height":1,"bytes":0,"unchanged":true}` + "\n"))
	resp, data, err := ReadResponse(br, MaxHeader)
	if err != nil || !resp.Unchanged || data != nil {
		t.Fatalf("unchanged = %+v, %q, %v", resp, data, err)
	}
	br = bufio.NewReader(strings.NewReader("\n"))
	if _, _, err := ReadResponse(br, MaxHeader); err == nil {
		t.Fatal("an empty answer was accepted")
	}
	br = bufio.NewReader(strings.NewReader(`{"bytes":4}` + "\nabc"))
	if _, _, err := ReadResponse(br, MaxHeader); err == nil {
		t.Fatal("a truncated picture was accepted")
	}
}

func TestRequestValidate(t *testing.T) {
	for _, req := range []Request{
		{MaxWidth: -1},
		{Quality: 101},
		{TimeoutMs: -5},
		{Region: &Region{W: 0, H: 10}},
		{DisplayID: -1},
	} {
		if err := req.Validate(); err == nil {
			t.Errorf("%+v was valid", req)
		}
	}
	if err := (Request{}).Validate(); err != nil {
		t.Fatalf("empty request: %v", err)
	}
}

func TestRequestTimeout(t *testing.T) {
	if got := (Request{}).Timeout(); got != DefaultTimeout {
		t.Fatalf("default timeout = %s", got)
	}
	if got := (Request{TimeoutMs: 1}).Timeout(); got != MinTimeout {
		t.Fatalf("small timeout = %s", got)
	}
	if got := (Request{TimeoutMs: 999999}).Timeout(); got != MaxTimeout {
		t.Fatalf("large timeout = %s", got)
	}
}

func TestNormalizeFormat(t *testing.T) {
	if NormalizeFormat(" PNG ") != "png" || NormalizeFormat("") != "jpeg" || NormalizeFormat("gif") != "gif" {
		t.Fatal("format normalization is wrong")
	}
}
