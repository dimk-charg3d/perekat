package core

import (
	"time"

	"github.com/charg3d/perekat/internal/protocol"
)

// LinkHealth is live telemetry of the connection to one device. It is meant
// for diagnostics, not for decisions: the link itself is the source of truth.
type LinkHealth struct {
	// Transport is "lan", "relay" or "offline".
	Transport string `json:"transport"`
	// RTTMs is the round trip of the last answered heartbeat.
	RTTMs int64 `json:"rttMs,omitempty"`
	// UptimeSec is how long the current link has been up.
	UptimeSec int64 `json:"uptimeSec,omitempty"`
	// Reconnects counts how often the device reconnected since the daemon
	// started.
	Reconnects int `json:"reconnects,omitempty"`
	// Streams is set when both sides negotiated the multiplexed stream layer.
	Streams bool `json:"streams,omitempty"`
	// ActiveStreams is the number of open multiplexed streams.
	ActiveStreams int `json:"activeStreams,omitempty"`
	// LastError is why the previous link ended, if it did not end cleanly.
	LastError string `json:"lastError,omitempty"`
}

// offlineHealth describes a paired device that is not connected right now.
func offlineHealth(d *device) *LinkHealth {
	h := &LinkHealth{Transport: "offline"}
	if d != nil {
		h.Reconnects = d.reconnects
		h.LastError = d.lastError
	}
	return h
}

// health builds the telemetry of a connected device. The caller holds c.mu.
func health(d *device) *LinkHealth {
	h := &LinkHealth{
		Transport:  "lan",
		Reconnects: d.reconnects,
		LastError:  d.lastError,
	}
	if d.link.Relayed {
		h.Transport = "relay"
	}
	if !d.connectedAt.IsZero() {
		h.UptimeSec = int64(time.Since(d.connectedAt).Seconds())
	}
	h.RTTMs = d.link.RTT().Milliseconds()
	h.Streams = d.mux != nil || (d.caps.Supports("stream", 1) && accepts(d.identity, protocol.TypeStream))
	if d.mux != nil {
		h.ActiveStreams = d.mux.ActiveStreams()
	}
	return h
}
