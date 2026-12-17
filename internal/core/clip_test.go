package core

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestClipNotification(t *testing.T) {
	big := strings.Repeat("ж", 1<<20)
	n := Notification{Title: big, Text: big, App: big, Key: big}
	got := clipNotification(n)
	if len(got.Title) > notifyTitleMax || len(got.Text) > notifyTextMax ||
		len(got.App) > notifyAppMax || len(got.Key) > notifyKeyMax {
		t.Fatalf("fields were not clipped: %d %d %d %d",
			len(got.Title), len(got.Text), len(got.App), len(got.Key))
	}
	if !utf8.ValidString(got.Text) {
		t.Fatal("clipping cut a character in half")
	}

	short := Notification{Title: "a", Text: "b", App: "c", Key: "d"}
	if clipNotification(short) != short {
		t.Fatal("a short notification was changed")
	}
}
