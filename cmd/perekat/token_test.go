package main

import (
	"path/filepath"
	"testing"
)

func TestCapabilityPathOverride(t *testing.T) {
	want := filepath.Join(t.TempDir(), "tokens.json")
	t.Setenv(capabilityEnv, want)
	got, err := capabilityPath()
	if err != nil {
		t.Fatalf("capabilityPath: %v", err)
	}
	if got != want {
		t.Fatalf("capabilityPath = %q, want %q", got, want)
	}
}

func TestTokenCommandDispatch(t *testing.T) {
	for _, args := range [][]string{nil, {"nope"}} {
		if err := tokenCommand(args); err == nil {
			t.Errorf("tokenCommand(%v) succeeded, want an error", args)
		}
	}
}
