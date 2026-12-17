// Package core tracks devices, their links and their pairing state.
package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charg3d/perekat/internal/discovery"
	"github.com/charg3d/perekat/internal/event"
	"github.com/charg3d/perekat/internal/feature"
	"github.com/charg3d/perekat/internal/input"
	"github.com/charg3d/perekat/internal/link"
	"github.com/charg3d/perekat/internal/protocol"
	"github.com/charg3d/perekat/internal/stream"
	"github.com/charg3d/perekat/internal/task"
	"github.com/charg3d/perekat/internal/trust"
)

const (
	pairTimeout = 30 * time.Second
	// injectorWarmup is how long a new virtual mouse takes to be picked up by
	// the system. Events are dropped meanwhile: replayed late, they would
	// arrive as one fast jerk.
	injectorWarmup = 300 * time.Millisecond
	// maxClockSkew is how far a pair request's timestamp may be from our clock.
	maxClockSkew = 1800
)

type pairState int

const (
	pairNone pairState = iota
	pairRequested
	pairIncoming
)

type device struct {
	identity protocol.Identity
	addr     net.IP
	link     *link.Link

	state pairState
	ts    int64
	gen   int // bumped on every pairing state change, to void stale timeouts
	// pairCert is the certificate the pending request belongs to. The key is
	// derived from it, and an acceptance is only honoured on a link that
	// still presents it.
	pairCert *x509.Certificate

	commands []Command // what the device offers to run
	battery  *Battery
	shares   []Share  // the network folders the device offers
	office   bool     // the device can convert documents for previews
	pointer  bool     // the device can follow its pointer, for a shared mouse
	caps     PeerCaps // negotiated features and limits of the current link

	// mux is the multiplexed stream layer, when both sides support it.
	mux *stream.Mux
	// connectedAt, reconnects, everLinked and lastError feed LinkHealth.
	connectedAt time.Time
	reconnects  int
	everLinked  bool
	lastError   string
}

// DeviceInfo is the externally visible state of one device.
type DeviceInfo struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Type      string `json:"type"`
	Addr      string `json:"addr,omitempty"`
	Connected bool   `json:"connected"`
	Paired    bool   `json:"paired"`
	// Pairing is "requested" while we wait for the peer, "incoming" while the
	// peer waits for us, and empty otherwise.
	Pairing string `json:"pairing,omitempty"`
	// Key is the code both devices show during pairing; it must match.
	Key string `json:"key,omitempty"`
	// Remote is set while this machine's mouse controls the device.
	Remote bool `json:"remote,omitempty"`
	// Relayed is set when the device is reached through the relay server
	// rather than directly.
	Relayed bool `json:"relayed,omitempty"`
	// Foreign is set when the device runs KDE Connect rather than perekat.
	Foreign bool `json:"foreign,omitempty"`
	// CanRemote is set when the device can be put under remote control.
	CanRemote bool `json:"canRemote,omitempty"`
	// CanBrowse is set when the device's files can be browsed.
	CanBrowse bool `json:"canBrowse,omitempty"`
	// Main marks the main device.
	Main bool `json:"main,omitempty"`
	// CanLock is set when the device can be asked to lock its screen.
	CanLock bool `json:"canLock,omitempty"`
	// CanRing is set when the device can be asked to play a sound.
	CanRing  bool      `json:"canRing,omitempty"`
	Commands []Command `json:"commands,omitempty"`
	Battery  *Battery  `json:"battery,omitempty"`
	// Shares are the network folders the device offers.
	Shares []Share `json:"shares,omitempty"`
	// CanConvert is set when the device can convert documents for previews.
	CanConvert bool `json:"canConvert,omitempty"`
	// Health is live telemetry of the link: transport, RTT, uptime and more.
	Health *LinkHealth `json:"health,omitempty"`
}

// remote is an active remote-control session: the local mouse is captured and
// its events go to one device.
type remote struct {
	target string
	events chan input.Event
	stop   func()
	quit   chan struct{}
}

// Core is the device registry of a running daemon.
type Core struct {
	log       *slog.Logger
	links     link.Config
	trust     *trust.Store
	localSPKI []byte
	// bus carries facts about devices, links and settings to whoever
	// listens: the UI, audit and metrics.
	bus *event.Bus

	mu      sync.Mutex
	devices map[string]*device
	dialing map[string]bool
	// dialBackoff and relayBackoff space retries of outgoing dials per device,
	// so a flapping network does not make every device hammer every other.
	dialBackoff  map[string]*backoff
	relayBackoff map[string]*backoff
	remote       *remote
	kvm          kvm

	injectMu      sync.Mutex
	injector      input.Injector
	injectorReady time.Time

	// dir holds the user's configuration, including commands.json.
	dir string

	// OnRefresh, if set, is called to look for devices again.
	OnRefresh func()
	// OnReply, if set, is called when the user asks to answer a message of
	// a phone: the window opens on that phone.
	OnReply func(deviceID string)
	// OnRestart, if set, is called to restart the daemon.
	OnRestart func()

	settingsMu sync.Mutex
	stored     storedSettings

	fsMu      sync.Mutex
	fsPending map[string]chan FSResult

	relayMu  sync.Mutex
	relayCtx context.Context
	relay    *relaySession

	clips    clipHistory
	mirror   mirrorState
	notes    notifications
	clipMu   sync.Mutex
	clip     string
	clipTime int64 // when clip was set, in milliseconds; zero if unknown

	transferMu sync.Mutex
	transfers  []*transfer
	transferID int

	// incoming bounds the connections that may sit in a TLS handshake at
	// once, so an unpaired host cannot exhaust goroutines and buffers.
	incoming chan struct{}

	// tasks runs request/update jobs arriving over the stream layer.
	tasks *task.Registry
	// modules handle the packet types and lifecycle hooks of the platform
	// modules, when the daemon wired them in.
	modules *feature.Registry
}

// maxIncomingHandshakes is how many connections may handshake at once.
const maxIncomingHandshakes = 32

func New(log *slog.Logger, links link.Config, store *trust.Store, dir string) (*Core, error) {
	leaf, err := x509.ParseCertificate(links.Cert.Certificate[0])
	if err != nil {
		return nil, err
	}
	c := &Core{
		log:          log,
		links:        links,
		trust:        store,
		localSPKI:    leaf.RawSubjectPublicKeyInfo,
		bus:          event.New(),
		dir:          dir,
		devices:      map[string]*device{},
		dialing:      map[string]bool{},
		dialBackoff:  map[string]*backoff{},
		relayBackoff: map[string]*backoff{},
		incoming:     make(chan struct{}, maxIncomingHandshakes),
	}
	c.tasks = task.NewRegistry()
	if err := c.tasks.Register("perekat.health", c.taskHealth); err != nil {
		return nil, err
	}
	c.loadSettings()
	return c, nil
}

// Serve accepts incoming links until the listener is closed.
func (c *Core) Serve(ctx context.Context, ln net.Listener) error {
	go func() {
		<-ctx.Done()
		ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if addr, ok := conn.RemoteAddr().(*net.TCPAddr); ok && discovery.SameHost(addr.IP) {
			conn.Close()
			continue
		}
		select {
		case c.incoming <- struct{}{}:
		default:
			// Enough connections are already in the handshake.
			conn.Close()
			continue
		}
		go func() {
			defer func() { <-c.incoming }()
			l, err := c.links.Accept(conn)
			if err != nil {
				c.log.Debug("incoming link failed", "from", conn.RemoteAddr(), "err", err)
				return
			}
			c.attach(l)
		}()
	}
}

// HandlePeer connects to a device heard on the network unless already linked.
func (c *Core) HandlePeer(ctx context.Context, p discovery.Peer) {
	id := p.Identity.DeviceID
	if !speaksPerekat(p.Identity) && !c.foreignAllowed() {
		return
	}
	c.mu.Lock()
	// A device reached through the relay is dialled anyway: a direct link is better.
	if d := c.devices[id]; (d != nil && d.link != nil && (!d.link.Relayed || c.preferRelay())) || c.dialing[id] ||
		!c.backoffFor(c.dialBackoff, id).ready(time.Now()) {
		c.mu.Unlock()
		return
	}
	c.dialing[id] = true
	c.mu.Unlock()

	go func() {
		l, err := c.links.Dial(ctx, p.Addr, p.Identity)
		c.mu.Lock()
		delete(c.dialing, id)
		c.noteDial(c.dialBackoff, id, err)
		c.mu.Unlock()
		if err != nil {
			c.log.Debug("outgoing link failed", "device", p.Identity.DeviceName, "err", err)
			return
		}
		c.attach(l)
	}()
}

// keepNewLink decides whether a newly established link should replace the
// current one for the same device.
func keepNewLink(old, next *link.Link, selfID string, preferRelay bool) bool {
	if old == nil {
		return true
	}
	if old.Relayed != next.Relayed {
		// Never trade a link of the preferred kind for one of the other: by
		// default a direct link for one through the relay.
		return next.Relayed == preferRelay
	}
	// Two perekat devices that hear each other at once both dial, and each
	// would keep a different connection. Agree on the one dialled by the
	// device with the smaller id. Other implementations keep the newest.
	if speaksPerekat(next.Peer) {
		wantDialed := selfID < next.Peer.DeviceID
		if old.Dialed == wantDialed && next.Dialed != wantDialed {
			return false
		}
	}
	return true
}

func (c *Core) attach(l *link.Link) {
	id := l.Peer.DeviceID
	if !speaksPerekat(l.Peer) && !c.foreignAllowed() {
		l.Close()
		return
	}
	if _, paired := c.trust.Get(id); paired && !c.trust.Matches(id, l.Cert.Raw) {
		c.log.Warn("rejected link: certificate differs from the paired one", "device", l.Peer.DeviceName, "addr", l.RemoteIP())
		l.Close()
		return
	}

	c.mu.Lock()
	d := c.devices[id]
	if d == nil {
		d = &device{}
		c.devices[id] = d
	}
	old := d.link
	fresh := old == nil
	if old != nil && !keepNewLink(old, l, c.links.Self.DeviceID, c.preferRelay()) {
		c.mu.Unlock()
		l.Close()
		return
	}
	d.link, d.identity, d.addr = l, l.Peer, l.RemoteIP()
	if d.everLinked {
		d.reconnects++
	}
	d.everLinked = true
	d.connectedAt = time.Now()
	d.lastError = ""
	c.backoffFor(c.dialBackoff, id).ok()
	c.backoffFor(c.relayBackoff, id).ok()
	// Capabilities are negotiated again on every link. A perekat peer that
	// never sends perekat.caps keeps the base version; a foreign peer has no
	// perekat features at all.
	if speaksPerekat(l.Peer) {
		d.caps = Negotiate(LocalCapabilities(), l.Peer, nil)
	} else {
		d.caps = PeerCaps{}
	}
	// A pairing in progress survives the device reconnecting on the same
	// certificate; a different certificate voids it.
	if fresh {
		d.clearPair()
	} else if d.state != pairNone && (d.pairCert == nil || !bytes.Equal(d.pairCert.Raw, l.Cert.Raw)) {
		d.clearPair()
		c.log.Warn("pairing dropped: the device reconnected with a different certificate", "device", l.Peer.DeviceName)
	}
	c.mu.Unlock()

	if old != nil {
		old.Close()
	}
	paired := c.trust.Matches(id, l.Cert.Raw)
	c.log.Info("connected", "device", l.Peer.DeviceName, "addr", l.RemoteIP(), "paired", paired, "relayed", l.Relayed)
	c.bus.PublishTopic(event.TopicDeviceConnected, map[string]any{"id": id, "name": l.Peer.DeviceName})
	if paired {
		c.moduleConnected(l)
		go c.greet(l)
	}
	go c.readLoop(l)
}

func (c *Core) readLoop(l *link.Link) {
	routes := c.packetRoutes()
	mux, streamIn := c.startMux(l)
	if streamIn != nil {
		defer close(streamIn)
	}
	for {
		p, err := l.Receive()
		if errors.Is(err, link.ErrMalformed) {
			continue
		}
		if err != nil {
			break
		}
		if p.Type == stream.TypeStream && streamIn != nil {
			select {
			case streamIn <- p:
			case <-mux.Done():
			}
			continue
		}
		if p.Type == protocol.TypePair {
			c.handlePair(l, p)
			continue
		}
		// Everything but pairing is only accepted from paired devices.
		if !c.trust.Matches(l.Peer.DeviceID, l.Cert.Raw) {
			c.log.Debug("ignored packet from an unpaired device", "device", l.Peer.DeviceName, "type", p.Type)
			continue
		}
		if c.dispatchModule(l, p) {
			continue
		}
		if h, ok := routes[p.Type]; ok {
			h(l, p)
			continue
		}
		if reason, ok := ignoredPackets[p.Type]; ok {
			c.log.Debug("unhandled packet", "device", l.Peer.DeviceName, "type", p.Type, "reason", reason)
			continue
		}
		c.log.Debug("unhandled packet", "device", l.Peer.DeviceName, "type", p.Type)
	}
	l.Close()
	if mux != nil {
		mux.Close()
		c.mu.Lock()
		d := c.devices[l.Peer.DeviceID]
		if d != nil && d.mux == mux {
			d.mux = nil
		}
		c.mu.Unlock()
		c.bus.PublishTopic(event.TopicStreamClosed, map[string]any{"id": l.Peer.DeviceID})
	}
	c.noteDisconnected(l)
}

// noteDisconnected clears the link of a device if it is still the current
// one and publishes the fact.
func (c *Core) noteDisconnected(l *link.Link) {
	c.mu.Lock()
	d := c.devices[l.Peer.DeviceID]
	current := d != nil && d.link == l
	if current {
		d.link = nil
		d.caps = PeerCaps{}
		d.clearPair()
		if c.remote != nil && c.remote.target == l.Peer.DeviceID {
			c.stopRemote()
		}
	}
	c.mu.Unlock()
	if !current {
		return
	}
	c.log.Info("disconnected", "device", l.Peer.DeviceName)
	c.bus.PublishTopic(event.TopicDeviceDisconnected, map[string]any{"id": l.Peer.DeviceID, "name": l.Peer.DeviceName})
	c.bus.PublishTopic(event.TopicLinkClosed, map[string]any{"id": l.Peer.DeviceID})
	c.moduleDisconnected(l)
	// Do not wait for the next discovery round: if a relay is configured, try
	// it now so a lost direct link hands over immediately.
	if s := c.currentRelay(); s != nil {
		go c.relayDial(s, l.Peer)
	}
}

// Events is the bus of facts about devices, links and settings.
func (c *Core) Events() *event.Bus {
	return c.bus
}

// Tasks is the registry that serves task requests coming over the stream layer.
func (c *Core) Tasks() *task.Registry {
	return c.tasks
}

func (c *Core) handlePair(l *link.Link, p protocol.Packet) {
	var body protocol.Pair
	if err := json.Unmarshal(p.Body, &body); err != nil {
		c.log.Debug("bad pair packet", "device", l.Peer.DeviceName, "err", err)
		return
	}
	id, name := l.Peer.DeviceID, l.Peer.DeviceName

	c.mu.Lock()
	defer c.mu.Unlock()
	d := c.devices[id]
	if d == nil || d.link != l {
		return
	}
	_, paired := c.trust.Get(id)

	if !body.Pair {
		switch {
		case paired:
			c.forget(id)
			c.log.Info("unpaired by the other device", "device", name)
		case d.state == pairRequested:
			c.log.Info("pair request was refused", "device", name)
		}
		d.clearPair()
		return
	}

	// An acceptance carries no timestamp: it answers a request of ours.
	if body.Timestamp == 0 {
		if d.state != pairRequested {
			// A stale or replayed acceptance must never start a pairing.
			c.log.Debug("ignored pair acceptance with no pending request", "device", name)
			return
		}
		if d.pairCert == nil || !bytes.Equal(d.pairCert.Raw, l.Cert.Raw) {
			c.log.Warn("ignored pair acceptance: the certificate changed", "device", name)
			return
		}
		if speaksPerekat(l.Peer) && !sameKey(body.Key, c.key(d.pairCert, d.ts)) {
			c.log.Warn("ignored pair acceptance: the key does not match", "device", name)
			return
		}
		if err := c.remember(l); err != nil {
			return
		}
		d.clearPair()
		c.log.Info("paired", "device", name)
		return
	}

	// A request carries the sender's clock.
	if skew := time.Now().Unix() - body.Timestamp; skew > maxClockSkew || skew < -maxClockSkew {
		c.log.Warn("ignored pair request: clocks differ too much", "device", name)
		return
	}
	if paired {
		// A request from a paired device must not demote it to a decision.
		c.log.Info("ignored pair request from an already paired device", "device", name)
		return
	}
	// Both sides may have asked at once. Each side already has the user's
	// consent for its own request, so the crossed requests complete the
	// pairing, but only on the certificate the request was pinned to.
	if d.state == pairRequested {
		if d.pairCert == nil || !bytes.Equal(d.pairCert.Raw, l.Cert.Raw) {
			c.log.Warn("ignored crossed pair request: the certificate changed", "device", name)
			return
		}
		if err := c.remember(l); err != nil {
			return
		}
		d.clearPair()
		c.log.Info("paired", "device", name)
		return
	}
	// While a request waits for the user, a second link claiming the same
	// device id with another certificate must not replace it.
	if d.pairCert != nil && !bytes.Equal(d.pairCert.Raw, l.Cert.Raw) {
		c.log.Warn("ignored pair request from a second certificate", "device", name)
		return
	}
	if d.state == pairIncoming && d.ts == body.Timestamp {
		return // the same request again
	}
	d.pairCert = l.Cert
	c.expire(d, d.setState(pairIncoming, body.Timestamp))
	c.log.Info("pair request received; accept it with its key", "device", name, "key", c.key(d.pairCert, body.Timestamp))
}

// setState changes the pairing state and returns its generation.
func (d *device) setState(s pairState, ts int64) int {
	d.state, d.ts = s, ts
	d.gen++
	return d.gen
}

// clearPair cancels a pending request and forgets the certificate it pinned.
func (d *device) clearPair() {
	d.pairCert = nil
	d.setState(pairNone, 0)
}

// expire cancels a pending pairing if it is still pending after pairTimeout.
func (c *Core) expire(d *device, gen int) {
	time.AfterFunc(pairTimeout, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if d.gen == gen {
			d.clearPair()
			c.log.Info("pairing timed out", "device", d.identity.DeviceName)
		}
	})
}

func (c *Core) remember(l *link.Link) error {
	go c.greet(l)
	err := c.trust.Add(trust.Entry{ID: l.Peer.DeviceID, Name: l.Peer.DeviceName, Type: l.Peer.DeviceType, Cert: l.Cert.Raw})
	if err != nil {
		c.log.Error("cannot save pairing", "err", err)
		return err
	}
	c.bus.PublishTopic(event.TopicDevicePaired, map[string]any{"id": l.Peer.DeviceID, "name": l.Peer.DeviceName})
	return nil
}

func (c *Core) forget(id string) {
	if err := c.trust.Remove(id); err != nil {
		c.log.Error("cannot remove pairing", "err", err)
	}
	c.bus.PublishTopic(event.TopicDeviceUnpaired, map[string]any{"id": id})
}

// key derives the code shown on both devices during pairing: a hash of the two
// public keys, larger first, and the timestamp of the request.
func (c *Core) key(cert *x509.Certificate, ts int64) string {
	if cert == nil {
		return ""
	}
	a, b := c.localSPKI, cert.RawSubjectPublicKeyInfo
	if bytes.Compare(a, b) < 0 {
		a, b = b, a
	}
	h := sha256.New()
	h.Write(a)
	h.Write(b)
	h.Write([]byte(strconv.FormatInt(ts, 10)))
	return strings.ToUpper(hex.EncodeToString(h.Sum(nil))[:8])
}

// sameKey compares two pairing codes the way a person reads them: case and
// separators do not matter. The comparison itself is constant time.
func sameKey(got, want string) bool {
	normalize := func(s string) string {
		var b strings.Builder
		for _, r := range strings.ToUpper(s) {
			switch r {
			case ' ', '-', ':', '_':
			default:
				b.WriteRune(r)
			}
		}
		return b.String()
	}
	return subtle.ConstantTimeCompare([]byte(normalize(got)), []byte(normalize(want))) == 1
}

// Refresh announces this device again, so devices that missed it connect.
func (c *Core) Refresh() {
	if c.OnRefresh != nil {
		c.OnRefresh()
	}
}

// Self returns the identity this device announces.
func (c *Core) Self() protocol.Identity {
	return c.links.Self
}

// Devices lists connected devices and paired ones that are offline.
func (c *Core) Devices() []DeviceInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []DeviceInfo
	seen := map[string]bool{}
	for id, d := range c.devices {
		if d.link == nil {
			continue
		}
		seen[id] = true
		out = append(out, c.info(id, d))
	}
	for _, e := range c.trust.List() {
		if !seen[e.ID] {
			out = append(out, DeviceInfo{ID: e.ID, Name: e.Name, Type: e.Type, Paired: true, Health: offlineHealth(c.devices[e.ID])})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name+out[i].ID < out[j].Name+out[j].ID })
	return out
}

func (c *Core) info(id string, d *device) DeviceInfo {
	_, paired := c.trust.Get(id)
	info := DeviceInfo{
		ID:         id,
		Name:       d.identity.DeviceName,
		Type:       d.identity.DeviceType,
		Addr:       d.addr.String(),
		Connected:  true,
		Paired:     paired,
		Relayed:    d.link.Relayed,
		Foreign:    !speaksPerekat(d.identity),
		Remote:     c.remote != nil && c.remote.target == id,
		CanRemote:  paired && accepts(d.identity, protocol.TypeInput),
		CanBrowse:  paired && accepts(d.identity, protocol.TypeFSRequest),
		CanRing:    paired && accepts(d.identity, protocol.TypeRing),
		CanLock:    paired && accepts(d.identity, protocol.TypeLock),
		Main:       c.isMain(id),
		Commands:   d.commands,
		Battery:    d.battery,
		Shares:     d.shares,
		CanConvert: d.office,
		Health:     health(d),
	}
	switch d.state {
	case pairRequested:
		info.Pairing, info.Key = "requested", c.key(d.pairCert, d.ts)
	case pairIncoming:
		info.Pairing, info.Key = "incoming", c.key(d.pairCert, d.ts)
	}
	return info
}

// Pair accepts a pending request from the device, or sends one if none is
// pending. Accepting a request from a perekat device needs its displayed key;
// use PairWithKey for that.
func (c *Core) Pair(query string) (DeviceInfo, error) {
	return c.PairWithKey(query, "")
}

// PairWithKey is Pair with the pairing code the user read on both screens.
// The code is required to accept a request from a perekat device and is
// echoed back so the requesting side can check it too.
func (c *Core) PairWithKey(query, key string) (DeviceInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	id, err := c.find(query)
	if err != nil {
		return DeviceInfo{}, err
	}
	d := c.devices[id]
	if d == nil || d.link == nil {
		return DeviceInfo{}, errors.New("device is not connected")
	}

	switch d.state {
	case pairIncoming:
		if d.pairCert == nil || !bytes.Equal(d.pairCert.Raw, d.link.Cert.Raw) {
			d.clearPair()
			return DeviceInfo{}, errors.New("the device reconnected with a different certificate; ask it to pair again")
		}
		accept := protocol.Pair{Pair: true}
		if speaksPerekat(d.link.Peer) {
			want := c.key(d.pairCert, d.ts)
			if key == "" {
				return DeviceInfo{}, fmt.Errorf("check that %s shows the key %s, then accept it with: perekat pair %s %s", d.identity.DeviceName, want, id, want)
			}
			if !sameKey(key, want) {
				return DeviceInfo{}, fmt.Errorf("the key %q does not match the one shown here (%s); compare both screens and try again", key, want)
			}
			accept.Key = want
		}
		if err := send(d.link, protocol.TypePair, accept); err != nil {
			return DeviceInfo{}, err
		}
		if err := c.remember(d.link); err != nil {
			return DeviceInfo{}, err
		}
		d.clearPair()
		c.log.Info("paired", "device", d.identity.DeviceName)
	case pairRequested:
		if key != "" {
			return DeviceInfo{}, errors.New("a key is only needed to accept a request, not to send one")
		}
		return DeviceInfo{}, errors.New("already waiting for the other device to accept")
	default:
		if _, paired := c.trust.Get(id); paired {
			return DeviceInfo{}, errors.New("already paired")
		}
		if key != "" {
			return DeviceInfo{}, errors.New("no pairing request is waiting for a key; run `perekat pair <device>` without one to ask")
		}
		ts := time.Now().Unix()
		if err := send(d.link, protocol.TypePair, protocol.Pair{Pair: true, Timestamp: ts}); err != nil {
			return DeviceInfo{}, err
		}
		d.pairCert = d.link.Cert
		c.expire(d, d.setState(pairRequested, ts))
	}
	return c.info(id, d), nil
}

// Unpair forgets the device, refuses its pending request, or withdraws ours.
func (c *Core) Unpair(query string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	id, err := c.find(query)
	if err != nil {
		return err
	}
	d := c.devices[id]
	_, paired := c.trust.Get(id)
	if !paired && (d == nil || d.state == pairNone) {
		return errors.New("device is not paired")
	}
	if d != nil && d.link != nil {
		send(d.link, protocol.TypePair, protocol.Pair{Pair: false})
		d.clearPair()
	}
	if paired {
		c.forget(id)
	}
	return nil
}

// handleInput replays a mouse event sent by a paired device.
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
func (c *Core) find(query string) (string, error) {
	names := map[string]string{}
	for id, d := range c.devices {
		if d.link != nil {
			names[id] = d.identity.DeviceName
		}
	}
	for _, e := range c.trust.List() {
		if _, ok := names[e.ID]; !ok {
			names[e.ID] = e.Name
		}
	}
	if _, ok := names[query]; ok {
		return query, nil
	}
	var matches []string
	for id, name := range names {
		if strings.EqualFold(name, query) {
			matches = append(matches, id)
		}
	}
	switch len(matches) {
	case 0:
		return "", fmt.Errorf("no device named %q", query)
	case 1:
		return matches[0], nil
	default:
		return "", fmt.Errorf("several devices are named %q; use the id", query)
	}
}

// accepts reports whether the device handles packets of the given type.
func accepts(id protocol.Identity, typ string) bool {
	return slices.Contains(id.IncomingCapabilities, typ)
}

// pairedLink returns the live link to a paired device named by query.
func (c *Core) pairedLink(query string) (*link.Link, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	id, err := c.find(query)
	if err != nil {
		return nil, err
	}
	d := c.devices[id]
	if d == nil || d.link == nil {
		return nil, errors.New("device is not connected")
	}
	if !c.trust.Matches(id, d.link.Cert.Raw) {
		return nil, errors.New("device is not paired")
	}
	return d.link, nil
}

// pairedLinks returns the live links to all paired devices.
func (c *Core) pairedLinks() []*link.Link {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []*link.Link
	for id, d := range c.devices {
		if d.link != nil && c.trust.Matches(id, d.link.Cert.Raw) {
			out = append(out, d.link)
		}
	}
	return out
}

// greet brings a paired device up to date right after it connects or pairs.
func (c *Core) greet(l *link.Link) {
	if input.Supported && accepts(l.Peer, protocol.TypeInput) {
		c.prepareInjector()
	}
	c.greetCaps(l)
	c.greetClipboard(l)
	c.sendCommandList(l)
	if accepts(l.Peer, protocol.TypeRunRequest) {
		send(l, protocol.TypeRunRequest, map[string]bool{"requestCommandList": true})
	}
	c.sendShares(l)
	c.greetKVM(l)
	c.greetMain(l)
	c.sendAddrs(l)
}

// speaksPerekat reports whether the device understands perekat's own packets.
func speaksPerekat(id protocol.Identity) bool {
	return accepts(id, protocol.TypePeer)
}

func portString(port int) string {
	return strconv.Itoa(port)
}

func send(l *link.Link, typ string, body any) error {
	p, err := protocol.New(typ, body)
	if err != nil {
		return err
	}
	return l.Send(p)
}
