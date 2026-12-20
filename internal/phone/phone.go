// Package phone runs the daemon inside the Android application: the same
// daemon as on a computer, with the interface served to the application's
// web view over a local port and a few extra calls for the application.
package phone

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charg3d/perekat/internal/app"
	"github.com/charg3d/perekat/internal/core"
	"github.com/charg3d/perekat/internal/discovery"
	"github.com/charg3d/perekat/internal/feature"
	"github.com/charg3d/perekat/internal/identity"
	"github.com/charg3d/perekat/internal/ipc"
	"github.com/charg3d/perekat/internal/phonehost"
	"github.com/charg3d/perekat/internal/ui"
)

// Run starts the daemon and prints the address of the interface as the first
// line of output, for the application to open. It returns when ctx ends.
func Run(ctx context.Context, log *slog.Logger, configDir, downloadDir, deviceName string) error {
	identity.SetDir(configDir)
	self, err := identity.LoadOrCreate(configDir)
	if err != nil {
		return err
	}
	// A new installation is named after the phone model.
	if self.Type != "phone" {
		self.Type = "phone"
		if deviceName != "" {
			self.Name = deviceName
		}
		if err := identity.Save(configDir, self); err != nil {
			return err
		}
	}
	phonehost.SetDownloadDir(downloadDir)
	// Keep the socket of the local API inside the application's own folder.
	os.Setenv("XDG_RUNTIME_DIR", configDir)
	useFixedDNS()

	// The port is chosen once, so the page stays valid across daemon restarts.
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	addr := probe.Addr().String()
	probe.Close()
	var raw [16]byte
	rand.Read(raw[:])
	token := hex.EncodeToString(raw[:])

	announced := false
	app.Extra = func(ctx context.Context, c *core.Core) error {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return err
		}
		if !announced {
			announced = true
			fmt.Printf("http://%s/#%s\n", addr, token)
		}
		return ipc.ServeHTTP(ctx, ln, c, token, ui.Assets(), hostRoutes(c), app.LocalOptions()...)
	}
	return app.Run(ctx, log)
}

// hostRoutes are the calls the application makes on its own behalf.
func hostRoutes(c *core.Core) http.Handler {
	mux := bridgeRoutes()
	// next hands over one thing to do, or nothing after a while, so the
	// application can keep a request open instead of polling.
	mux.HandleFunc("GET /host/next", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		if e, ok := phonehost.Next(ctx); ok {
			json.NewEncoder(w).Encode(e)
		}
	})
	mux.HandleFunc("POST /host/clipboard", func(w http.ResponseWriter, r *http.Request) {
		var text string
		// The application sends a JSON string. A body larger than any real
		// clipboard is refused before it is decoded.
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, maxClipboardBytes)).Decode(&text) != nil {
			return
		}
		if clean, err := cleanClipboard(text); err == nil {
			phonehost.ClipboardChanged(clean)
		}
	})
	mux.HandleFunc("POST /host/battery", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Charge   int  `json:"charge"`
			Charging bool `json:"charging"`
		}
		if json.NewDecoder(r.Body).Decode(&b) == nil {
			phonehost.SetBattery(b.Charge, b.Charging)
		}
	})
	// notification passes on a notification the phone has shown.
	mux.HandleFunc("POST /host/notification", func(w http.ResponseWriter, r *http.Request) {
		var n core.Notification
		if json.NewDecoder(r.Body).Decode(&n) == nil {
			c.Notified(n)
		}
	})
	// network lists the phone's addresses, as "address/prefix length".
	mux.HandleFunc("POST /host/network", func(w http.ResponseWriter, r *http.Request) {
		var list []string
		if json.NewDecoder(r.Body).Decode(&list) != nil {
			return
		}
		SetNetworks(list)
		c.Refresh()
	})
	// state is what the daemon announces and how its links are doing, for
	// the application's status notification.
	mux.HandleFunc("GET /host/state", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(HostState(c))
	})
	return mux
}

// bridgeRoutes are the calls from the application about what only it can do:
// capture the screen, read the accessibility tree, replay touches.
func bridgeRoutes() *http.ServeMux {
	mux := http.NewServeMux()
	// screen receives one frame of the display, captured on demand after
	// the daemon asked for it. An error in the query says why there is none.
	mux.HandleFunc("POST /host/screen", func(w http.ResponseWriter, r *http.Request) {
		if msg := r.URL.Query().Get("error"); msg != "" {
			phonehost.ScreenFailed(errors.New(msg))
			return
		}
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 32<<20))
		if err != nil {
			phonehost.ScreenFailed(err)
			return
		}
		phonehost.ScreenFrame(data)
	})
	// ui receives the accessibility tree of the screen in front.
	mux.HandleFunc("POST /host/ui", func(w http.ResponseWriter, r *http.Request) {
		if msg := r.URL.Query().Get("error"); msg != "" {
			phonehost.UITreeFailed(errors.New(msg))
			return
		}
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<20))
		if err != nil {
			phonehost.UITreeFailed(err)
			return
		}
		phonehost.UITreeJSON(data)
	})
	// accessibility reports whether the service that replays touches is on.
	mux.HandleFunc("POST /host/accessibility", func(w http.ResponseWriter, r *http.Request) {
		var state struct {
			Active bool `json:"active"`
		}
		if json.NewDecoder(r.Body).Decode(&state) != nil {
			return
		}
		phonehost.SetAccessibility(state.Active)
	})
	// display receives the screen size in pixels, which turns the pixel points
	// of input.v1 into the fractions of the display a touch needs. The
	// application reports it again when the screen rotates.
	mux.HandleFunc("POST /host/display", func(w http.ResponseWriter, r *http.Request) {
		var size struct {
			Width  int `json:"width"`
			Height int `json:"height"`
		}
		if json.NewDecoder(r.Body).Decode(&size) != nil {
			return
		}
		if size.Width <= 0 || size.Height <= 0 || size.Width > maxDisplaySide || size.Height > maxDisplaySide {
			// A zero or absurd size would make every pixel gesture divide
			// by nothing or land nowhere; keep the last good one.
			return
		}
		phonehost.SetDisplaySize(size.Width, size.Height)
	})
	return mux
}

// maxClipboardBytes bounds the clipboard text the application reports. A
// clipboard is small; a larger body is a mistake or an attack, not text.
const maxClipboardBytes = 1 << 20

// maxDisplaySide bounds a reported screen side. No display is wider than
// this, and it keeps the pixel-to-fraction division sane.
const maxDisplaySide = 32768

// cleanClipboard keeps the exact characters the phone copied, and refuses
// text that cannot be shown faithfully: invalid UTF-8 would reach every agent
// as replacement characters. NUL is dropped because it truncates in most
// places that store text.
func cleanClipboard(text string) (string, error) {
	if len(text) > maxClipboardBytes {
		return "", fmt.Errorf("clipboard text is %d bytes, more than %d", len(text), maxClipboardBytes)
	}
	if !utf8.ValidString(text) {
		return "", errors.New("clipboard text is not valid UTF-8")
	}
	text = strings.ReplaceAll(text, "\x00", "")
	if text == "" {
		return "", errors.New("clipboard text is empty")
	}
	return text, nil
}

// State is the part of the daemon the Android application shows: the
// capabilities of perekat.caps, their limits, and the health of each link.
type State struct {
	Caps          map[string]int    `json:"caps"`
	Limits        core.Limits       `json:"limits"`
	Devices       []core.DeviceInfo `json:"devices"`
	Accessibility bool              `json:"accessibility"`
}

// HostState collects the current state of the daemon.
func HostState(c *core.Core) State {
	devices := c.Devices()
	if devices == nil {
		devices = []core.DeviceInfo{}
	}
	return stateOf(core.LocalCapabilities(), core.DefaultLimits(), devices, phonehost.Accessibility())
}

// stateOf builds the state from its parts, so the shape the application reads
// is testable without a running daemon.
func stateOf(capabilities []feature.Capability, limits core.Limits, devices []core.DeviceInfo, accessibility bool) State {
	caps := make(map[string]int)
	for _, capability := range capabilities {
		caps[capability.Name] = capability.Version.Major
	}
	if devices == nil {
		devices = []core.DeviceInfo{}
	}
	return State{
		Caps:          caps,
		Limits:        limits,
		Devices:       devices,
		Accessibility: accessibility,
	}
}

// SetNetworks records the phone's addresses, each given as "address/prefix
// length". A prefix of 32 marks a network without broadcast, such as a VPN.
func SetNetworks(list []string) {
	nets := []*net.IPNet{}
	for _, item := range list {
		ip, ipnet, err := net.ParseCIDR(item)
		if err != nil {
			continue
		}
		if ones, bits := ipnet.Mask.Size(); ones == bits {
			nets = append(nets, &net.IPNet{IP: ip})
		} else {
			nets = append(nets, &net.IPNet{IP: ip, Mask: ipnet.Mask})
		}
	}
	discovery.SetLocalNets(nets)
}

// useFixedDNS points name lookups at public servers. A plain Linux program on
// Android finds no resolver configuration and would ask the phone itself.
func useFixedDNS() {
	servers := []string{"1.1.1.1:53", "8.8.8.8:53"}
	net.DefaultResolver = &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			var lastErr error
			for _, server := range servers {
				conn, err := d.DialContext(ctx, network, server)
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			return nil, lastErr
		},
	}
}
