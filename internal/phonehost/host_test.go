package phonehost

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func drainEvents() {
	for {
		select {
		case <-events:
		default:
			return
		}
	}
}

func drainClipboard() {
	for {
		select {
		case <-clipboard:
		default:
			return
		}
	}
}

func TestPushAndNext(t *testing.T) {
	drainEvents()
	want := Event{Type: "notify", Title: "t", Body: "b"}
	Push(want)
	got, ok := Next(context.Background())
	if !ok {
		t.Fatal("Next reported no event")
	}
	if got != want {
		t.Fatalf("Next = %+v, want %+v", got, want)
	}
}

func TestNextHonoursContext(t *testing.T) {
	drainEvents()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	if _, ok := Next(ctx); ok {
		t.Fatal("Next returned an event from an empty queue")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Next took %v with a cancelled context", elapsed)
	}
}

func TestPushDropsWhenFull(t *testing.T) {
	drainEvents()
	for i := 0; i < cap(events); i++ {
		Push(Event{Type: "clipboard", Text: "x"})
	}
	if got := len(events); got != cap(events) {
		t.Fatalf("queue holds %d events, want %d", got, cap(events))
	}
	Push(Event{Type: "extra"}) // must be dropped, not block
	if got := len(events); got != cap(events) {
		t.Fatalf("queue grew to %d after a full push", got)
	}
	n := 0
	for {
		select {
		case <-events:
			n++
			continue
		default:
		}
		break
	}
	if n != cap(events) {
		t.Fatalf("drained %d events, want %d", n, cap(events))
	}
}

func TestDownloadDir(t *testing.T) {
	SetDownloadDir("/tmp/downloads")
	if got := DownloadDir(); got != "/tmp/downloads" {
		t.Fatalf("DownloadDir() = %q", got)
	}
	SetDownloadDir("")
	if got := DownloadDir(); got != "" {
		t.Fatalf("DownloadDir() after reset = %q", got)
	}
}

func TestBattery(t *testing.T) {
	SetBattery(57, true)
	if percent, charging := Battery(); percent != 57 || !charging {
		t.Fatalf("Battery() = %d, %v", percent, charging)
	}
	SetBattery(-1, false)
	if percent, charging := Battery(); percent != -1 || charging {
		t.Fatalf("Battery() after reset = %d, %v", percent, charging)
	}
}

func TestDisplaySize(t *testing.T) {
	t.Cleanup(func() { SetDisplaySize(0, 0) })
	if _, _, ok := DisplaySize(); ok {
		t.Fatal("a display size is known before one was reported")
	}
	SetDisplaySize(1080, 2400)
	if width, height, ok := DisplaySize(); !ok || width != 1080 || height != 2400 {
		t.Fatalf("DisplaySize() = %d, %d, %v", width, height, ok)
	}
	// A report without a usable size is not a screen to place a touch on.
	SetDisplaySize(0, 2400)
	if _, _, ok := DisplaySize(); ok {
		t.Fatal("a zero width was accepted as a display")
	}
}

func TestClipboardChangedAndRead(t *testing.T) {
	drainClipboard()
	ClipboardChanged("hello")
	select {
	case got := <-Clipboard():
		if got != "hello" {
			t.Fatalf("clipboard = %q, want hello", got)
		}
	default:
		t.Fatal("clipboard value was not delivered")
	}
}

func TestClipboardDropsWhenFull(t *testing.T) {
	drainClipboard()
	for i := 0; i < cap(clipboard); i++ {
		ClipboardChanged("x")
	}
	ClipboardChanged("extra") // must be dropped, not block
	if got := len(clipboard); got != cap(clipboard) {
		t.Fatalf("clipboard holds %d values, want %d", got, cap(clipboard))
	}
	drainClipboard()
}

func TestEventJSON(t *testing.T) {
	data, err := json.Marshal(Event{Type: "reply", Text: "hi", Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"type", "text", "key"} {
		if _, ok := fields[key]; !ok {
			t.Errorf("missing %q in %s", key, data)
		}
	}
	for _, key := range []string{"title", "body"} {
		if _, ok := fields[key]; ok {
			t.Errorf("empty %q should be omitted: %s", key, data)
		}
	}
}
