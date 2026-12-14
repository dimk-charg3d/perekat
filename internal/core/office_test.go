package core

import (
	"strings"
	"testing"
)

func TestSharedStringsCapped(t *testing.T) {
	var s sharedStrings
	big := strings.Repeat("x", 1<<20)
	for i := 0; i < sharedStringsMax+10; i++ {
		s.add(big)
	}
	if len(s.list) > sharedStringsMax {
		t.Fatalf("kept %d strings, want at most %d", len(s.list), sharedStringsMax)
	}
	if s.bytes > sharedTotalMax {
		t.Fatalf("kept %d bytes, want at most %d", s.bytes, sharedTotalMax)
	}
	for _, text := range s.list {
		if len(text) > sharedStringMax {
			t.Fatalf("one string is %d bytes, want at most %d", len(text), sharedStringMax)
		}
	}
}
