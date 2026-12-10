//go:build linux && !phone

package input

import (
	"os"
	"testing"
)

func TestHasBit(t *testing.T) {
	bits := []byte{0b00000101, 0b10000000}
	cases := []struct {
		n    int
		want bool
	}{
		{0, true}, {1, false}, {2, true}, {7, false},
		{8, false}, {15, true},
		{16, false}, {100, false},
	}
	for _, tc := range cases {
		if got := hasBit(bits, tc.n); got != tc.want {
			t.Errorf("hasBit(%d) = %v, want %v", tc.n, got, tc.want)
		}
	}
}

func TestNewInjector(t *testing.T) {
	if _, err := os.Stat("/dev/uinput"); err != nil {
		t.Skip("needs /dev/uinput and access to it")
	}
	inj, err := NewInjector()
	if err != nil {
		t.Skipf("cannot create a virtual mouse: %v", err)
	}
	defer inj.Close()
	// An empty event only ends a report: it moves nothing on the real desktop.
	if err := inj.Inject(Event{}); err != nil {
		t.Fatalf("Inject: %v", err)
	}
}

func TestStartCapture(t *testing.T) {
	// Capturing grabs every mouse and keyboard of the machine, which would
	// make an automated test take over the session it runs in.
	t.Skip("takes exclusive hold of the real input devices; not safe in an automated test")
}
