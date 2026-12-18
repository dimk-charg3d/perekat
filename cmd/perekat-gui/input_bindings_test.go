package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/charg3d/perekat/internal/input"
)

func TestUploadPathKeepsTheFileInTheFolder(t *testing.T) {
	cases := []struct{ dir, name, want string }{
		{"/sdcard/Download", "photo.jpg", "/sdcard/Download/photo.jpg"},
		{"/sdcard/Download", "../../etc/passwd", "/sdcard/Download/passwd"},
		{"", "note.txt", "note.txt"},
		{"/data", "sub/thing.bin", "/data/thing.bin"},
	}
	for _, c := range cases {
		got, err := uploadPath(c.dir, c.name)
		if err != nil {
			t.Errorf("uploadPath(%q, %q): %v", c.dir, c.name, err)
			continue
		}
		if got != c.want {
			t.Errorf("uploadPath(%q, %q) = %q, want %q", c.dir, c.name, got, c.want)
		}
	}
	for _, name := range []string{"", "  ", ".", "..", "/"} {
		if _, err := uploadPath("/data", name); err == nil {
			t.Errorf("uploadPath accepted the bad name %q", name)
		}
	}
}

func TestUploadFileDecodesTheBridgeShape(t *testing.T) {
	var file UploadFile
	if err := json.Unmarshal([]byte(`{"name":"a.txt","data":"aGVsbG8="}`), &file); err != nil {
		t.Fatal(err)
	}
	if file.Name != "a.txt" || string(file.Data) != "hello" {
		t.Errorf("decoded %+v", file)
	}
}

func TestInputEventsDecodeWhatThePadSends(t *testing.T) {
	const sent = `[{"dx":4,"dy":-2},{"button":"left","pressed":true},{"button":"left","pressed":false},{"key":"enter"},{"text":"hi"}]`
	var events []input.Event
	if err := json.Unmarshal([]byte(sent), &events); err != nil {
		t.Fatal(err)
	}
	if len(events) != 5 {
		t.Fatalf("got %d events, want 5", len(events))
	}
	if events[0].DX != 4 || events[0].DY != -2 {
		t.Errorf("motion = %+v", events[0])
	}
	if events[1].Button != "left" || !events[1].Pressed {
		t.Errorf("press = %+v", events[1])
	}
	if events[3].Key != "enter" || events[4].Text != "hi" {
		t.Errorf("key/text = %+v %+v", events[3], events[4])
	}
	back, err := json.Marshal(events[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(back), `"dx":4`) || strings.Contains(string(back), `"button"`) {
		t.Errorf("motion round trip = %s", back)
	}
}
