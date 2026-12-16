package ipc

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	qrcode "github.com/skip2/go-qrcode"

	"github.com/charg3d/perekat/internal/core"
	"github.com/charg3d/perekat/internal/deploy"
	"github.com/charg3d/perekat/internal/desktop"
	"github.com/charg3d/perekat/internal/input"
	"github.com/charg3d/perekat/internal/version"
)

// route is one entry of the daemon's local API.
type route struct {
	Method  string
	Pattern string
	Handler http.HandlerFunc
}

// routes returns the local API routes, grouped by domain.
func routes(c *core.Core) []route {
	return newServer(c).Routes()
}

// act wraps an action on one device that reports only success or failure.
func act(do func(device string, r *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := do(r.URL.Query().Get("device"), r); err != nil {
			WriteError(w, http.StatusBadRequest, "bad_request", err.Error())
		}
	}
}

func registerDeviceRoutes(c *core.Core) []route {
	return []route{
		{http.MethodGet, "/self", func(w http.ResponseWriter, r *http.Request) {
			json.NewEncoder(w).Encode(c.Self())
		}},
		{http.MethodGet, "/devices", func(w http.ResponseWriter, r *http.Request) {
			devices := c.Devices()
			if devices == nil {
				devices = []core.DeviceInfo{}
			}
			json.NewEncoder(w).Encode(devices)
		}},
		{http.MethodPost, "/pair", func(w http.ResponseWriter, r *http.Request) {
			info, err := c.PairWithKey(r.URL.Query().Get("device"), r.URL.Query().Get("key"))
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			json.NewEncoder(w).Encode(info)
		}},
		{http.MethodPost, "/unpair", func(w http.ResponseWriter, r *http.Request) {
			if err := c.Unpair(r.URL.Query().Get("device")); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
			}
		}},
		{http.MethodPost, "/remote", func(w http.ResponseWriter, r *http.Request) {
			active, err := c.Remote(r.URL.Query().Get("device"))
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			json.NewEncoder(w).Encode(active)
		}},
		{http.MethodPost, "/remote/off", func(w http.ResponseWriter, r *http.Request) {
			c.RemoteOff()
		}},
		{http.MethodPost, "/ping", act(func(device string, _ *http.Request) error { return c.Ping(device) })},
		{http.MethodPost, "/text", act(func(device string, r *http.Request) error {
			var text string
			if err := json.NewDecoder(r.Body).Decode(&text); err != nil {
				return err
			}
			return c.SendText(device, text)
		})},
		{http.MethodPost, "/input", act(func(device string, r *http.Request) error {
			var events []input.Event
			if err := json.NewDecoder(r.Body).Decode(&events); err != nil {
				return err
			}
			return c.SendInput(device, events)
		})},
		{http.MethodPost, "/lock", act(func(device string, _ *http.Request) error { return c.Lock(device) })},
		{http.MethodPost, "/reply", act(func(device string, r *http.Request) error {
			var body struct{ Key, Text string }
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				return err
			}
			return c.Reply(device, body.Key, body.Text)
		})},
		{http.MethodGet, "/notifications", func(w http.ResponseWriter, r *http.Request) {
			json.NewEncoder(w).Encode(c.Notifications())
		}},
		{http.MethodPost, "/ring", act(func(device string, _ *http.Request) error { return c.Ring(device) })},
		{http.MethodPost, "/run", act(func(device string, r *http.Request) error {
			return c.Run(device, r.URL.Query().Get("command"))
		})},
		{http.MethodPost, "/refresh", func(w http.ResponseWriter, r *http.Request) {
			c.Refresh()
		}},
		// notify shows a notification here, or pings a device when one is
		// named.
		{http.MethodPost, "/notify", func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				Title  string `json:"title"`
				Body   string `json:"body"`
				Device string `json:"device"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				WriteError(w, http.StatusBadRequest, "bad_request", err.Error())
				return
			}
			if body.Device != "" {
				if err := c.Ping(body.Device); err != nil {
					WriteError(w, http.StatusBadRequest, "bad_request", err.Error())
				}
				return
			}
			if body.Title == "" && body.Body == "" {
				WriteError(w, http.StatusBadRequest, "bad_request", "empty notification")
				return
			}
			desktop.Notify(body.Title, body.Body)
			w.WriteHeader(http.StatusNoContent)
		}},
		// screen captures this device's display as PNG. Capturing another
		// device is not supported.
		{http.MethodGet, "/screen", func(w http.ResponseWriter, r *http.Request) {
			if d := r.URL.Query().Get("device"); d != "" && d != core.SelfDevice {
				WriteError(w, http.StatusBadRequest, "bad_request", "screen capture is only available on this device")
				return
			}
			png, err := desktop.Capture()
			if err != nil {
				WriteError(w, http.StatusInternalServerError, "capture_failed", err.Error())
				return
			}
			w.Header().Set("Content-Type", "image/png")
			w.Write(png)
		}},
	}
}

func registerFileRoutes(c *core.Core) []route {
	return []route{
		{http.MethodPost, "/fs", func(w http.ResponseWriter, r *http.Request) {
			var req core.FSRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			res, err := c.FS(r.URL.Query().Get("device"), req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			json.NewEncoder(w).Encode(res)
		}},
		{http.MethodPost, "/fs/paste", func(w http.ResponseWriter, r *http.Request) {
			var p Paste
			if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if err := c.FSPaste(p.Src, p.Paths, p.Dst, p.Dir, p.Move); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
			}
		}},
		{http.MethodPost, "/fs/preview", func(w http.ResponseWriter, r *http.Request) {
			p, err := c.FSPreview(r.URL.Query().Get("device"), r.URL.Query().Get("path"))
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			json.NewEncoder(w).Encode(p)
		}},
		{http.MethodPost, "/fs/open", func(w http.ResponseWriter, r *http.Request) {
			if err := c.FSOpen(r.URL.Query().Get("device"), r.URL.Query().Get("path")); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
			}
		}},
		// raw serves the content of a file, for previews and players; it honours
		// range requests, so a video can be wound.
		{http.MethodGet, "/fs/raw", func(w http.ResponseWriter, r *http.Request) {
			file, entry, err := c.FSReader(r.URL.Query().Get("device"), r.URL.Query().Get("path"))
			if err != nil {
				http.Error(w, err.Error(), http.StatusNotFound)
				return
			}
			http.ServeContent(w, r, entry.Name, time.Unix(entry.Modified, 0), file)
		}},
		{http.MethodGet, "/fs/thumb", func(w http.ResponseWriter, r *http.Request) {
			size, _ := strconv.Atoi(r.URL.Query().Get("size"))
			res, err := c.FS(r.URL.Query().Get("device"), core.FSRequest{Op: "thumb", Path: r.URL.Query().Get("path"), Length: size})
			if err != nil {
				http.Error(w, err.Error(), http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "image/jpeg")
			w.Header().Set("Cache-Control", "private, max-age=600")
			w.Write(res.Data)
		}},
		// upload puts files picked in the interface into a folder of a device.
		{http.MethodPost, "/fs/upload", func(w http.ResponseWriter, r *http.Request) {
			reader, err := r.MultipartReader()
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			for {
				part, err := reader.NextPart()
				if errors.Is(err, io.EOF) {
					return
				}
				if err == nil && part.FileName() != "" {
					err = c.FSUpload(r.URL.Query().Get("device"), r.URL.Query().Get("dir"), part.FileName(), 0, part)
				}
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
			}
		}},
	}
}

func registerClipboardRoutes(c *core.Core) []route {
	clipID := func(r *http.Request) int64 {
		id, _ := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
		return id
	}
	return []route{
		{http.MethodGet, "/clipboard", func(w http.ResponseWriter, r *http.Request) {
			json.NewEncoder(w).Encode(c.Clips())
		}},
		// POST /clipboard leaves text on this device without sending it to
		// any peer.
		{http.MethodPost, "/clipboard", func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				Text string `json:"text"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				WriteError(w, http.StatusBadRequest, "bad_request", err.Error())
				return
			}
			if err := c.SetClip(body.Text); err != nil {
				WriteError(w, http.StatusBadRequest, "bad_request", err.Error())
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}},
		{http.MethodPost, "/clipboard/use", func(w http.ResponseWriter, r *http.Request) {
			if err := c.UseClip(clipID(r)); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
			}
		}},
		{http.MethodPost, "/clipboard/pin", func(w http.ResponseWriter, r *http.Request) {
			c.PinClip(clipID(r))
		}},
		{http.MethodDelete, "/clipboard", func(w http.ResponseWriter, r *http.Request) {
			c.DropClips(clipID(r))
		}},
	}
}

func registerSettingsRoutes(c *core.Core) []route {
	return []route{
		// qr draws a QR code of a text, for a phone's camera to read.
		{http.MethodGet, "/qr", func(w http.ResponseWriter, r *http.Request) {
			png, err := qrcode.Encode(r.URL.Query().Get("text"), qrcode.Medium, 512)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "image/png")
			w.Write(png)
		}},
		{http.MethodGet, "/sync", func(w http.ResponseWriter, r *http.Request) {
			s, err := c.Sync(r.URL.Query().Get("device"))
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			json.NewEncoder(w).Encode(s)
		}},
		{http.MethodPut, "/sync", func(w http.ResponseWriter, r *http.Request) {
			var s core.SyncSettings
			err := json.NewDecoder(r.Body).Decode(&s)
			if err == nil {
				err = c.SaveSync(r.URL.Query().Get("device"), s)
			}
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
			}
		}},
		{http.MethodGet, "/version", func(w http.ResponseWriter, r *http.Request) {
			json.NewEncoder(w).Encode(version.Version)
		}},
		{http.MethodGet, "/ui", func(w http.ResponseWriter, r *http.Request) {
			w.Write(c.UIState())
		}},
		{http.MethodPut, "/ui", func(w http.ResponseWriter, r *http.Request) {
			data, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			if err == nil {
				err = c.SaveUIState(data)
			}
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
			}
		}},
		{http.MethodGet, "/settings", func(w http.ResponseWriter, r *http.Request) {
			json.NewEncoder(w).Encode(c.Settings())
		}},
		{http.MethodPut, "/settings", act(func(_ string, r *http.Request) error {
			var s core.Settings
			if err := json.NewDecoder(r.Body).Decode(&s); err != nil {
				return err
			}
			return c.SaveSettings(s)
		})},
		{http.MethodGet, "/commands", func(w http.ResponseWriter, r *http.Request) {
			json.NewEncoder(w).Encode(c.Commands())
		}},
		{http.MethodPut, "/commands", act(func(_ string, r *http.Request) error {
			var commands map[string]string
			if err := json.NewDecoder(r.Body).Decode(&commands); err != nil {
				return err
			}
			return c.SaveCommands(commands)
		})},
		{http.MethodGet, "/commands-path", func(w http.ResponseWriter, r *http.Request) {
			json.NewEncoder(w).Encode(c.CommandsPath())
		}},
	}
}

func registerRelayRoutes(c *core.Core) []route {
	return []route{
		{http.MethodGet, "/relay", func(w http.ResponseWriter, r *http.Request) {
			json.NewEncoder(w).Encode(c.RelayStatus())
		}},
		{http.MethodPost, "/relay/setup", act(func(_ string, r *http.Request) error {
			var target deploy.Target
			if err := json.NewDecoder(r.Body).Decode(&target); err != nil {
				return err
			}
			return c.RelaySetup(r.Context(), target)
		})},
		{http.MethodPost, "/relay/join", act(func(_ string, r *http.Request) error {
			var code string
			if err := json.NewDecoder(r.Body).Decode(&code); err != nil {
				return err
			}
			return c.RelayJoin(strings.TrimSpace(code))
		})},
		{http.MethodPost, "/relay/leave", act(func(string, *http.Request) error { return c.RelayLeave() })},
	}
}

func registerTransferRoutes(c *core.Core) []route {
	return []route{
		{http.MethodPost, "/send", act(func(device string, r *http.Request) error {
			var paths []string
			if err := json.NewDecoder(r.Body).Decode(&paths); err != nil {
				return err
			}
			return c.SendFiles(device, paths)
		})},
		{http.MethodGet, "/transfers", func(w http.ResponseWriter, r *http.Request) {
			json.NewEncoder(w).Encode(c.Transfers())
		}},
	}
}
