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
	"os/exec"

	"github.com/charg3d/perekat/internal/event"
	"github.com/charg3d/perekat/internal/task"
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

// LinkHandle is the minimal link a packet handler may answer on. It keeps the
// module contract free of the concrete transport.
type LinkHandle interface {
	Send(packetType string, body any) error
	DeviceID() string
	IsRelay() bool
}

// PayloadTransferInfo describes the side connection that carries a file.
type PayloadTransferInfo struct {
	Port int
	Size int64
}

// Packet is the transport-neutral view of an incoming protocol packet.
type Packet struct {
	Type        string
	DeviceID    string
	Body        json.RawMessage
	PayloadSize int64
	Port        int
	// Peer is the identity and negotiated features of the sender.
	Peer Peer
	// Link answers on the same connection the packet arrived on.
	Link LinkHandle
	// Payload is set for packets that announce a side file connection.
	Payload *PayloadTransferInfo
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

// DeviceInfo is the device metadata visible to modules.
type DeviceInfo struct {
	ID       string
	Name     string
	Type     string
	Paired   bool
	Platform string
	// Battery is the charge the device last reported.
	Battery *Battery
	// Commands are the commands the device offers to run.
	Commands []Command
}

// Battery is the charge a device reports.
type Battery struct {
	Charge   int  `json:"currentCharge"`
	Charging bool `json:"isCharging"`
}

// Command is one entry of a device's command list.
type Command struct {
	Key     string `json:"key"`
	Name    string `json:"name"`
	Command string `json:"command"`
}

// DeviceView is a narrow device interface so modules do not need to import
// internal/core.
//
// Update applies fn to the current info of one device under a single lock and
// reports whether the device exists. Paired is owned by the trust store and is
// ignored on write; Name, Type, Platform, Battery and Commands may change.
type DeviceView interface {
	List() []DeviceInfo
	Get(id string) (DeviceInfo, bool)
	Paired(id string) bool
	Update(id string, fn func(*DeviceInfo)) bool
}

// Store is the settings surface available to modules. *settings.Store
// satisfies it once internal/settings lands.
type Store interface {
	Register(ns string, defaults map[string]any) error
	Get(ns, key string, out any) (bool, error)
	Set(ns, key string, v any) error
	Snapshot(ns string) map[string]any
}

// Clipboard is the local clipboard as modules see it.
type Clipboard interface {
	// Set text puts text in the local clipboard.
	Set(text string) error
	// SetImage puts a PNG picture in the local clipboard.
	SetImage(png []byte) error
	// Watch calls onChange for every local copy until ctx is cancelled. It
	// returns an error when the platform has no clipboard to watch.
	Watch(ctx context.Context, onChange func(text string)) error
	// OnImage, if set, receives copied pictures as PNG.
	SetImageHook(hook func(png []byte))
}

// SendTarget is one device a menu can send to.
type SendTarget struct {
	ID   string
	Name string
}

// Desktop performs the local actions a feature asks for.
type Desktop interface {
	Notify(title, body string)
	// NotifyAction shows a notification with a button and reports whether
	// the button was pressed.
	NotifyAction(title, body, button string) bool
	Open(target string) error
	Ring()
	Lock() error
	Battery() (charge int, charging, ok bool)
	PauseMedia() []string
	ResumeMedia(paused []string)
	DownloadsDir() string
	// Shell builds the command that runs a shell command line.
	Shell(command string) *exec.Cmd
}

// TrustView is the pairing state of the devices.
type TrustView interface {
	Paired(id string) bool
}

// Host is what the platform provides to a module.
type Host interface {
	Log() *slog.Logger
	Events() *event.Bus
	Settings() Store
	Devices() DeviceView
	Send(deviceID, packetType string, body any) error
	Tasks() *task.Registry
	DataDir() string
	Clipboard() Clipboard
	Desktop() Desktop
	Trust() TrustView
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
