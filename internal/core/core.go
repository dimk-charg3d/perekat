// Package core tracks devices, their links and their pairing state.
package core

import (
	"bytes"
	"context"
	"crypto/x509"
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
	// The mux belongs to the link being replaced. Drop it here, under the
	// lock, so the read loop of the new link starts a fresh mux instead of
	// finding the stale one and giving up (startMux refuses while d.mux is
	// set). The old read loop still closes its own mux when the old link ends
	// and leaves d.mux alone because it no longer matches.
	d.mux = nil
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
