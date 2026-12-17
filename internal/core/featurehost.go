package core

import (
	"context"
	"fmt"

	"github.com/charg3d/perekat/internal/feature"
	"github.com/charg3d/perekat/internal/link"
	"github.com/charg3d/perekat/internal/protocol"
)

// FeatureDevices exposes the device registry to modules through the narrow
// feature.DeviceView contract. It is the same state the UI and IPC read, so a
// module that records a battery level updates what everybody sees.
func (c *Core) FeatureDevices() feature.DeviceView { return featureDevices{c: c} }

type featureDevices struct{ c *Core }

func (v featureDevices) List() []feature.DeviceInfo {
	v.c.mu.Lock()
	defer v.c.mu.Unlock()
	var out []feature.DeviceInfo
	for id, d := range v.c.devices {
		if d.link != nil {
			out = append(out, v.c.featureInfo(id, d))
		}
	}
	return out
}

func (v featureDevices) Get(id string) (feature.DeviceInfo, bool) {
	v.c.mu.Lock()
	defer v.c.mu.Unlock()
	d := v.c.devices[id]
	if d == nil {
		return feature.DeviceInfo{}, false
	}
	return v.c.featureInfo(id, d), true
}

func (v featureDevices) Paired(id string) bool {
	_, ok := v.c.trust.Get(id)
	return ok
}

func (v featureDevices) Update(id string, fn func(*feature.DeviceInfo)) bool {
	if fn == nil {
		return false
	}
	v.c.mu.Lock()
	defer v.c.mu.Unlock()
	d := v.c.devices[id]
	if d == nil {
		return false
	}
	info := v.c.featureInfo(id, d)
	fn(&info)
	d.identity.DeviceName = info.Name
	d.identity.DeviceType = info.Type
	d.battery = info.Battery
	d.commands = info.Commands
	return true
}

// featureInfo converts one device. The caller holds c.mu.
func (c *Core) featureInfo(id string, d *device) feature.DeviceInfo {
	_, paired := c.trust.Get(id)
	info := feature.DeviceInfo{
		ID:       id,
		Name:     d.identity.DeviceName,
		Type:     d.identity.DeviceType,
		Paired:   paired,
		Battery:  d.battery,
		Commands: d.commands,
	}
	return info
}

// FeaturePeer converts a protocol identity and its negotiated caps.
func FeaturePeer(id protocol.Identity, caps PeerCaps, paired bool) feature.Peer {
	peer := feature.Peer{
		ID:       id.DeviceID,
		Name:     id.DeviceName,
		Type:     id.DeviceType,
		Paired:   paired,
		Features: make(map[string]feature.Version, len(caps.Features)),
	}
	for name, major := range caps.Features {
		peer.Features[name] = feature.Version{Major: major}
	}
	return peer
}

// featureLink adapts a link to the handle a module may answer on.
type featureLink struct{ l *link.Link }

func (f featureLink) Send(packetType string, body any) error {
	return send(f.l, packetType, body)
}

func (f featureLink) DeviceID() string { return f.l.Peer.DeviceID }
func (f featureLink) IsRelay() bool    { return f.l.Relayed }

// SendTo sends a packet to a connected device on its current link. A device
// that does not accept the packet type is skipped, as the packet path did.
func (c *Core) SendTo(deviceID, packetType string, body any) error {
	c.mu.Lock()
	d := c.devices[deviceID]
	var l *link.Link
	if d != nil {
		l = d.link
	}
	c.mu.Unlock()
	if l == nil {
		return fmt.Errorf("device %q is not connected", deviceID)
	}
	if !accepts(l.Peer, packetType) {
		return nil
	}
	return send(l, packetType, body)
}

// UseModules lets the registry handle the packet types its modules declared
// before the core's own routing table.
func (c *Core) UseModules(reg *feature.Registry) {
	c.mu.Lock()
	c.modules = reg
	c.mu.Unlock()
}

// featurePeer converts the peer of a link with its negotiated caps.
func (c *Core) featurePeer(l *link.Link) feature.Peer {
	c.mu.Lock()
	d := c.devices[l.Peer.DeviceID]
	var caps PeerCaps
	if d != nil && d.link == l {
		caps = d.caps
	}
	c.mu.Unlock()
	return FeaturePeer(l.Peer, caps, c.trust.Matches(l.Peer.DeviceID, l.Cert.Raw))
}

// dispatchModule offers a packet to the modules and reports whether one took
// it. A module error is logged and does not break the link.
func (c *Core) dispatchModule(l *link.Link, p protocol.Packet) bool {
	c.mu.Lock()
	reg := c.modules
	c.mu.Unlock()
	if reg == nil {
		return false
	}
	fp := feature.Packet{
		Type:        p.Type,
		DeviceID:    l.Peer.DeviceID,
		Body:        p.Body,
		PayloadSize: p.PayloadSize,
		Peer:        c.featurePeer(l),
		Link:        featureLink{l: l},
	}
	if p.PayloadTransferInfo != nil {
		fp.Port = p.PayloadTransferInfo.Port
		fp.Payload = &feature.PayloadTransferInfo{Port: p.PayloadTransferInfo.Port, Size: p.PayloadSize}
	}
	handled, err := reg.Dispatch(context.Background(), fp)
	if err != nil {
		c.log.Debug("module failed", "device", l.Peer.DeviceName, "type", p.Type, "err", err)
	}
	return handled
}

// moduleConnected and moduleDisconnected tell the modules about a peer coming
// and going.
func (c *Core) moduleConnected(l *link.Link) {
	c.mu.Lock()
	reg := c.modules
	c.mu.Unlock()
	if reg != nil {
		reg.Connected(context.Background(), c.featurePeer(l))
	}
}

func (c *Core) moduleDisconnected(l *link.Link) {
	c.mu.Lock()
	reg := c.modules
	c.mu.Unlock()
	if reg != nil {
		reg.Disconnected(c.featurePeer(l))
	}
}
