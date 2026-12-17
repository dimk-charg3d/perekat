package core

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/charg3d/perekat/internal/event"
	"github.com/charg3d/perekat/internal/link"
	"github.com/charg3d/perekat/internal/protocol"
	"github.com/charg3d/perekat/internal/trust"
)

const (
	pairTimeout = 30 * time.Second
	// maxClockSkew is how far a pair request's timestamp may be from our clock.
	maxClockSkew = 1800
)

type pairState int

const (
	pairNone pairState = iota
	pairRequested
	pairIncoming
)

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
