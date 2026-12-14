package core

import (
	"fmt"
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

func TestClipCommands(t *testing.T) {
	list := map[string]commandEntry{}
	for i := 0; i < commandListMaxEntries+10; i++ {
		list[fmt.Sprintf("key-%d", i)] = commandEntry{Name: "name", Command: "command"}
	}
	big := strings.Repeat("x", 1<<20)
	list["huge"] = commandEntry{Name: big, Command: big}

	got := clipCommands(list)
	if len(got) > commandListMaxEntries {
		t.Fatalf("kept %d entries, want at most %d", len(got), commandListMaxEntries)
	}
	for _, e := range got {
		if len(e.Name) > commandNameMax || len(e.Command) > commandLineMax {
			t.Fatalf("entry was not clipped: %d %d", len(e.Name), len(e.Command))
		}
	}
}
