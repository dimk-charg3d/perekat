package core

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestRememberClip(t *testing.T) {
	c := newTestCore(t)
	c.rememberClip("first", "A")
	c.rememberClip("second", "B")

	clips := c.Clips()
	if len(clips) != 2 || clips[0].Text != "second" || clips[1].Text != "first" {
		t.Fatalf("clips = %+v", clips)
	}
	if clips[0].From != "B" || clips[0].Time == 0 || clips[0].ID == 0 {
		t.Fatalf("clip fields = %+v", clips[0])
	}

	// Copying the same text again moves it up instead of duplicating it.
	c.rememberClip("first", "C")
	clips = c.Clips()
	if len(clips) != 2 || clips[0].Text != "first" || clips[0].From != "C" {
		t.Fatalf("clips after repeat = %+v", clips)
	}

	// Empty and oversized texts are not kept.
	c.rememberClip("", "X")
	c.rememberClip(strings.Repeat("x", clipTooLong+1), "X")
	if got := len(c.Clips()); got != 2 {
		t.Fatalf("kept %d clips, want 2", got)
	}

	if _, err := os.Stat(c.clipPath()); err != nil {
		t.Fatalf("history was not saved: %v", err)
	}

	// A fresh load reads the saved history back.
	c.clips.Lock()
	c.clips.loaded, c.clips.entries = false, nil
	c.clips.Unlock()
	clips = c.Clips()
	if len(clips) != 2 || clips[0].Text != "first" {
		t.Fatalf("reloaded clips = %+v", clips)
	}
}

func TestClipPinAndDrop(t *testing.T) {
	c := newTestCore(t)
	c.clips.Lock()
	c.clips.loaded = true
	c.clips.entries = []ClipEntry{{ID: 1, Text: "a"}, {ID: 2, Text: "b"}, {ID: 3, Text: "c"}}
	c.clips.Unlock()

	c.PinClip(2)
	clips := c.Clips()
	if !clips[1].Pinned {
		t.Fatalf("entry 2 was not pinned: %+v", clips)
	}
	c.PinClip(2)
	if c.Clips()[1].Pinned {
		t.Fatal("pinning twice should unpin")
	}
	c.PinClip(999) // no such entry: nothing happens

	c.PinClip(2)
	c.PinClip(3)
	c.DropClips(1)
	clips = c.Clips()
	if len(clips) != 2 || clips[0].ID != 2 || clips[1].ID != 3 {
		t.Fatalf("after dropping one = %+v", clips)
	}

	// Dropping with id 0 clears everything that is not pinned.
	c.DropClips(0)
	if got := len(c.Clips()); got != 2 {
		t.Fatalf("kept %d pinned clips, want 2", got)
	}
	c.PinClip(2)
	c.DropClips(0)
	clips = c.Clips()
	if len(clips) != 1 || clips[0].ID != 3 {
		t.Fatalf("after dropping the unpinned = %+v", clips)
	}
}

func TestClipHistoryKeepsLimitAndPins(t *testing.T) {
	c := newTestCore(t)
	c.clips.Lock()
	c.clips.loaded = true
	c.clips.entries = make([]ClipEntry, 0, clipKept)
	for i := 0; i < clipKept-1; i++ {
		c.clips.entries = append(c.clips.entries, ClipEntry{ID: int64(i + 2), Text: fmt.Sprintf("old-%d", i)})
	}
	// The oldest entry is pinned; everything else is ordinary.
	c.clips.entries = append(c.clips.entries, ClipEntry{ID: 1, Text: "pinned", Pinned: true})
	c.clips.Unlock()

	c.rememberClip("newest", "dev")
	clips := c.Clips()
	if len(clips) != clipKept {
		t.Fatalf("history has %d entries, want %d", len(clips), clipKept)
	}
	if clips[0].Text != "newest" {
		t.Fatalf("newest entry = %+v", clips[0])
	}
	found := false
	for _, e := range clips {
		if e.Text == "pinned" && e.Pinned {
			found = true
		}
	}
	if !found {
		t.Fatal("the pinned entry was pushed out")
	}
}

func TestUseClipUnknownEntry(t *testing.T) {
	c := newTestCore(t)
	if err := c.UseClip(42); err == nil {
		t.Fatal("using an unknown clip should fail")
	}
}
