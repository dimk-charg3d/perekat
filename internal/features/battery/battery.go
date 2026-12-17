// Package battery reports this device's battery to paired devices and keeps
// the charge the others report in the device view.
package battery

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/charg3d/perekat/internal/feature"
	"github.com/charg3d/perekat/internal/protocol"
)

// interval is how often this device's own charge is looked at.
const interval = time.Minute

// Module is the battery feature.
type Module struct {
	host feature.Host

	mu       sync.Mutex
	last     feature.Battery
	known    bool
	interval time.Duration

	wg sync.WaitGroup
}

// New returns the battery module.
func New() *Module { return &Module{} }

func (m *Module) Name() string             { return "battery" }
func (m *Module) Version() feature.Version { return feature.Version{Major: 1} }

func (m *Module) Init(h feature.Host) error {
	if h == nil {
		return errors.New("battery: no host")
	}
	m.host = h
	if err := h.Settings().Register("battery", map[string]any{"intervalSeconds": int(interval / time.Second)}); err != nil {
		return err
	}
	var seconds int
	if _, err := h.Settings().Get("battery", "intervalSeconds", &seconds); err != nil {
		return err
	}
	if seconds <= 0 {
		return errors.New("battery: intervalSeconds must be positive")
	}
	m.interval = time.Duration(seconds) * time.Second
	return nil
}

func (m *Module) Start(ctx context.Context) error {
	if m.host == nil {
		return errors.New("battery: not initialized")
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.run(ctx)
	}()
	return nil
}

func (m *Module) Stop(context.Context) error {
	m.wg.Wait()
	return nil
}

func (m *Module) PacketTypes() []string { return []string{protocol.TypeBattery} }

// HandlePacket records the charge a device reports.
func (m *Module) HandlePacket(_ context.Context, p feature.Packet) error {
	var b feature.Battery
	if err := json.Unmarshal(p.Body, &b); err != nil || b.Charge < 0 {
		return nil
	}
	m.host.Devices().Update(p.DeviceID, func(d *feature.DeviceInfo) {
		d.Battery = &b
	})
	return nil
}

// Connected sends the current charge to a peer that just came online.
func (m *Module) Connected(_ context.Context, p feature.Peer) error {
	if !p.Paired {
		return nil
	}
	return m.send(p.ID)
}

// Disconnected has nothing to undo: the device view keeps the last charge.
func (m *Module) Disconnected(feature.Peer) {}

// send reports this device's charge to one device, if it has a battery.
func (m *Module) send(deviceID string) error {
	charge, charging, ok := m.host.Desktop().Battery()
	if !ok {
		return nil
	}
	return m.host.Send(deviceID, protocol.TypeBattery, feature.Battery{Charge: charge, Charging: charging})
}

// run watches this device's charge and reports changes to every paired device.
func (m *Module) run(ctx context.Context) {
	t := time.NewTicker(m.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		charge, charging, ok := m.host.Desktop().Battery()
		if !ok {
			continue
		}
		now := feature.Battery{Charge: charge, Charging: charging}
		m.mu.Lock()
		changed := !m.known || now != m.last
		if changed {
			m.last, m.known = now, true
		}
		m.mu.Unlock()
		if !changed {
			continue
		}
		for _, d := range m.host.Devices().List() {
			if d.Paired {
				if err := m.host.Send(d.ID, protocol.TypeBattery, now); err != nil {
					continue
				}
			}
		}
	}
}
