package mcp

import "testing"

func TestSensitive(t *testing.T) {
	cases := map[string]bool{
		"hello world":           false,
		"https://example.com/a": false,
		"password=hunter2":      true,
		"API_KEY: abc123":       true,
		"Authorization: Bearer abcdefghijklmnopqrstuvwxyz": true,
		"-----BEGIN OPENSSH PRIVATE KEY-----":              true,
		"ghp_abcdefghijklmnopqrstuv":                       true,
		"4111 1111 1111 1111":                              true,
	}
	for text, want := range cases {
		if got := Sensitive(text); got != want {
			t.Errorf("Sensitive(%q) = %v, want %v", text, got, want)
		}
	}
}
