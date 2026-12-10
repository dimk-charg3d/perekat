package core

import (
	"testing"

	"github.com/charg3d/perekat/internal/feature"
	"github.com/charg3d/perekat/internal/protocol"
)

// perekatPeer is an identity that declares it runs perekat.
func perekatPeer(types ...string) protocol.Identity {
	if len(types) == 0 {
		types = []string{protocol.TypePeer}
	}
	return protocol.Identity{
		IncomingCapabilities: types,
		OutgoingCapabilities: types,
	}
}

func TestNegotiateWithoutHelloDefaultsToV1(t *testing.T) {
	self := []feature.Capability{
		{Name: "compute", Version: feature.Version{Major: 3}, MinPeer: feature.Version{Major: 1}},
	}
	peer := Negotiate(self, perekatPeer(), nil)
	if !peer.Supports("compute", 1) {
		t.Fatalf("without a hello every feature should be version 1, got %v", peer.Features)
	}
	if peer.Supports("compute", 2) {
		t.Fatal("version 1 must not satisfy a minimum of 2")
	}
}

func TestNegotiateTakesMinimumFeatureVersion(t *testing.T) {
	self := []feature.Capability{
		{Name: "compute", Version: feature.Version{Major: 3}},
		{Name: "mcp", Version: feature.Version{Major: 2}},
	}
	hello := &Caps{Features: map[string]int{"compute": 1, "mcp": 5}}
	peer := Negotiate(self, perekatPeer(), hello)
	if got := peer.Features["compute"]; got != 1 {
		t.Fatalf("compute = %d, want min(3, 1) = 1", got)
	}
	if got := peer.Features["mcp"]; got != 2 {
		t.Fatalf("mcp = %d, want min(2, 5) = 2", got)
	}
}

func TestNegotiateClampsLimitsToMinimum(t *testing.T) {
	local := DefaultLimits()
	hello := &Caps{Limits: Limits{
		MaxPacket:    local.MaxPacket - 1,
		StreamWindow: local.StreamWindow / 2,
		MaxStreams:   1,
		MaxTasks:     2,
	}}
	peer := Negotiate(nil, perekatPeer(), hello)
	want := Limits{
		MaxPacket:    local.MaxPacket - 1,
		StreamWindow: local.StreamWindow / 2,
		MaxStreams:   1,
		MaxTasks:     2,
	}
	if peer.Limits != want {
		t.Fatalf("limits = %+v, want %+v", peer.Limits, want)
	}
}

func TestNegotiateKeepsLocalLimitWhenPeerIsHigher(t *testing.T) {
	local := DefaultLimits()
	hello := &Caps{Limits: Limits{
		MaxPacket:    local.MaxPacket + 1,
		StreamWindow: local.StreamWindow + 1,
		MaxStreams:   local.MaxStreams + 1,
		MaxTasks:     local.MaxTasks + 1,
	}}
	peer := Negotiate(nil, perekatPeer(), hello)
	if peer.Limits != local {
		t.Fatalf("limits = %+v, want local %+v", peer.Limits, local)
	}
}

func TestNegotiateIgnoresZeroLimit(t *testing.T) {
	// An absent JSON field decodes to zero; it must not disable the feature.
	peer := Negotiate(nil, perekatPeer(), &Caps{})
	if peer.Limits != DefaultLimits() {
		t.Fatalf("limits = %+v, want defaults", peer.Limits)
	}
}

func TestPeerCapsSupports(t *testing.T) {
	p := PeerCaps{Features: map[string]int{"stream": 2}}
	cases := []struct {
		feature string
		min     int
		want    bool
	}{
		{"stream", 1, true},
		{"stream", 2, true},
		{"stream", 3, false},
		{"missing", 1, false},
	}
	for _, tc := range cases {
		if got := p.Supports(tc.feature, tc.min); got != tc.want {
			t.Errorf("Supports(%q, %d) = %v, want %v", tc.feature, tc.min, got, tc.want)
		}
	}
}

func TestNegotiateForeignPeerHasNoFeatures(t *testing.T) {
	self := []feature.Capability{
		{Name: "compute", Version: feature.Version{Major: 3}},
		{Name: "mcp", Version: feature.Version{Major: 2}},
	}
	peer := Negotiate(self, protocol.Identity{}, nil)
	if len(peer.Features) != len(self) {
		t.Fatalf("features = %v, want one entry per local feature", peer.Features)
	}
	for _, cap := range self {
		if got := peer.Features[cap.Name]; got != 0 {
			t.Errorf("%s = %d, want 0 for a peer that does not speak perekat", cap.Name, got)
		}
		if peer.Supports(cap.Name, 1) {
			t.Errorf("%s should be disabled for a foreign peer", cap.Name)
		}
	}
}

func TestNegotiateIgnoresCapsFromForeignPeer(t *testing.T) {
	self := []feature.Capability{
		{Name: "compute", Version: feature.Version{Major: 3}},
	}
	hello := &Caps{
		Features: map[string]int{"compute": 3},
		Limits:   Limits{MaxTasks: 1},
	}
	peer := Negotiate(self, protocol.Identity{}, hello)
	if got := peer.Features["compute"]; got != 0 {
		t.Fatalf("a foreign peer's caps must be ignored: compute = %d, want 0", got)
	}
	if peer.Limits != DefaultLimits() {
		t.Fatalf("a foreign peer's limits must be ignored: %+v", peer.Limits)
	}
}

func TestNegotiatePerekatHelloOmitsFeature(t *testing.T) {
	self := []feature.Capability{
		{Name: "compute", Version: feature.Version{Major: 3}},
		{Name: "mcp", Version: feature.Version{Major: 2}},
	}
	hello := &Caps{Features: map[string]int{"compute": 2}}
	peer := Negotiate(self, perekatPeer(), hello)
	if got := peer.Features["compute"]; got != 2 {
		t.Fatalf("compute = %d, want min(3, 2) = 2", got)
	}
	if got := peer.Features["mcp"]; got != 0 {
		t.Fatalf("mcp = %d, want 0 because the hello omitted it", got)
	}
	if peer.Supports("mcp", 1) {
		t.Fatal("a feature absent from the hello must be disabled")
	}
}

func TestNegotiateTracksDirectionalCapabilities(t *testing.T) {
	id := protocol.Identity{
		IncomingCapabilities: []string{protocol.TypePeer, protocol.TypePing},
		OutgoingCapabilities: []string{protocol.TypePeer},
	}
	peer := Negotiate(nil, id, nil)
	if !peer.CanReceive[protocol.TypePing] {
		t.Fatal("the peer announced it can receive ping")
	}
	if peer.CanSend[protocol.TypePing] {
		t.Fatal("the peer did not announce it can send ping")
	}
}
