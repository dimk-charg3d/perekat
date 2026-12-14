package core

import (
	"github.com/charg3d/perekat/internal/desktop"
	"github.com/charg3d/perekat/internal/link"
	"github.com/charg3d/perekat/internal/protocol"
)

// packetHandler handles one packet type received on a link.
type packetHandler func(l *link.Link, p protocol.Packet)

// ignoredPackets are the packet types that are received on purpose but have
// no handler, with the reason. Keeping them apart from unknown types makes
// the routing table complete: every capability is either routed or ignored.
var ignoredPackets = map[string]string{
	protocol.TypePeer:      "marks a perekat device; never sent",
	protocol.TypeScroll:    "marks fine wheel support; never sent",
	protocol.TypeIdentity:  "exchanged by the link handshake before packets are read",
	protocol.TypeHeartbeat: "answered by the link layer before packets are dispatched",
	protocol.TypeStream:    "carried to the stream mux when both sides support it",
}

// packetRoutes is the dispatch table of readLoop. Pairing is handled before
// the table and is not part of it.
func (c *Core) packetRoutes() map[string]packetHandler {
	return map[string]packetHandler{
		protocol.TypeCaps:             c.handleCaps,
		protocol.TypeInput:            c.handleInput,
		protocol.TypeClipboard:        c.handleClipboard,
		protocol.TypeClipboardConnect: c.handleClipboard,
		protocol.TypeShare:            c.handleShare,
		protocol.TypeRunRequest:       c.handleRunRequest,
		protocol.TypeRunCommand:       c.handleCommandList,
		protocol.TypePing:             c.handlePing,
		protocol.TypeRing: func(l *link.Link, _ protocol.Packet) {
			c.log.Info("asked to ring", "device", l.Peer.DeviceName)
			go desktop.Ring()
		},
		protocol.TypeBattery:   c.handleBattery,
		protocol.TypeFSRequest: c.handleFSRequest,
		protocol.TypeFSResponse: func(_ *link.Link, p protocol.Packet) {
			c.handleFSResponse(p)
		},
		protocol.TypeShares:       c.handleShares,
		protocol.TypeClipImage:    c.handleClipImage,
		protocol.TypeNotification: c.handleNotification,
		protocol.TypeKVM:          c.handleKVM,
		protocol.TypeMain:         c.handleMain,
		protocol.TypeAddrs:        c.handleAddrs,
		protocol.TypeLock: func(l *link.Link, _ protocol.Packet) {
			c.log.Info("asked to lock", "device", l.Peer.DeviceName)
			go desktop.Lock()
		},
		protocol.TypeNotifyReply: func(_ *link.Link, p protocol.Packet) {
			c.handleNotifyReply(p)
		},
	}
}
