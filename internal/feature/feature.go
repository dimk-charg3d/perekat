// Package feature defines the contract between Perekat's platform kernel and
// its modules.
//
// A module is a plain Go value constructed explicitly in app wiring. There is
// no init-time registry, plugin loading, build-tag scanning or reflection.
package feature

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/charg3d/perekat/internal/event"
)

// Version is a module or capability version. Compatibility is negotiated with
// AtLeast: a peer supports a feature if its version is at least the minimum.
type Version struct {
	Major int
	Minor int
}

// AtLeast reports whether v is at least w.
func (v Version) AtLeast(w Version) bool {
	return v.Major > w.Major || (v.Major == w.Major && v.Minor >= w.Minor)
}

// Module is the unit the registry manages.
type Module interface {
	Name() string
	Version() Version
	Lifecycle
}

// Lifecycle is the ordered start/stop contract of a module.
type Lifecycle interface {
	Init(Host) error
	Start(context.Context) error
	Stop(context.Context) error
}

// Packet is the transport-neutral view of an incoming protocol packet.
type Packet struct {
	Type        string
	DeviceID    string
	Body        json.RawMessage
	PayloadSize int64
	Port        int
}

// PacketHandler consumes the packet types it declares.
type PacketHandler interface {
	PacketTypes() []string
	HandlePacket(context.Context, Packet) error
}

// Peer is the read-only view of a remote device.
type Peer struct {
	ID       string
	Name     string
	Type     string
	Paired   bool
	Platform string
	Features map[string]Version
}

// Connector observes peer connection state.
type Connector interface {
	Connected(context.Context, Peer) error
	Disconnected(Peer)
}

// PacketRoute binds a packet type to the handler that consumes it.
type PacketRoute struct {
	Type    string
	Handler PacketHandler
}

// Router registers packet handlers for packet types. PacketRoutes exposes the
// routes a module declared so the registry can validate uniqueness and coverage
// against PacketTypes at startup.
type Router interface {
	Handle(packetType string, h PacketHandler) error
	PacketRoutes() []PacketRoute
}

// UIModule describes a module's UI entry point.
type UIModule struct {
	ID    string          `json:"id"`
	Title string          `json:"title"`
	Entry string          `json:"entry"`
	State json.RawMessage `json:"state,omitempty"`
}

// UIProvider exposes a module's UI manifest.
type UIProvider interface {
	UIManifest() UIModule
}

// DeviceInfo is the read-only device metadata visible to modules.
type DeviceInfo struct {
	ID       string
	Name     string
	Type     string
	Paired   bool
	Platform string
}

// DeviceView is a narrow read-only device interface so modules do not need to
// import internal/core.
type DeviceView interface {
	List() []DeviceInfo
	Get(id string) (DeviceInfo, bool)
	Paired(id string) bool
}

// Store is the settings surface available to modules. *settings.Store
// satisfies it once internal/settings lands.
type Store interface {
	Register(ns string, defaults map[string]any) error
	Get(ns, key string, out any) (bool, error)
	Set(ns, key string, v any) error
	Snapshot(ns string) map[string]any
}

// TaskManager and StreamManager are placeholders for *task.Manager and
// *stream.Manager. They stay empty until those packages define their API; any
// concrete manager satisfies them.
//
// TODO(Task 6): narrow these to *task.Manager and *stream.Manager once
// internal/task and internal/stream land.
type TaskManager interface{}
type StreamManager interface{}

// Host is what the platform provides to a module.
type Host interface {
	Log() *slog.Logger
	Events() *event.Bus
	Settings() Store
	Router() Router
	Devices() DeviceView
	Send(deviceID, packetType string, body any) error
	Tasks() TaskManager
	Streams() StreamManager
	DataDir() string
}

// Capability declares a feature version and the minimum peer version needed
// to use it.
type Capability struct {
	Name    string
	Version Version
	MinPeer Version
}

// CapabilityProvider is implemented by modules that advertise capabilities.
type CapabilityProvider interface {
	Capabilities() []Capability
}

// Route is an HTTP route owned by a module.
type Route struct {
	Method  string
	Pattern string
	Handler http.HandlerFunc
}

// RouteProvider is implemented by modules that serve local HTTP routes.
type RouteProvider interface {
	Routes() []Route
}
