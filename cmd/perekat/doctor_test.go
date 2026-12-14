package main

import (
	"strings"
	"testing"

	"github.com/charg3d/perekat/internal/core"
)

func TestDeviceHealthLine(t *testing.T) {
	offline := core.DeviceInfo{ID: "id-1", Name: "Phone", Paired: true, Health: &core.LinkHealth{Transport: "offline", Reconnects: 2}}
	line := deviceHealthLine(offline)
	for _, want := range []string{"Phone", "id-1", "offline", "paired"} {
		if !strings.Contains(line, want) {
			t.Errorf("offline line %q does not mention %q", line, want)
		}
	}

	relayed := core.DeviceInfo{ID: "id-2", Name: "Laptop", Paired: true, Health: &core.LinkHealth{
		Transport: "relay", RTTMs: 38, UptimeSec: 90, Reconnects: 3, Streams: true, ActiveStreams: 2,
	}}
	line = deviceHealthLine(relayed)
	for _, want := range []string{"relay", "38 ms", "1m30s", "3 reconnect", "2 active"} {
		if !strings.Contains(line, want) {
			t.Errorf("relay line %q does not mention %q", line, want)
		}
	}

	// A device without telemetry still gets a readable line.
	line = deviceHealthLine(core.DeviceInfo{ID: "id-3", Name: "Tablet"})
	if !strings.Contains(line, "Tablet") || !strings.Contains(line, "unpaired") {
		t.Errorf("plain line = %q", line)
	}
}
