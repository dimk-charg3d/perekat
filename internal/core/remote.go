package core

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/charg3d/perekat/internal/input"
	"github.com/charg3d/perekat/internal/link"
	"github.com/charg3d/perekat/internal/protocol"
)

const (
	// injectorWarmup is how long a new virtual mouse takes to be picked up by
	// the system. Events are dropped meanwhile: replayed late, they would
	// arrive as one fast jerk.
	injectorWarmup = 300 * time.Millisecond
)

// remote is an active remote-control session: the local mouse is captured and
// its events go to one device.
type remote struct {
	target string
	events chan input.Event
	stop   func()
	quit   chan struct{}
}

func (c *Core) handleInput(l *link.Link, p protocol.Packet) {
	var e input.Event
	if err := json.Unmarshal(p.Body, &e); err != nil {
		return
	}
	if !c.acceptsInput(l.Peer.DeviceID) {
		return
	}
	c.injectMu.Lock()
	defer c.injectMu.Unlock()
	if !c.ensureInjector() || (e.IsMotion() && time.Now().Before(c.injectorReady)) {
		return
	}
	c.noteKey(e)
	if err := c.injector.Inject(e); err != nil {
		c.log.Warn("mouse event was not delivered", "err", err)
	}
}

// prepareInjector creates the virtual mouse ahead of time for a device that
// may take control, so its first movements are not lost to the warm-up.
func (c *Core) prepareInjector() {
	go func() {
		c.injectMu.Lock()
		defer c.injectMu.Unlock()
		c.ensureInjector()
	}()
}

// ensureInjector creates the virtual mouse on first use. It must be called
// with c.injectMu held.
func (c *Core) ensureInjector() bool {
	if c.injector != nil {
		return true
	}
	inj, err := input.NewInjector()
	if err != nil {
		c.log.Warn("cannot control the local mouse", "err", err)
		return false
	}
	c.injector = inj
	c.injectorReady = time.Now().Add(injectorWarmup)
	return true
}

// Remote toggles remote control of a device: while it is on, the local mouse
// moves that device's pointer instead of ours. Turning it on for another device
// moves the session there. It reports whether a session is now active.
func (c *Core) Remote(query string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	id, err := c.find(query)
	if err != nil {
		return false, err
	}
	if c.remote != nil {
		same := c.remote.target == id
		c.stopRemote()
		if same {
			return false, nil
		}
	}

	d := c.devices[id]
	if d == nil || d.link == nil {
		return false, errors.New("device is not connected")
	}
	if !c.trust.Matches(id, d.link.Cert.Raw) {
		return false, errors.New("device is not paired")
	}
	if !accepts(d.identity, protocol.TypeInput) {
		return false, errors.New("device cannot be controlled with a mouse")
	}

	input.SetSpeed(c.peerSync(id).Speed)
	r := &remote{target: id, events: make(chan input.Event, 1024), quit: make(chan struct{})}
	// Capture callbacks must not block: if the network stalls, drop events.
	r.stop, err = input.StartCapture(func(e input.Event) {
		select {
		case r.events <- e:
		default:
		}
	}, func() { go c.leaveRemote(id) })
	if err != nil {
		return false, err
	}
	c.remote = r
	go c.pump(r, d.link)
	c.log.Info("remote control on", "device", d.identity.DeviceName)
	return true, nil
}

// RemoteOff ends the remote-control session, if any.
func (c *Core) RemoteOff() {
	c.mu.Lock()
	target := ""
	if c.remote != nil {
		target = c.remote.target
	}
	c.mu.Unlock()
	if target != "" {
		c.leaveRemote(target)
	}
}

// stopRemote must be called with c.mu held.
func (c *Core) stopRemote() {
	r := c.remote
	if r == nil {
		return
	}
	c.remote = nil
	r.stop()
	close(r.quit)
	c.log.Info("remote control off")
}

// pump forwards captured events, merging movements that pile up while a
// packet is being written.
func (c *Core) pump(r *remote, l *link.Link) {
	fine := accepts(l.Peer, protocol.TypeScroll)
	scroll, hscroll := 0, 0
	for {
		var batch []input.Event
		select {
		case <-r.quit:
			return
		case e := <-r.events:
			batch = append(batch, e)
		}
		for more := true; more; {
			select {
			case e := <-r.events:
				last := &batch[len(batch)-1]
				if e.IsMotion() && last.IsMotion() {
					last.DX += e.DX
					last.DY += e.DY
					last.Wheel += e.Wheel
					last.HWheel += e.HWheel
					last.Scroll += e.Scroll
					last.HScroll += e.HScroll
				} else {
					batch = append(batch, e)
				}
			default:
				more = false
			}
		}
		for _, e := range batch {
			if !fine && (e.Scroll != 0 || e.HScroll != 0) {
				// An older perekat knows only whole notches of the wheel.
				scroll += e.Scroll
				hscroll += e.HScroll
				e.Wheel += scroll / 120
				e.HWheel += hscroll / 120
				scroll %= 120
				hscroll %= 120
				e.Scroll, e.HScroll = 0, 0
				if e == (input.Event{}) {
					continue
				}
			}
			if err := send(l, protocol.TypeInput, e); err != nil {
				c.mu.Lock()
				if c.remote == r {
					c.stopRemote()
				}
				c.mu.Unlock()
				return
			}
		}
	}
}

// find resolves a device id or a case-insensitive device name.
