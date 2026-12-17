package feature

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"sync"
)

var moduleNameRE = regexp.MustCompile(`^[a-z][a-z0-9-]{1,31}$`)

// Registry owns the registered modules and the packet, route, capability and
// UI namespaces they share.
//
// Registration happens during startup. Invalid or conflicting registrations
// are programming errors and panic immediately rather than silently shadowing
// an earlier module.
type Registry struct {
	mu sync.RWMutex

	modules []Module
	names   map[string]struct{}

	packets     map[string]PacketHandler
	packetOrder []string

	packetRoutes     map[string]PacketHandler
	packetRouteOwner map[string]string

	routes    map[string]string // "METHOD pattern" -> module name
	routeList []Route

	caps     []Capability
	capOwner map[string]string

	uiIDs map[string]string
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{
		names:            make(map[string]struct{}),
		packets:          make(map[string]PacketHandler),
		packetRoutes:     make(map[string]PacketHandler),
		packetRouteOwner: make(map[string]string),
		routes:           make(map[string]string),
		capOwner:         make(map[string]string),
		uiIDs:            make(map[string]string),
	}
}

// Register validates m and adds it to the registry. It panics on contract
// violations at startup: a bad module set is a programming error, not a runtime
// condition.
func (r *Registry) Register(m Module) {
	if m == nil {
		panic("feature: Register(nil)")
	}

	name := m.Name()
	if !moduleNameRE.MatchString(name) {
		panic(fmt.Sprintf("feature: module name %q does not match %s", name, moduleNameRE))
	}
	version := m.Version()
	if version.Major < 1 {
		panic(fmt.Sprintf("feature: module %q has major version %d, want >= 1", name, version.Major))
	}

	packetHandler, hasPackets := m.(PacketHandler)
	routeProvider, hasRoutes := m.(RouteProvider)
	capProvider, hasCaps := m.(CapabilityProvider)
	uiProvider, hasUI := m.(UIProvider)

	var packetTypes []string
	if hasPackets {
		packetTypes = packetHandler.PacketTypes()
		if len(packetTypes) == 0 {
			panic(fmt.Sprintf("feature: module %q declares no packet types", name))
		}
		seen := make(map[string]struct{}, len(packetTypes))
		for _, typ := range packetTypes {
			if typ == "" {
				panic(fmt.Sprintf("feature: module %q declares an empty packet type", name))
			}
			if _, dup := seen[typ]; dup {
				panic(fmt.Sprintf("feature: module %q declares packet type %q twice", name, typ))
			}
			seen[typ] = struct{}{}
		}
	}

	declaredPackets := make(map[string]struct{}, len(packetTypes))
	for _, typ := range packetTypes {
		declaredPackets[typ] = struct{}{}
	}
	var packetRoutes []PacketRoute
	if router, hasRouter := m.(Router); hasRouter {
		packetRoutes = router.PacketRoutes()
		seen := make(map[string]struct{}, len(packetRoutes))
		for _, route := range packetRoutes {
			if route.Type == "" {
				panic(fmt.Sprintf("feature: module %q has a packet route with an empty type", name))
			}
			if route.Handler == nil {
				panic(fmt.Sprintf("feature: module %q packet route %q has a nil handler", name, route.Type))
			}
			if _, dup := seen[route.Type]; dup {
				panic(fmt.Sprintf("feature: module %q declares packet route %q twice", name, route.Type))
			}
			if _, ok := declaredPackets[route.Type]; !ok {
				panic(fmt.Sprintf("feature: module %q packet route %q is not among its PacketTypes", name, route.Type))
			}
			seen[route.Type] = struct{}{}
		}
	}

	var routes []Route
	if hasRoutes {
		routes = routeProvider.Routes()
		seen := make(map[string]struct{}, len(routes))
		for _, route := range routes {
			if route.Method == "" || route.Pattern == "" {
				panic(fmt.Sprintf("feature: module %q has a route with empty method or pattern", name))
			}
			if route.Handler == nil {
				panic(fmt.Sprintf("feature: module %q route %s %s has a nil handler", name, route.Method, route.Pattern))
			}
			key := route.Method + " " + route.Pattern
			if _, dup := seen[key]; dup {
				panic(fmt.Sprintf("feature: module %q declares route %q twice", name, key))
			}
			seen[key] = struct{}{}
		}
	}

	var caps []Capability
	if hasCaps {
		if !hasPackets {
			panic(fmt.Sprintf("feature: module %q declares capabilities without a PacketHandler", name))
		}
		caps = capProvider.Capabilities()
		seen := make(map[string]struct{}, len(caps))
		for _, capability := range caps {
			if capability.Name == "" {
				panic(fmt.Sprintf("feature: module %q declares an unnamed capability", name))
			}
			if _, dup := seen[capability.Name]; dup {
				panic(fmt.Sprintf("feature: module %q declares capability %q twice", name, capability.Name))
			}
			if !capability.Version.AtLeast(capability.MinPeer) {
				panic(fmt.Sprintf("feature: module %q capability %q has MinPeer %v above Version %v",
					name, capability.Name, capability.MinPeer, capability.Version))
			}
			seen[capability.Name] = struct{}{}
		}
	}

	var ui UIModule
	if hasUI {
		ui = uiProvider.UIManifest()
		if ui.ID != name {
			panic(fmt.Sprintf("feature: module %q UI id is %q, want %q", name, ui.ID, name))
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if _, dup := r.names[name]; dup {
		panic(fmt.Sprintf("feature: duplicate module name %q", name))
	}
	for _, typ := range packetTypes {
		if owner, dup := r.packets[typ]; dup {
			panic(fmt.Sprintf("feature: packet type %q registered by both %q and %q",
				typ, owner, name))
		}
	}
	for _, route := range packetRoutes {
		if owner, dup := r.packetRouteOwner[route.Type]; dup {
			panic(fmt.Sprintf("feature: packet route %q registered by both %q and %q",
				route.Type, owner, name))
		}
	}
	for _, route := range routes {
		key := route.Method + " " + route.Pattern
		if owner, dup := r.routes[key]; dup {
			panic(fmt.Sprintf("feature: route %q registered by both %q and %q",
				key, owner, name))
		}
	}
	for _, capability := range caps {
		if owner, dup := r.capOwner[capability.Name]; dup {
			panic(fmt.Sprintf("feature: capability %q registered by both %q and %q",
				capability.Name, owner, name))
		}
	}
	if hasUI {
		if owner, dup := r.uiIDs[ui.ID]; dup {
			panic(fmt.Sprintf("feature: UI id %q registered by both %q and %q", ui.ID, owner, name))
		}
	}

	r.modules = append(r.modules, m)
	r.names[name] = struct{}{}
	for _, typ := range packetTypes {
		r.packets[typ] = packetHandler
		r.packetOrder = append(r.packetOrder, typ)
	}
	for _, route := range packetRoutes {
		r.packetRoutes[route.Type] = route.Handler
		r.packetRouteOwner[route.Type] = name
	}
	for _, route := range routes {
		r.routes[route.Method+" "+route.Pattern] = name
		r.routeList = append(r.routeList, route)
	}
	for _, capability := range caps {
		r.capOwner[capability.Name] = name
		r.caps = append(r.caps, capability)
	}
	if hasUI {
		r.uiIDs[ui.ID] = name
	}
}

// InitAll calls Init on modules in registration order.
func (r *Registry) InitAll(h Host) error {
	for _, m := range r.snapshot() {
		if err := m.Init(h); err != nil {
			return fmt.Errorf("feature: init %q: %w", m.Name(), err)
		}
	}
	return nil
}

// StartAll calls Start on modules in registration order.
func (r *Registry) StartAll(ctx context.Context) error {
	for _, m := range r.snapshot() {
		if err := m.Start(ctx); err != nil {
			return fmt.Errorf("feature: start %q: %w", m.Name(), err)
		}
	}
	return nil
}

// StopAll calls Stop in reverse registration order. Errors are logged and do
// not prevent the remaining modules from stopping.
func (r *Registry) StopAll(ctx context.Context) error {
	modules := r.snapshot()
	for i := len(modules) - 1; i >= 0; i-- {
		m := modules[i]
		if err := m.Stop(ctx); err != nil {
			slog.Default().Error("feature: stop failed", "module", m.Name(), "error", err)
		}
	}
	return nil
}

// PacketHandler returns the registry as a dispatcher over all registered
// packet types.
func (r *Registry) PacketHandler() PacketHandler {
	return r
}

// PacketTypes returns every registered packet type in registration order.
func (r *Registry) PacketTypes() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]string(nil), r.packetOrder...)
}

// HandlePacket dispatches p to the module that declared its type.
func (r *Registry) HandlePacket(ctx context.Context, p Packet) error {
	handled, err := r.Dispatch(ctx, p)
	if err != nil {
		return err
	}
	if !handled {
		return fmt.Errorf("feature: no handler for packet type %q", p.Type)
	}
	return nil
}

// Dispatch delivers p to the module that declared its type and reports
// whether one did. An unregistered type is not an error: the core keeps
// handling its own packet types.
func (r *Registry) Dispatch(ctx context.Context, p Packet) (bool, error) {
	r.mu.RLock()
	h, ok := r.packetRoutes[p.Type]
	if !ok {
		h, ok = r.packets[p.Type]
	}
	r.mu.RUnlock()
	if !ok {
		return false, nil
	}
	return true, h.HandlePacket(ctx, p)
}

// Connected tells every module that observes connections about a new peer.
func (r *Registry) Connected(ctx context.Context, p Peer) {
	for _, m := range r.snapshot() {
		if conn, ok := m.(Connector); ok {
			if err := conn.Connected(ctx, p); err != nil {
				slog.Default().Error("feature: connected hook failed", "module", m.Name(), "error", err)
			}
		}
	}
}

// Disconnected tells every module that observes connections that a peer went
// away.
func (r *Registry) Disconnected(p Peer) {
	for _, m := range r.snapshot() {
		if conn, ok := m.(Connector); ok {
			conn.Disconnected(p)
		}
	}
}

// Routes returns every registered HTTP route in registration order.
func (r *Registry) Routes() []Route {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]Route(nil), r.routeList...)
}

// Capabilities returns every registered capability in registration order.
func (r *Registry) Capabilities() []Capability {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]Capability(nil), r.caps...)
}

func (r *Registry) snapshot() []Module {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]Module(nil), r.modules...)
}
