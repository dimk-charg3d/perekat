// Package protocol implements the KDE Connect wire format (protocol version 8).
package protocol

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const (
	// Version is the KDE Connect protocol version perekat speaks.
	Version = 8
	// DefaultPort is the UDP discovery port and the first TCP port of the range.
	DefaultPort = 1716
	// MaxPort is the last port of the range KDE Connect devices may listen on.
	MaxPort = 1764

	// MaxPacketSize is the largest packet line accepted on the wire, the
	// trailing newline included. It matches core.DefaultLimits().MaxPacket.
	MaxPacketSize = 32 << 20
	// MaxPayloadSize is a sanity ceiling for a payload announced by a peer.
	// A legitimate file never comes near it; it keeps a declared size from
	// being trusted for arithmetic or buffers before the payload streams in.
	MaxPayloadSize = 1 << 40

	TypeIdentity         = "kdeconnect.identity"
	TypePair             = "kdeconnect.pair"
	TypeClipboard        = "kdeconnect.clipboard"
	TypeClipboardConnect = "kdeconnect.clipboard.connect"
	TypeShare            = "kdeconnect.share.request"
	TypeRunCommand       = "kdeconnect.runcommand"
	TypeRunRequest       = "kdeconnect.runcommand.request"
	TypePing             = "kdeconnect.ping"
	TypeRing             = "kdeconnect.findmyphone.request"
	TypeBattery          = "kdeconnect.battery"
	// TypeInput carries mouse events between two perekat devices; it is not
	// part of KDE Connect.
	TypeInput = "perekat.input"
	// TypePeer is never sent; listing it marks a device as running perekat.
	TypePeer = "perekat.peer"
	// TypeCaps negotiates the features and limits of two perekat devices.
	TypeCaps = "perekat.caps"
	// TypeFSRequest and TypeFSResponse let one perekat device browse the
	// files of another.
	TypeFSRequest  = "perekat.fs.request"
	TypeFSResponse = "perekat.fs.response"
	// TypeClipImage carries a picture copied to the clipboard.
	TypeClipImage = "perekat.clipboard.image"
	// TypeNotification passes on a notification shown on a phone.
	TypeNotification = "perekat.notification"
	// TypeKVM coordinates a mouse and keyboard shared by two computers.
	TypeKVM = "perekat.kvm"
	// TypeLock asks a device to lock its screen.
	TypeLock = "perekat.lock"
	// TypeNotifyReply answers a message shown in a notification of a phone.
	TypeNotifyReply = "perekat.notification.reply"
	// TypeMain names the main device of the user's devices.
	TypeMain = "perekat.main"
	// TypeAddrs tells a device reached through the relay where this one is
	// on the local network, in case the two can talk directly.
	TypeAddrs = "perekat.addrs"
	// TypeScroll is never sent: listing it says that fine wheel movement
	// in input packets is understood.
	TypeScroll = "perekat.input.scroll"
	// TypeShares lists the network folders a device offers.
	TypeShares = "perekat.shares"
	// TypeHeartbeat is a liveness probe between perekat devices. The link
	// layer answers it and never hands it to the packet handlers.
	TypeHeartbeat = "perekat.heartbeat"
	// TypeStream carries one frame of the multiplexed stream layer.
	TypeStream = "perekat.stream"
)

// Capabilities are the packet types perekat both sends and accepts. Other
// implementations enable a feature only when both sides list its types.
var Capabilities = []string{
	TypePeer,
	TypeCaps,
	TypeInput,
	TypeFSRequest,
	TypeFSResponse,
	TypeShares,
	TypeScroll,
	TypeAddrs,
	TypeMain,
	TypeLock,
	TypeNotifyReply,
	TypeKVM,
	TypeNotification,
	TypeClipImage,
	TypeClipboard,
	TypeClipboardConnect,
	TypeShare,
	TypeRunCommand,
	TypeRunRequest,
	TypePing,
	TypeRing,
	TypeBattery,
	TypeHeartbeat,
	TypeStream,
}

// Packet is a single newline-terminated JSON message. A packet may announce a
// payload: raw bytes the receiver downloads from a separate port.
type Packet struct {
	ID                  int64            `json:"id"`
	Type                string           `json:"type"`
	Body                json.RawMessage  `json:"body"`
	PayloadSize         int64            `json:"payloadSize,omitempty"`
	PayloadTransferInfo *PayloadTransfer `json:"payloadTransferInfo,omitempty"`
}

// PayloadTransfer tells where a packet's payload can be downloaded.
type PayloadTransfer struct {
	Port int `json:"port"`
}

// Identity is the body of a kdeconnect.identity packet.
type Identity struct {
	DeviceID             string   `json:"deviceId"`
	DeviceName           string   `json:"deviceName"`
	DeviceType           string   `json:"deviceType"`
	ProtocolVersion      int      `json:"protocolVersion"`
	IncomingCapabilities []string `json:"incomingCapabilities"`
	OutgoingCapabilities []string `json:"outgoingCapabilities"`
	TCPPort              int      `json:"tcpPort,omitempty"`
}

// Pair is the body of a kdeconnect.pair packet. A request carries the sender's
// clock in seconds; an acceptance or a refusal carries no timestamp. Key is a
// perekat extension: the code both devices display, echoed on acceptance so the
// peer can check it. KDE Connect ignores it and sends none.
type Pair struct {
	Pair      bool   `json:"pair"`
	Timestamp int64  `json:"timestamp,omitempty"`
	Key       string `json:"key,omitempty"`
}

// Heartbeat is the body of a perekat.heartbeat probe. A probe has Reply unset;
// the answer carries the same ID with Reply set.
type Heartbeat struct {
	ID    int64 `json:"id"`
	Reply bool  `json:"reply,omitempty"`
}

// New builds a packet of the given type with body marshalled to JSON.
func New(typ string, body any) (Packet, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return Packet{}, fmt.Errorf("marshal %s body: %w", typ, err)
	}
	return Packet{ID: time.Now().UnixMilli(), Type: typ, Body: raw}, nil
}

// Encode serializes the packet in wire form, including the trailing newline.
func (p Packet) Encode() ([]byte, error) {
	data, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// Decode parses one packet from wire form.
func Decode(data []byte) (Packet, error) {
	if len(data) > MaxPacketSize {
		return Packet{}, ErrPacketTooLarge
	}
	var p Packet
	if err := json.Unmarshal(bytes.TrimSpace(data), &p); err != nil {
		return Packet{}, err
	}
	if p.Type == "" {
		return Packet{}, errors.New("packet has no type")
	}
	if p.PayloadSize < 0 || p.PayloadSize > MaxPayloadSize {
		return Packet{}, fmt.Errorf("payload size %d is outside 0-%d", p.PayloadSize, int64(MaxPayloadSize))
	}
	if p.PayloadTransferInfo != nil && (p.PayloadTransferInfo.Port < 0 || p.PayloadTransferInfo.Port > 65535) {
		return Packet{}, fmt.Errorf("payload port %d is outside 0-65535", p.PayloadTransferInfo.Port)
	}
	return p, nil
}

// ErrPacketTooLarge is returned when a packet line exceeds the accepted size.
var ErrPacketTooLarge = errors.New("packet too large")

// ErrInvalidPacket wraps a packet that arrived but could not be parsed.
var ErrInvalidPacket = errors.New("invalid packet")

// ReadPacket reads one newline-terminated packet from r, buffering at most
// limit bytes. The length is checked as data streams in, before the buffer
// grows, so a peer that declares or sends a huge packet cannot make this
// allocate it. A limit of zero means MaxPacketSize; the newline counts.
func ReadPacket(r *bufio.Reader, limit int) (Packet, error) {
	if limit <= 0 {
		limit = MaxPacketSize
	}
	var line []byte
	for {
		chunk, err := r.ReadSlice('\n')
		if len(line)+len(chunk) > limit {
			return Packet{}, ErrPacketTooLarge
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			line = append(line, chunk...)
			continue
		}
		if err != nil {
			return Packet{}, err
		}
		line = append(line, chunk...)
		p, err := Decode(line)
		if err != nil {
			if errors.Is(err, ErrPacketTooLarge) {
				return Packet{}, err
			}
			return Packet{}, fmt.Errorf("%w: %v", ErrInvalidPacket, err)
		}
		return p, nil
	}
}

// Identity decodes the packet body as an identity and validates it.
func (p Packet) Identity() (Identity, error) {
	if p.Type != TypeIdentity {
		return Identity{}, fmt.Errorf("not an identity packet: %s", p.Type)
	}
	var id Identity
	if err := json.Unmarshal(p.Body, &id); err != nil {
		return Identity{}, err
	}
	if !ValidDeviceID(id.DeviceID) {
		return Identity{}, fmt.Errorf("invalid device id %q", id.DeviceID)
	}
	if id.TCPPort != 0 && (id.TCPPort < DefaultPort || id.TCPPort > MaxPort) {
		return Identity{}, fmt.Errorf("tcp port %d outside %d-%d", id.TCPPort, DefaultPort, MaxPort)
	}
	return id, nil
}

// ValidDeviceID reports whether id is acceptable under protocol version 8:
// 32 to 38 characters, each a letter, digit or underscore.
func ValidDeviceID(id string) bool {
	if len(id) < 32 || len(id) > 38 {
		return false
	}
	for _, c := range id {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '_':
		default:
			return false
		}
	}
	return true
}
