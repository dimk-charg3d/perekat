// Package app assembles the daemon: discovery, links and the local API.
package app

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"

	"github.com/charg3d/perekat/internal/adb"
	"github.com/charg3d/perekat/internal/agentpolicy"
	"github.com/charg3d/perekat/internal/compute"
	"github.com/charg3d/perekat/internal/core"
	"github.com/charg3d/perekat/internal/discovery"
	"github.com/charg3d/perekat/internal/feature"
	"github.com/charg3d/perekat/internal/features/battery"
	"github.com/charg3d/perekat/internal/features/ping"
	"github.com/charg3d/perekat/internal/features/runcommand"
	"github.com/charg3d/perekat/internal/identity"
	"github.com/charg3d/perekat/internal/input"
	"github.com/charg3d/perekat/internal/ipc"
	"github.com/charg3d/perekat/internal/link"
	"github.com/charg3d/perekat/internal/netfs"
	"github.com/charg3d/perekat/internal/protocol"
	"github.com/charg3d/perekat/internal/settings"
	"github.com/charg3d/perekat/internal/trust"
)

// Extra, if set, is started with every (re)start of the daemon and must
// return when its context is cancelled. The phone app uses it to serve the
// interface.
var Extra func(ctx context.Context, c *core.Core) error

// daemonOptions holds the options of the running daemon's local API. Every
// HTTP interface of the process serves the same routes as the socket, so they
// share one assembled set instead of each guessing what the daemon has.
var daemonOptions atomic.Pointer[[]ipc.Option]

// LocalOptions returns the options of the running daemon's local API, or nil
// before it starts. Callers pass them to ipc.ServeHTTP.
func LocalOptions() []ipc.Option {
	if p := daemonOptions.Load(); p != nil {
		return *p
	}
	return nil
}

// setLocalOptions publishes opts to every local HTTP interface.
func setLocalOptions(opts []ipc.Option) {
	daemonOptions.Store(&opts)
}

// Run starts the daemon and blocks until ctx is cancelled or a part of it
// fails. The daemon restarts itself when a setting needs it.
func Run(ctx context.Context, log *slog.Logger) error {
	for {
		restart, err := run(ctx, log)
		if !restart || ctx.Err() != nil {
			return err
		}
		log.Info("restarting")
	}
}

func run(ctx context.Context, log *slog.Logger) (restart bool, err error) {
	fail := func(err error) (bool, error) { return false, err }
	dir, err := identity.Dir()
	if err != nil {
		return fail(err)
	}
	self, err := identity.LoadOrCreate(dir)
	if err != nil {
		return fail(err)
	}
	cert, err := identity.LoadOrCreateCert(dir, self.ID)
	if err != nil {
		return fail(err)
	}
	store, err := trust.Open(filepath.Join(dir, "paired.json"))
	if err != nil {
		return fail(err)
	}

	ctx, stop := context.WithCancel(ctx)
	defer stop()

	ln, port, err := link.Listen(ctx)
	if err != nil {
		return fail(err)
	}
	capabilities := protocol.Capabilities
	if !input.Supported {
		capabilities = slices.DeleteFunc(slices.Clone(capabilities), func(t string) bool { return t == protocol.TypeInput })
	}
	me := protocol.Identity{
		DeviceID:             self.ID,
		DeviceName:           self.Name,
		DeviceType:           self.Type,
		ProtocolVersion:      protocol.Version,
		IncomingCapabilities: capabilities,
		OutgoingCapabilities: capabilities,
		TCPPort:              port,
	}
	c, err := core.New(log, link.Config{Self: me, Cert: cert}, store, dir)
	if err != nil {
		return fail(err)
	}
	log.Info("starting", "id", self.ID, "name", self.Name, "port", port)

	moduleSettings, err := settings.Open(filepath.Join(dir, "modules.json"))
	if err != nil {
		return fail(err)
	}
	modules := feature.NewRegistry()
	modules.Register(battery.New())
	modules.Register(ping.New())
	modules.Register(runcommand.New())
	host := &moduleHost{log: log, core: c, settings: moduleSettings, dir: dir, trust: store}
	if err := modules.InitAll(host); err != nil {
		return fail(err)
	}
	c.UseModules(modules)

	broker, err := agentpolicy.Open(dir, c.Events(), func(id string) bool {
		_, ok := store.Get(id)
		return ok
	})
	if err != nil {
		return fail(err)
	}
	defer broker.Close()

	computeDir := filepath.Join(dir, "compute")
	workspace := filepath.Join(computeDir, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		return fail(err)
	}
	catalog, err := compute.LoadCatalog(filepath.Join(dir, "recipes.json"), workspace, false)
	if err != nil {
		return fail(err)
	}
	manager, err := compute.NewManagerConfig(catalog, &compute.Runner{Isolation: compute.IsolationAuto}, filepath.Join(computeDir, "logs"), compute.Config{
		// The limits this device advertises in perekat.caps bound its own
		// compute queue, so a peer cannot run more tasks here than announced.
		Scheduler: schedulerFromLimits(core.DefaultLimits()),
	})
	if err != nil {
		return fail(err)
	}
	defer manager.Close()

	bridge, err := newMCPBridge(dir, log)
	if err != nil {
		return fail(err)
	}
	defer bridge.Close()

	stopStreams := installStreamServices(c, manager, broker)
	defer stopStreams()

	opts := []ipc.Option{ipc.WithAgent(broker), ipc.WithCompute(manager), ipc.WithMCP(bridge), ipc.WithADB(&adb.Client{}), ipc.WithLLM(newLocalLLM())}
	setLocalOptions(opts)
	defer setLocalOptions(nil)

	var restarting atomic.Bool
	c.OnRestart = func() {
		restarting.Store(true)
		stop()
	}
	defer c.Close()
	defer netfs.Mount(c, log)()

	go c.RunClipboard(ctx)
	go c.RunInputShare(ctx.Done())
	go c.RunMenus(ctx.Done())
	go c.RunMirror(ctx.Done())
	go c.RunRelay(ctx)

	services := []func() error{
		func() error { return c.Serve(ctx, ln) },
		func() error { return ipc.Serve(ctx, c, opts...) },
		func() error {
			if err := modules.StartAll(ctx); err != nil {
				return err
			}
			<-ctx.Done()
			return modules.StopAll(context.Background())
		},
	}
	// PEREKAT_NO_LAN turns local discovery off, leaving only the relay
	// server. It exists to exercise the relay on a single network.
	if os.Getenv("PEREKAT_NO_LAN") == "" {
		peers := make(chan discovery.Peer)
		svc := discovery.New(me, log)
		c.OnRefresh = svc.Refresh
		services = append(services, func() error { return svc.Run(ctx, peers) })
		go func() {
			for p := range peers {
				c.HandlePeer(ctx, p)
			}
		}()
	}
	if Extra != nil {
		services = append(services, func() error { return Extra(ctx, c) })
	}
	errc := make(chan error, len(services))
	for _, service := range services {
		go func() { errc <- service() }()
	}

	// The first service to stop takes the others down; wait for all of them,
	// so the ports and the socket are free again before a restart.
	err = <-errc
	stop()
	for range len(services) - 1 {
		<-errc
	}
	if restarting.Load() {
		return true, nil
	}
	return false, err
}
