package core

import (
	"encoding/json"

	"github.com/charg3d/perekat/internal/feature"
	"github.com/charg3d/perekat/internal/link"
	"github.com/charg3d/perekat/internal/protocol"
)

// CapsVersion is the version of the perekat.caps body format.
const CapsVersion = 1

// Caps is the body of a perekat.caps packet: the feature versions and the
// limits a device offers to its peer.
type Caps struct {
	V        int            `json:"v,omitempty"`
	Features map[string]int `json:"features,omitempty"`
	Limits   Limits         `json:"limits,omitempty"`
}

// Limits are the capacities of one side. The values a peer sends describe what
// it can receive, so a sender must stay within them; the local side also stays
// within its own.
type Limits struct {
	MaxPacket    int `json:"maxPacket,omitempty"`
	StreamWindow int `json:"streamWindow,omitempty"`
	MaxStreams   int `json:"maxStreams,omitempty"`
	MaxTasks     int `json:"maxTasks,omitempty"`
}

// PeerCaps is what was negotiated with one peer.
type PeerCaps struct {
	// CanReceive maps a packet type to whether the peer accepts it.
	CanReceive map[string]bool
	// CanSend maps a packet type to whether the peer sends it.
	CanSend map[string]bool
	// Features is the effective version of each feature: min(local, remote).
	Features map[string]int
	// Limits is min(local, remote) for each capacity.
	Limits Limits
}

// Supports reports whether a feature was negotiated at least at version min.
// It only refines what the peer announced: callers must also pass the
// feature's MinPeer and check CanReceive or CanSend for the direction of the
// packet before using it.
func (p PeerCaps) Supports(feature string, min int) bool {
	return p.Features[feature] >= min
}

// DefaultLimits are the capacities of this build before a peer says otherwise.
// MaxPacket matches the maximum packet of link. StreamWindow is the initial
// stream credit, MaxStreams the concurrent streams per device and MaxTasks the
// concurrent tasks.
func DefaultLimits() Limits {
	return Limits{
		MaxPacket:    32 << 20,
		StreamWindow: 1 << 20,
		MaxStreams:   64,
		MaxTasks:     16,
	}
}

// The names of the features this core offers. The strings are the protocol
// names, so they must not change: a peer matches them as they are.
const (
	capScreen  = "screen"
	capCompute = "compute"
	capFS      = "files"
	capInput   = "input"
)

// LocalCapabilities lists the feature versions this core build offers. It is
// the default set until modules are wired into the daemon through the feature
// registry.
func LocalCapabilities() []feature.Capability {
	one := feature.Version{Major: 1}
	return []feature.Capability{
		{Name: "clipboard", Version: one, MinPeer: one},
		{Name: capFS, Version: one, MinPeer: one},
		{Name: capInput, Version: one, MinPeer: one},
		{Name: capScreen, Version: one, MinPeer: one},
		{Name: capCompute, Version: one, MinPeer: one},
		{Name: "stream", Version: one, MinPeer: one},
		{Name: "task", Version: one, MinPeer: one},
	}
}

// NewCaps builds the caps to send for the given local capabilities and limits.
func NewCaps(self []feature.Capability, limits Limits) Caps {
	c := Caps{V: CapsVersion, Features: make(map[string]int, len(self)), Limits: limits}
	for _, cap := range self {
		c.Features[cap.Name] = cap.Version.Major
	}
	return c
}

// Negotiate resolves the capabilities shared with a peer. A device that does
// not declare perekat.peer speaks another protocol: every feature is version 0
// (disabled) and only its declared packet types are tracked in CanReceive and
// CanSend. A perekat peer without a perekat.caps hello defaults every feature
// to version 1, so an older perekat peer keeps working instead of being
// switched off. When a hello is present the version of a feature is
// min(local, hello) and a feature the hello omits is 0. Limits are clamped to
// the smaller of the two, and an absent (zero) limit means "no statement".
//
// The feature version is a refinement, not a substitute for checking the
// packet type: callers must still consult CanReceive before sending.
func Negotiate(self []feature.Capability, id protocol.Identity, hello *Caps) PeerCaps {
	p := PeerCaps{
		CanReceive: make(map[string]bool, len(id.IncomingCapabilities)),
		CanSend:    make(map[string]bool, len(id.OutgoingCapabilities)),
		Features:   make(map[string]int, len(self)),
		Limits:     DefaultLimits(),
	}
	for _, typ := range id.IncomingCapabilities {
		p.CanReceive[typ] = true
	}
	for _, typ := range id.OutgoingCapabilities {
		p.CanSend[typ] = true
	}

	perekat := speaksPerekat(id)
	if !perekat {
		hello = nil
	}

	for _, cap := range self {
		remote := 0 // foreign peers support no perekat feature
		if perekat {
			remote = 1 // perekat peers without caps negotiate at the base version
		}
		if hello != nil {
			remote = hello.Features[cap.Name]
		}
		p.Features[cap.Name] = min(cap.Version.Major, remote)
	}

	if hello != nil {
		p.Limits = clampLimits(p.Limits, hello.Limits)
	}
	return p
}

// clampLimits keeps the smaller positive value of each capacity.
func clampLimits(local, remote Limits) Limits {
	return Limits{
		MaxPacket:    clampLimit(local.MaxPacket, remote.MaxPacket),
		StreamWindow: clampLimit(local.StreamWindow, remote.StreamWindow),
		MaxStreams:   clampLimit(local.MaxStreams, remote.MaxStreams),
		MaxTasks:     clampLimit(local.MaxTasks, remote.MaxTasks),
	}
}

func clampLimit(local, remote int) int {
	if remote <= 0 {
		return local
	}
	return min(local, remote)
}

// handleCaps negotiates capabilities when a paired peer announces them.
func (c *Core) handleCaps(l *link.Link, p protocol.Packet) {
	var hello Caps
	if err := json.Unmarshal(p.Body, &hello); err != nil {
		c.log.Debug("bad caps packet", "device", l.Peer.DeviceName, "err", err)
		return
	}
	if hello.V > CapsVersion {
		c.log.Debug("ignored caps packet: newer format", "device", l.Peer.DeviceName, "v", hello.V, "max", CapsVersion)
		return
	}
	peer := Negotiate(LocalCapabilities(), l.Peer, &hello)
	c.mu.Lock()
	if d := c.devices[l.Peer.DeviceID]; d != nil && d.link == l {
		d.caps = peer
	}
	c.mu.Unlock()
	c.log.Debug("negotiated capabilities", "device", l.Peer.DeviceName, "features", peer.Features)
}

// greetCaps announces this side's capabilities to a perekat peer.
func (c *Core) greetCaps(l *link.Link) {
	if !speaksPerekat(l.Peer) || !accepts(l.Peer, protocol.TypeCaps) {
		return
	}
	if err := send(l, protocol.TypeCaps, NewCaps(LocalCapabilities(), DefaultLimits())); err != nil {
		c.log.Debug("send caps failed", "device", l.Peer.DeviceName, "err", err)
	}
}
