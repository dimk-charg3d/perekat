package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"golang.org/x/term"

	"github.com/charg3d/perekat/internal/app"
	"github.com/charg3d/perekat/internal/core"
	"github.com/charg3d/perekat/internal/deploy"
	"github.com/charg3d/perekat/internal/desktop"
	"github.com/charg3d/perekat/internal/discovery"
	"github.com/charg3d/perekat/internal/identity"
	"github.com/charg3d/perekat/internal/ipc"
	"github.com/charg3d/perekat/internal/mcp"
	"github.com/charg3d/perekat/internal/phone"
	"github.com/charg3d/perekat/internal/ui"
	"github.com/charg3d/perekat/internal/version"
)

const usage = `perekat links Arch and Windows machines on a local network.

Usage:
  perekat daemon [-v] [-web ADDR]   run in the foreground: find devices and keep links to them;
                            -web also serves the interface for a browser, e.g. -web 127.0.0.1:8716
  perekat devices           list connected and paired devices
  perekat doctor            check the daemon, socket, network, relay and peers
  perekat refresh           look for devices again
  perekat pair <device> [key]   ask a device to pair, or accept its request with the key both show
  perekat unpair <device>   forget a device, or refuse its request
  perekat remote <device>   toggle remote control: this mouse moves that device's pointer
  perekat remote off        give the mouse back to this machine
  perekat send <device> <file>...    send files; they land in the device's downloads folder
  perekat run <device> [command]     run a command the device offers, or list them
  perekat commands          show the file that defines the commands this machine offers
  perekat ping <device>     show a notification on a device
  perekat ring <device>     make a device play a sound
  perekat screen <device> [-o path] [--width 1200] [--format png|jpeg]
                            take a screenshot and print where it was saved
  perekat gesture <device> <tap x y | swipe x1 y1 x2 y2 [ms] | back | text "..." | ui_tree>
                            touch a device's screen, or read its accessibility tree
  perekat version           show the version

For AI agents:
  perekat mcp               serve this device's network as MCP tools over stdio
  perekat mcp --http 127.0.0.1:8717   serve MCP over Streamable HTTP with a bearer token
  perekat mcp doctor        check that the daemon is reachable for MCP
  perekat mcp config <client>   print the MCP client configuration (claude-desktop,
                            claude-code, opencode, cursor, zed, vscode, windsurf,
                            jetbrains, codex)
  perekat mcp install --client <client> [--dry-run]   write it to the client's config

Local AI, offline:
  perekat ask [-device <id>] [-model <name>] "<question>"
                            ask a local model, optionally about a device
  perekat llm doctor        check for a local model server (Ollama, llama.cpp, LM Studio)
  perekat agent policy [read-only|workspace|interactive]
                            show or change what agents may do on this device

Remote access, for devices that are not on the same network:
  perekat relay                         show the status and the code other devices join with
  perekat relay setup [user@]host[:port]   install a relay server on your own VPS over SSH
  perekat relay join <code>             join a server that another device set up
  perekat relay leave                   stop using the relay server

<device> is a device name or id as shown by "perekat devices".
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	var err error
	switch cmd, args := os.Args[1], os.Args[2:]; {
	case cmd == "version" || cmd == "--version":
		fmt.Println("perekat", version.Version)
	case cmd == "daemon":
		err = daemon(args)
	case cmd == "phone":
		// Not for people: this is how the Android application starts the daemon.
		err = phoneDaemon(args)
	case cmd == "devices" && len(args) == 0:
		err = devices()
	case cmd == "doctor" && len(args) == 0:
		err = doctor()
	case cmd == "refresh" && len(args) == 0:
		err = withClient(func(c *ipc.Client) error { return c.Refresh() })
	case cmd == "pair" && (len(args) == 1 || len(args) == 2):
		key := ""
		if len(args) == 2 {
			key = args[1]
		}
		err = pair(args[0], key)
	case cmd == "unpair" && len(args) == 1:
		err = unpair(args[0])
	case cmd == "remote" && len(args) == 1:
		err = remote(args[0])
	case cmd == "send" && len(args) >= 2:
		err = send(args[0], args[1:])
	case cmd == "run" && (len(args) == 1 || len(args) == 2):
		err = run(args[0], args[1:])
	case cmd == "commands" && len(args) == 0:
		err = commands()
	case cmd == "relay":
		err = relayCommand(args)
	case cmd == "ping" && len(args) == 1:
		err = withClient(func(c *ipc.Client) error { return c.Ping(args[0]) })
	case cmd == "ring" && len(args) == 1:
		err = withClient(func(c *ipc.Client) error { return c.Ring(args[0]) })
	case cmd == "screen":
		err = screenCommand(args)
	case cmd == "gesture":
		err = gestureCommand(args)
	case cmd == "mcp":
		err = mcpCommand(args)
	case cmd == "ask":
		err = askCommand(args)
	case cmd == "llm":
		err = llmCommand(args)
	case cmd == "agent":
		err = agentCommand(args)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "perekat:", err)
		os.Exit(1)
	}
}

func daemon(args []string) error {
	fs := flag.NewFlagSet("daemon", flag.ExitOnError)
	verbose := fs.Bool("v", false, "log ignored packets and failed connections")
	web := fs.String("web", "", "also serve the interface for a browser on this address")
	fs.Parse(args)

	level := slog.LevelInfo
	if *verbose {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *web != "" {
		var raw [16]byte
		rand.Read(raw[:])
		token := hex.EncodeToString(raw[:])
		app.Extra = func(ctx context.Context, c *core.Core) error {
			ln, err := net.Listen("tcp", *web)
			if err != nil {
				return err
			}
			// The token in the address is what admits the browser.
			fmt.Printf("interface: http://%s/#%s\n", ln.Addr(), token)
			return ipc.ServeHTTP(ctx, ln, c, token, ui.Assets(), nil, app.LocalOptions()...)
		}
	}
	return app.Run(ctx, log)
}

func devices() error {
	client, err := ipc.NewClient()
	if err != nil {
		return err
	}
	list, err := client.Devices()
	if err != nil {
		return err
	}
	if len(list) == 0 {
		fmt.Println("no devices found")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tTYPE\tADDRESS\tSTATUS\tID")
	for _, d := range list {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", d.Name, d.Type, d.Addr, status(d), d.ID)
	}
	return w.Flush()
}

// mcpCommand serves the device network as MCP tools over stdio or HTTP,
// installs client configurations, or checks the daemon connection with
// "doctor". During an MCP session standard output carries only JSON-RPC
// messages.
func mcpCommand(args []string) error {
	// Subcommands that need no daemon.
	if len(args) > 0 {
		switch args[0] {
		case "config":
			if len(args) != 2 {
				return fmt.Errorf("usage: perekat mcp config <client>")
			}
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			snippet, err := mcp.SnippetFor(args[1], exe)
			if err != nil {
				return err
			}
			fmt.Print(snippet)
			return nil
		case "install":
			return mcpInstall(args[1:])
		}
	}

	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	httpAddr := fs.String("http", "", "serve MCP over Streamable HTTP on this localhost address, e.g. 127.0.0.1:8717")
	if err := fs.Parse(args); err != nil {
		return err
	}
	client, err := ipc.NewClient()
	if err != nil {
		return err
	}
	if fs.NArg() == 1 && fs.Arg(0) == "doctor" {
		path, _ := ipc.SocketPath()
		fmt.Println("socket:", path)
		list, err := client.Devices()
		if err != nil {
			return err
		}
		fmt.Printf("daemon: reachable, %d device(s)\n", len(list))
		return nil
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("usage: perekat mcp [--http ADDR] | doctor | config <client> | install --client <name> [--dry-run]")
	}

	server := mcp.New(mcp.NewClient(client))
	if *httpAddr == "" {
		return server.Run(context.Background())
	}
	if !strings.Contains(*httpAddr, ":") {
		return fmt.Errorf("--http needs host:port, e.g. 127.0.0.1:8717")
	}
	dir, err := identity.Dir()
	if err != nil {
		return err
	}
	token, err := mcp.LoadToken(dir)
	if err != nil {
		return err
	}
	// A hint for the person starting it; stdout stays free of MCP traffic.
	fmt.Fprintf(os.Stderr, "MCP over HTTP on http://%s/mcp\nAuthorization: Bearer %s\n", *httpAddr, token)
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	return server.RunHTTP(context.Background(), *httpAddr, token, log)
}

// mcpInstall writes or prints a client configuration.
func mcpInstall(args []string) error {
	fs := flag.NewFlagSet("mcp install", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	client := fs.String("client", "", "the MCP client to configure")
	dryRun := fs.Bool("dry-run", false, "print the configuration instead of writing it")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *client == "" {
		return fmt.Errorf("usage: perekat mcp install --client <name> [--dry-run]")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	res, err := mcp.Install(*client, exe, *dryRun)
	if err != nil {
		return err
	}
	if *dryRun {
		fmt.Printf("# %s\n%s", res.Path, res.Content)
		return nil
	}
	if !res.Written {
		fmt.Printf("%s is already configured: %s\n", res.Client, res.Path)
		return nil
	}
	fmt.Printf("configured %s in %s\n", res.Client, res.Path)
	if res.Backup != "" {
		fmt.Printf("backup: %s\n", res.Backup)
	}
	return nil
}

// doctor checks the parts a local link depends on and prints what it finds.
// It returns an error only when the daemon cannot be reached: a missing relay
// or an offline device is reported, not fatal.
func doctor() error {
	fmt.Println("perekat doctor")
	path, err := ipc.SocketPath()
	if err != nil {
		return err
	}
	fmt.Println("socket:", path)

	client, err := ipc.NewClient()
	if err != nil {
		fmt.Println("daemon: NOT running:", err)
		return err
	}
	list, err := client.Devices()
	if err != nil {
		fmt.Println("daemon: NOT reachable:", err)
		return err
	}
	fmt.Printf("daemon: reachable, %d device(s)\n", len(list))

	if ips := discovery.LocalIPs(); len(ips) == 0 {
		fmt.Println("network: no local IPv4 address; discovery may not find anything")
	} else {
		parts := make([]string, 0, len(ips))
		for _, ip := range ips {
			parts = append(parts, ip.String())
		}
		fmt.Println("network:", strings.Join(parts, " "))
	}

	switch st, err := client.RelayStatus(); {
	case err != nil:
		fmt.Println("relay: status failed:", err)
	case !st.Configured:
		fmt.Println("relay: not configured")
	case st.Connected:
		fmt.Printf("relay: %s connected, %d peer(s), %d ms\n", st.Host, st.Peers, st.LatencyMS)
	default:
		fmt.Printf("relay: %s NOT connected\n", st.Host)
		if st.LastError != "" {
			fmt.Println("  last error:", st.LastError)
		}
	}

	if len(list) == 0 {
		fmt.Println("devices: none")
	}
	for _, d := range list {
		fmt.Println(deviceHealthLine(d))
	}
	return nil
}

// deviceHealthLine renders one device and its link telemetry.
func deviceHealthLine(d core.DeviceInfo) string {
	state := "offline"
	if h := d.Health; h != nil && h.Transport != "" && h.Transport != "offline" {
		state = h.Transport
		if h.RTTMs > 0 {
			state += fmt.Sprintf(" %d ms", h.RTTMs)
		}
		if h.UptimeSec > 0 {
			state += ", up " + (time.Duration(h.UptimeSec) * time.Second).String()
		}
		if h.Reconnects > 0 {
			state += fmt.Sprintf(", %d reconnect(s)", h.Reconnects)
		}
		if h.Streams {
			state += fmt.Sprintf(", streams (%d active)", h.ActiveStreams)
		}
		if h.LastError != "" {
			state += ", last error: " + h.LastError
		}
	} else if h != nil && h.Reconnects > 0 {
		state += fmt.Sprintf(", %d reconnect(s)", h.Reconnects)
	}
	pairing := "unpaired"
	if d.Paired {
		pairing = "paired"
	}
	return fmt.Sprintf("  %s (%s): %s, %s", d.Name, d.ID, state, pairing)
}

func status(d core.DeviceInfo) string {
	switch {
	case d.Pairing == "incoming":
		return "wants to pair, key " + d.Key
	case d.Pairing == "requested":
		return "waiting for it to accept, key " + d.Key
	case d.Remote:
		return "paired, under remote control"
	case d.Paired && d.Relayed:
		return "paired, via relay"
	case d.Paired && d.Connected:
		return "paired"
	case d.Paired:
		return "paired, offline"
	default:
		return "not paired"
	}
}

func pair(device, key string) error {
	client, err := ipc.NewClient()
	if err != nil {
		return err
	}
	d, err := client.Pair(device, key)
	if err != nil {
		return err
	}
	if d.Paired {
		fmt.Printf("paired with %s\n", d.Name)
		return nil
	}
	fmt.Printf("pair request sent to %s\nconfirm on that device that it shows the key %s\n", d.Name, d.Key)
	return nil
}

func unpair(device string) error {
	client, err := ipc.NewClient()
	if err != nil {
		return err
	}
	return client.Unpair(device)
}

func remote(device string) error {
	client, err := ipc.NewClient()
	if err != nil {
		return err
	}
	if device == "off" {
		return client.RemoteOff()
	}
	active, err := client.Remote(device)
	if err != nil {
		return err
	}
	if active {
		fmt.Printf("remote control on: the mouse now moves the pointer of %s\nrun `perekat remote off` to get it back\n", device)
	} else {
		fmt.Println("remote control off")
	}
	return nil
}

func withClient(do func(*ipc.Client) error) error {
	client, err := ipc.NewClient()
	if err != nil {
		return err
	}
	return do(client)
}

func send(device string, files []string) error {
	// -notify reports the outcome on the desktop: for a start from a menu,
	// where nobody reads what is printed.
	if device == "-notify" && len(files) >= 2 {
		device, files = files[0], files[1:]
		err := send(device, files)
		name := device
		if withClient(func(c *ipc.Client) error {
			list, err := c.Devices()
			for _, d := range list {
				if d.ID == device {
					name = d.Name
				}
			}
			return err
		}) != nil {
			name = device
		}
		if err != nil {
			desktop.Notify("Не отправлено на "+name, err.Error())
		} else {
			desktop.Notify("Перекат", fmt.Sprintf("Отправлено на %s: %d", name, len(files)))
		}
		return err
	}
	// The daemon opens the files itself, possibly from another directory.
	for i, f := range files {
		abs, err := filepath.Abs(f)
		if err != nil {
			return err
		}
		files[i] = abs
	}
	return withClient(func(c *ipc.Client) error { return c.Send(device, files) })
}

func run(device string, command []string) error {
	return withClient(func(c *ipc.Client) error {
		if len(command) == 1 {
			return c.Run(device, command[0])
		}
		list, err := c.Devices()
		if err != nil {
			return err
		}
		for _, d := range list {
			if d.ID != device && !strings.EqualFold(d.Name, device) {
				continue
			}
			if len(d.Commands) == 0 {
				fmt.Println("the device offers no commands")
			}
			for _, cmd := range d.Commands {
				fmt.Printf("%s\t%s\n", cmd.Name, cmd.Command)
			}
			return nil
		}
		return fmt.Errorf("no device named %q", device)
	})
}

func commands() error {
	return withClient(func(c *ipc.Client) error {
		path, err := c.CommandsPath()
		if err != nil {
			return err
		}
		fmt.Printf("Commands this machine offers to paired devices are defined in:\n  %s\n\nIt is a JSON object of name and shell command, for example:\n  {\"lock\": \"hyprlock\", \"sleep\": \"systemctl suspend\"}\n", path)
		return nil
	})
}

func relayCommand(args []string) error {
	return withClient(func(c *ipc.Client) error {
		switch {
		case len(args) == 0:
			st, err := c.RelayStatus()
			if err != nil {
				return err
			}
			if !st.Configured {
				fmt.Println("remote access is not set up; see `perekat relay setup`")
				return nil
			}
			state := "connected"
			if !st.Connected {
				state = "NOT connected"
			}
			fmt.Printf("relay server: %s (%s)\n", st.Host, state)
			if st.Peers > 0 || st.LatencyMS > 0 {
				fmt.Printf("devices online: %d, round trip: %d ms\n", st.Peers, st.LatencyMS)
			}
			if st.LastError != "" {
				fmt.Printf("last error: %s\n", st.LastError)
			}
			fmt.Printf("\nTo add another device, run on it:\n  perekat relay join '%s'\n", st.Code)
			return nil
		case args[0] == "setup" && len(args) == 2:
			target, err := deploy.ParseTarget(args[1])
			if err != nil {
				return err
			}
			fmt.Fprintf(os.Stderr, "Password for %s@%s (leave empty to use your SSH key): ", target.User, target.Host)
			password, err := term.ReadPassword(int(os.Stdin.Fd()))
			fmt.Fprintln(os.Stderr)
			if err != nil {
				return err
			}
			target.Password = string(password)
			fmt.Println("installing the relay server, this takes a few seconds...")
			if err := c.RelaySetup(target); err != nil {
				return err
			}
			fmt.Println("done: this device is connected")
			return relayCommand(nil)
		case args[0] == "join" && len(args) == 2:
			return c.RelayJoin(args[1])
		case args[0] == "leave" && len(args) == 1:
			return c.RelayLeave()
		}
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
		return nil
	})
}

func phoneDaemon(args []string) error {
	fs := flag.NewFlagSet("phone", flag.ExitOnError)
	dir := fs.String("dir", "", "the application's private folder")
	downloads := fs.String("downloads", "", "where received files go")
	name := fs.String("name", "", "the phone's name")
	nets := fs.String("nets", "", "the phone's addresses, comma-separated")
	fs.Parse(args)
	phone.SetNetworks(strings.Split(*nets, ","))
	if *dir == "" || *downloads == "" {
		return fmt.Errorf("phone needs -dir and -downloads")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	return phone.Run(ctx, log, *dir, *downloads, *name)
}
