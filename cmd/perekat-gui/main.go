// perekat-gui is the desktop window. It talks to the daemon through the local
// API and starts one inside its own process when none is running.
package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/charg3d/perekat/internal/agentpolicy"
	"github.com/charg3d/perekat/internal/app"
	"github.com/charg3d/perekat/internal/core"
	"github.com/charg3d/perekat/internal/deploy"
	"github.com/charg3d/perekat/internal/desktop"
	"github.com/charg3d/perekat/internal/identity"
	"github.com/charg3d/perekat/internal/ipc"
	"github.com/charg3d/perekat/internal/protocol"
	"github.com/charg3d/perekat/internal/ui"
	"github.com/charg3d/perekat/internal/version"
)

// State is everything the window shows.
type State struct {
	Self      protocol.Identity   `json:"self"`
	Devices   []core.DeviceInfo   `json:"devices"`
	Transfers []core.TransferInfo `json:"transfers"`
	Relay     core.RelayStatus    `json:"relay"`
	// Notes are the recent notifications of the phones.
	Notes []core.Notification `json:"notes"`
}

// App is the set of calls available to the window's scripts.
type App struct {
	ctx    context.Context
	client *ipc.Client
	view   string
	open   string
	// events sends one event to the page. It is set once the window exists;
	// without it (a test, or a call before startup) an event is dropped
	// rather than crashing.
	events func(name string, data ...interface{})
}

// InitialView names the page the window opens on: "", "relay", "settings" or
// "files" for the file browser of the first device that has one.
func (a *App) InitialView() string { return a.view }

func (a *App) State() (State, error) {
	self, err := a.client.Self()
	if err != nil {
		return State{}, err
	}
	devices, err := a.client.Devices()
	if err != nil {
		return State{}, err
	}
	transfers, err := a.client.Transfers()
	if err != nil {
		return State{}, err
	}
	relay, err := a.client.RelayStatus()
	if err != nil {
		return State{}, err
	}
	notes, _ := a.client.Notifications()
	return State{Self: self, Devices: devices, Transfers: transfers, Relay: relay, Notes: notes}, nil
}

// RelaySetup installs a relay server on the user's own machine and joins it.
// address is host or host:port, as for SSH.
func (a *App) RelaySetup(address, user, password string) error {
	target, err := deploy.ParseTarget(strings.TrimSpace(address))
	if err != nil {
		return err
	}
	if user = strings.TrimSpace(user); user != "" {
		target.User = user
	}
	target.Password = password
	return a.client.RelaySetup(target)
}

func (a *App) RelayJoin(code string) error { return a.client.RelayJoin(code) }

func (a *App) RelayLeave() error { return a.client.RelayLeave() }

// Copy puts text into the clipboard.
func (a *App) Copy(text string) error { return runtime.ClipboardSetText(a.ctx, text) }

// SendFiles asks which files to send and delivers them to the device. It
// returns how many were sent; zero means the dialog was dismissed.
func (a *App) SendFiles(id, title string) (int, error) {
	paths, err := runtime.OpenMultipleFilesDialog(a.ctx, runtime.OpenDialogOptions{Title: title})
	if err != nil || len(paths) == 0 {
		return 0, err
	}
	return len(paths), a.client.Send(id, paths)
}

// FS performs a file operation on a device, or on this one when id is "self".
func (a *App) FS(id string, req core.FSRequest) (core.FSResult, error) {
	return a.client.FS(id, req)
}

// FSPaste copies or moves files into a folder, on the same device or another.
func (a *App) FSPaste(src string, paths []string, dst, dir string, move bool) error {
	return a.client.FSPaste(ipc.Paste{Src: src, Paths: paths, Dst: dst, Dir: dir, Move: move})
}

// Lock asks a device to lock its screen.
func (a *App) Lock(id string) error { return a.client.Lock(id) }

// Reply answers a message shown in a notification of a phone.
func (a *App) Reply(id, key, text string) error { return a.client.Reply(id, key, text) }

// Clips returns the clipboard history, newest first.
func (a *App) Clips() ([]core.ClipEntry, error) { return a.client.Clips() }

// ClipAction uses, pins or drops an entry of the clipboard history; the id
// travels as text, being too long for a script's number.
func (a *App) ClipAction(action, id string) error {
	n, _ := strconv.ParseInt(id, 10, 64)
	return a.client.ClipAction(action, n)
}

// QR returns a QR code of a text as a picture to put into the page.
func (a *App) QR(text string) (string, error) {
	png, err := a.client.QR(text)
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(png), err
}

// Sync returns what is shared with a device.
func (a *App) Sync(id string) (core.SyncSettings, error) { return a.client.Sync(id) }

func (a *App) SaveSync(id string, s core.SyncSettings) error { return a.client.SaveSync(id, s) }

// Version is the version of this build.
func (a *App) Version() string { return version.Version }

// UIState returns what the window remembers between runs, as JSON.
func (a *App) UIState() (string, error) { return a.client.UIState() }

func (a *App) SaveUIState(state string) error { return a.client.SaveUIState(state) }

// FSUploadPaths puts files of this machine, named by path, into a folder of
// a device: what dropping files onto the window does.
func (a *App) FSUploadPaths(id, dir string, paths []string) error {
	return a.client.FSPaste(ipc.Paste{Src: core.SelfDevice, Paths: paths, Dst: id, Dir: dir})
}

// FSPreview prepares an office document for showing in the window.
func (a *App) FSPreview(id, path string) (core.Preview, error) { return a.client.FSPreview(id, path) }

// InitialPath is the file or folder the window was asked to open.
func (a *App) InitialPath() string { return a.open }

// FSOpen opens a file with the program this machine uses for it.
func (a *App) FSOpen(id, path string) error { return a.client.FSOpen(id, path) }

// FSUpload asks which files of this machine to put into a folder of a device
// and returns how many were picked.
func (a *App) FSUpload(id, dir, title string) (int, error) {
	paths, err := runtime.OpenMultipleFilesDialog(a.ctx, runtime.OpenDialogOptions{Title: title})
	if err != nil || len(paths) == 0 {
		return 0, err
	}
	return len(paths), a.client.FSPaste(ipc.Paste{Src: core.SelfDevice, Paths: paths, Dst: id, Dir: dir})
}

// callContext is the window's context, or a plain one before Wails started.
func (a *App) callContext() context.Context {
	if a.ctx != nil {
		return a.ctx
	}
	return context.Background()
}

// AgentApprovals lists the approvals waiting for a person.
func (a *App) AgentApprovals() ([]agentpolicy.Approval, error) {
	return a.client.AgentApprovals(a.callContext())
}

// DecideApproval answers an approval: allow_once, allow_15m or deny.
func (a *App) DecideApproval(id, decision string) (agentpolicy.Approval, error) {
	choice, err := agentpolicy.ParseChoice(decision)
	if err != nil {
		return agentpolicy.Approval{}, err
	}
	return a.client.AgentDecide(a.callContext(), id, choice)
}

// AgentAudit returns the latest audit entries.
func (a *App) AgentAudit() ([]agentpolicy.AuditEntry, error) {
	return a.client.AgentAudit(a.callContext(), 0, 100)
}

// AgentTasks returns compute jobs, running stream tasks and task services.
func (a *App) AgentTasks() (ipc.AgentTasks, error) {
	return a.client.AgentTasks(a.callContext())
}

// AgentPolicy returns the access policy in force.
func (a *App) AgentPolicy() (ipc.AgentPolicy, error) {
	return a.client.AgentPolicy(a.callContext())
}

// SaveAgentPolicy changes the access profile, roots or allowed recipes.
func (a *App) SaveAgentPolicy(p ipc.AgentPolicy) (ipc.AgentPolicy, error) {
	return a.client.SaveAgentPolicy(a.callContext(), p)
}

// AgentMCP returns the state of the MCP over HTTP endpoint.
func (a *App) AgentMCP() (ipc.MCPStatus, error) {
	return a.client.AgentMCP(a.callContext())
}

// SaveAgentMCP turns the MCP over HTTP endpoint on or off.
func (a *App) SaveAgentMCP(on bool) (ipc.MCPStatus, error) {
	return a.client.SaveAgentMCP(a.callContext(), on)
}

// CheckAgentMCP self-checks the MCP over HTTP endpoint.
func (a *App) CheckAgentMCP() (ipc.MCPCheck, error) {
	return a.client.CheckAgentMCP(a.callContext())
}

func (a *App) Settings() (core.Settings, error)   { return a.client.Settings() }
func (a *App) SaveSettings(s core.Settings) error { return a.client.SaveSettings(s) }

// SetDeviceColor chooses the colour a device is shown in.
func (a *App) SetDeviceColor(id, color string) error {
	s, err := a.client.Settings()
	if err != nil {
		return err
	}
	s.Colors[id] = color
	return a.client.SaveSettings(s)
}

// Commands returns the commands this device offers to others.
func (a *App) Commands() (map[string]string, error) { return a.client.Commands() }

func (a *App) SaveCommands(commands map[string]string) error { return a.client.SaveCommands(commands) }

// ChooseFolder asks for a folder; an empty result means the dialog was dismissed.
func (a *App) ChooseFolder(current, title string) (string, error) {
	return runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{Title: title, DefaultDirectory: current})
}

func (a *App) Run(id, command string) error { return a.client.Run(id, command) }

func (a *App) Ping(id string) error { return a.client.Ping(id) }

func (a *App) Ring(id string) error { return a.client.Ring(id) }

func (a *App) Refresh() error { return a.client.Refresh() }

func (a *App) Pair(id, key string) error {
	_, err := a.client.Pair(id, key)
	return err
}

func (a *App) Unpair(id string) error { return a.client.Unpair(id) }

func (a *App) Remote(id string) error {
	_, err := a.client.Remote(id)
	return err
}

func (a *App) RemoteOff() error { return a.client.RemoteOff() }

func (a *App) Quit() { runtime.Quit(a.ctx) }

// onReply is set once the window exists; the daemon calls it through.
var onReply func(deviceID string)

// daemonCore is the daemon running inside this process, once it is up.
var daemonCore atomic.Pointer[core.Core]

func init() {
	app.Extra = func(ctx context.Context, c *core.Core) error {
		daemonCore.Store(c)
		c.OnReply = func(id string) {
			if onReply != nil {
				onReply(id)
			}
		}
		<-ctx.Done()
		return nil
	}
}

// stopped is closed when the daemon inside this process has shut down.
var stopped = make(chan struct{})

// ensureDaemon starts a daemon in this process unless one already answers.
func ensureDaemon(ctx context.Context, client *ipc.Client, log *slog.Logger) error {
	if _, err := client.Self(); err == nil {
		close(stopped)
		return nil
	}
	failed := make(chan error, 1)
	go func() {
		failed <- app.Run(ctx, log)
		close(stopped)
	}()
	for range 50 {
		select {
		case err := <-failed:
			return err
		case <-time.After(100 * time.Millisecond):
		}
		if _, err := client.Self(); err == nil {
			return nil
		}
	}
	return fmt.Errorf("daemon did not start")
}

func main() {
	view := flag.String("view", "", "page to open: relay, settings or files")
	open := flag.String("open", "", "a file or a folder of this machine to show in the file manager")
	hidden := flag.Bool("hidden", false, "start in the background, without showing the window")
	flag.Parse()
	if *open != "" {
		*view = "files"
		if abs, err := filepath.Abs(*open); err == nil {
			*open = abs
		}
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	client, err := ipc.NewClient()
	// The daemon gets to shut down properly, however the window goes away:
	// it has network folders to unmount.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	shutdown := func() {
		stop()
		select {
		case <-stopped:
		case <-time.After(3 * time.Second):
		}
	}
	go func() {
		<-ctx.Done()
		shutdown()
		os.Exit(0)
	}()
	if err == nil {
		err = ensureDaemon(ctx, client, log)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "perekat:", err)
		os.Exit(1)
	}

	a := &App{client: client, view: *view, open: *open}
	// PEREKAT_BROWSER shows the interface in the browser instead of a window.
	// Without the component a window is drawn with, the interface goes
	// into a browser window at once: nothing is asked and nothing installed.
	if os.Getenv("PEREKAT_BROWSER") != "" || !canMakeWindow() {
		if err := inBrowser(ctx, stop); err != nil {
			fmt.Fprintln(os.Stderr, "perekat:", err)
		}
		shutdown()
		return
	}
	err = wails.Run(&options.App{
		Title:             "Перекат",
		Width:             980,
		Height:            660,
		MinWidth:          760,
		MinHeight:         520,
		BackgroundColour:  &options.RGBA{R: 0x16, G: 0x18, B: 0x1a, A: 0xff},
		AssetServer:       &assetserver.Options{Assets: ui.Assets(), Handler: client.Files()},
		Bind:              []any{a},
		HideWindowOnClose: true,
		StartHidden:       *hidden,
		// Files dropped from the system's file manager arrive with their paths.
		DragAndDrop: &options.DragAndDrop{EnableFileDrop: true},
		OnStartup: func(ctx context.Context) {
			a.ctx = ctx
			a.events = func(name string, data ...interface{}) { runtime.EventsEmit(ctx, name, data...) }
			// "Reply" on a notification brings the window up on that phone.
			onReply = func(id string) {
				runtime.WindowUnminimise(ctx)
				runtime.Show(ctx)
				runtime.WindowExecJS(ctx, fmt.Sprintf("show({ kind: 'device', id: %q })", id))
			}
			startTray(a)
		},
		// Closing the window keeps perekat running; launching it again brings
		// the window back.
		SingleInstanceLock: &options.SingleInstanceLock{
			UniqueId: "io.github.charg3d.perekat",
			OnSecondInstanceLaunch: func(options.SecondInstanceData) {
				runtime.WindowUnminimise(a.ctx)
				runtime.Show(a.ctx)
			},
		},
	})
	if err != nil {
		// No window could be made: on Windows that means the WebView2
		// runtime is missing and could not be installed. The interface is
		// the same in a browser, so it is shown there.
		fmt.Fprintln(os.Stderr, "perekat:", err)
		if berr := inBrowser(ctx, stop); berr != nil {
			fmt.Fprintln(os.Stderr, "perekat:", berr)
			shutdown()
			os.Exit(1)
		}
	}
	shutdown()
}

// inBrowser serves the interface on a local port and opens it in the
// default browser. It returns when the user quits from the page.
func inBrowser(ctx context.Context, quit func()) error {
	dir, err := identity.Dir()
	if err != nil {
		return err
	}
	note := filepath.Join(dir, "browser-url")
	c := daemonCore.Load()
	if c == nil {
		// Another perekat is already running and serving the page: go there.
		if address, err := os.ReadFile(note); err == nil && len(address) > 0 {
			return showPage(string(address))
		}
		return errors.New("no window could be opened")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	var raw [16]byte
	rand.Read(raw[:])
	token := hex.EncodeToString(raw[:])
	address := fmt.Sprintf("http://%s/#%s", ln.Addr(), token)
	os.WriteFile(note, []byte(address), 0o600)
	defer os.Remove(note)
	host := http.NewServeMux()
	host.HandleFunc("POST /host/quit", func(w http.ResponseWriter, r *http.Request) { quit() })
	showPage(address)
	return ipc.ServeHTTP(ctx, ln, c, token, ui.Assets(), host, app.LocalOptions()...)
}

// showPage shows the interface as a window of its own where a browser can
// do that, and as an ordinary browser tab where none can. The window may be
// closed and opened again; perekat keeps running behind it.
func showPage(address string) error {
	dir, err := identity.Dir()
	if err != nil {
		return desktop.Open(address)
	}
	for _, browser := range appBrowsers() {
		if _, err := os.Stat(browser); err != nil {
			continue
		}
		// A profile of its own keeps the window apart from the user's browser.
		cmd := exec.Command(browser, "--app="+address, "--user-data-dir="+filepath.Join(dir, "window"),
			"--window-size=1000,680", "--no-first-run", "--no-default-browser-check")
		if cmd.Start() == nil {
			go cmd.Wait()
			return nil
		}
	}
	return desktop.Open(address)
}
