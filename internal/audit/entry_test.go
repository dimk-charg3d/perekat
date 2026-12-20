package audit

import (
	"strings"
	"testing"
)

// TestMatchTextEquivalence pins the allocation-free text match to the
// original definition: needle in the lowercased, space-joined search text.
func TestMatchTextEquivalence(t *testing.T) {
	entries := []Entry{
		{},
		{Client: "Claude-Code", Tool: "fs_read", Device: "Tablet", Path: "/home/User/Project/file-1.go", Decision: "allow", Reason: "the profile allows this"},
		{Client: "cursor", Tool: "screen", Decision: "deny", Error: "disk full"},
		{Frame: "f7", Outcome: "ok", Reason: "KELVIN \u212a"},
		{Reason: "Привет Мир"},
		{Path: "a b", Decision: "c"},
	}
	needles := []string{
		"", "project", "PROJECT", "a b", " b", "b c", "a", "disk full",
		"DISK", "f7", "\u212a", "k", "привет", "ПРИВЕТ", "мир", "x",
		"claude-code tablet", "tablet /home", "-code", "  ",
	}
	for i, e := range entries {
		for _, n := range needles {
			want := n == "" || strings.Contains(e.SearchText(), strings.ToLower(n))
			if got := (Query{Text: n}).Match(e); got != want {
				t.Errorf("entry %d, text %q: Match = %v, want %v", i, n, got, want)
			}
			if got := (Query{Text: n}).prepare().Match(e); got != want {
				t.Errorf("entry %d, text %q: prepared Match = %v, want %v", i, n, got, want)
			}
		}
	}
}

// TestContainsFold checks the ASCII fast path against the Unicode reference,
// including the non-ASCII bytes that lowercase to ASCII (the Kelvin sign).
func TestContainsFold(t *testing.T) {
	cases := []struct {
		haystack, needle string
		want             bool
	}{
		{"", "", true},
		{"abc", "", true},
		{"abc", "b", true},
		{"abc", "B", true},
		{"abc", "d", false},
		{"abc", "abcd", false},
		{"Hello World", "o w", true},
		{"Hello World", "O W", true},
		{"\u212a", "k", true},
		{"k", "\u212a", true},
		{"Привет", "РИВ", true},
		{"Привет", "рив", true},
	}
	for _, tc := range cases {
		if got := containsFold(tc.haystack, tc.needle); got != tc.want {
			t.Errorf("containsFold(%q, %q) = %v, want %v", tc.haystack, tc.needle, got, tc.want)
		}
		if got := strings.Contains(strings.ToLower(tc.haystack), strings.ToLower(tc.needle)); got != tc.want {
			t.Fatalf("reference disagrees for (%q, %q): %v", tc.haystack, tc.needle, got)
		}
	}
}
