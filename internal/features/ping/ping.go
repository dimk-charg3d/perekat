// Package ping handles the packets that make a device signal, ring or lock:
// the "find my phone" side of the protocol.
package ping

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/charg3d/perekat/internal/feature"
	"github.com/charg3d/perekat/internal/protocol"
)

// Module handles ping, ring and lock packets.
type Module struct{ host feature.Host }

// New returns the module.
func New() *Module { return &Module{} }

func (m *Module) Name() string             { return "ping" }
func (m *Module) Version() feature.Version { return feature.Version{Major: 1} }

func (m *Module) Init(h feature.Host) error {
	if h == nil {
		return errors.New("ping: no host")
	}
	m.host = h
	return nil
}

func (m *Module) Start(context.Context) error { return nil }
func (m *Module) Stop(context.Context) error  { return nil }

func (m *Module) PacketTypes() []string {
	return []string{protocol.TypePing, protocol.TypeRing, protocol.TypeLock}
}

func (m *Module) HandlePacket(_ context.Context, p feature.Packet) error {
	switch p.Type {
	case protocol.TypePing:
		var body struct {
			Message string `json:"message"`
		}
		json.Unmarshal(p.Body, &body)
		if body.Message == "" {
			body.Message = "Пинг!"
		}
		m.host.Log().Info("ping", "device", p.Peer.Name)
		m.host.Desktop().Notify(p.Peer.Name, body.Message)
	case protocol.TypeRing:
		m.host.Log().Info("asked to ring", "device", p.Peer.Name)
		go m.host.Desktop().Ring()
	case protocol.TypeLock:
		m.host.Log().Info("asked to lock", "device", p.Peer.Name)
		go func() { _ = m.host.Desktop().Lock() }()
	}
	return nil
}
