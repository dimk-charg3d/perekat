package app

import (
	"context"
	"log/slog"
	"os/exec"

	"github.com/charg3d/perekat/internal/clipboard"
	"github.com/charg3d/perekat/internal/core"
	"github.com/charg3d/perekat/internal/desktop"
	"github.com/charg3d/perekat/internal/event"
	"github.com/charg3d/perekat/internal/feature"
	"github.com/charg3d/perekat/internal/settings"
	"github.com/charg3d/perekat/internal/task"
	"github.com/charg3d/perekat/internal/trust"
)

// moduleHost implements feature.Host over the running daemon. Every method is
// a real adapter: modules see the same devices, settings, events and desktop
// actions as the core, not a copy.
type moduleHost struct {
	log      *slog.Logger
	core     *core.Core
	settings *settings.Store
	dir      string
	trust    *trust.Store
}

func (h *moduleHost) Log() *slog.Logger            { return h.log }
func (h *moduleHost) Events() *event.Bus           { return h.core.Events() }
func (h *moduleHost) Settings() feature.Store      { return h.settings }
func (h *moduleHost) Devices() feature.DeviceView  { return h.core.FeatureDevices() }
func (h *moduleHost) Tasks() *task.Registry        { return h.core.Tasks() }
func (h *moduleHost) DataDir() string              { return h.dir }
func (h *moduleHost) Clipboard() feature.Clipboard { return clipboardService{} }
func (h *moduleHost) Desktop() feature.Desktop     { return desktopService{} }
func (h *moduleHost) Trust() feature.TrustView     { return trustView{store: h.trust} }

func (h *moduleHost) Send(deviceID, packetType string, body any) error {
	return h.core.SendTo(deviceID, packetType, body)
}

// clipboardService is the local clipboard.
type clipboardService struct{}

func (clipboardService) Set(text string) error     { return clipboard.Set(text) }
func (clipboardService) SetImage(png []byte) error { return clipboard.SetImage(png) }
func (clipboardService) Watch(ctx context.Context, onChange func(string)) error {
	return clipboard.Watch(ctx, onChange)
}
func (clipboardService) SetImageHook(hook func(png []byte)) { clipboard.OnImage = hook }

// desktopService runs the local actions features ask for.
type desktopService struct{}

func (desktopService) Notify(title, body string) { desktop.Notify(title, body) }
func (desktopService) NotifyAction(title, body, button string) bool {
	return desktop.NotifyAction(title, body, button)
}
func (desktopService) Open(target string) error { return desktop.Open(target) }
func (desktopService) Ring()                    { desktop.Ring() }
func (desktopService) Lock() error              { return desktop.Lock() }
func (desktopService) Battery() (int, bool, bool) {
	charge, charging, ok := desktop.Battery()
	return charge, charging, ok
}
func (desktopService) PauseMedia() []string        { return desktop.PauseMedia() }
func (desktopService) ResumeMedia(paused []string) { desktop.ResumeMedia(paused) }
func (desktopService) DownloadsDir() string        { return desktop.DownloadsDir() }
func (desktopService) Shell(command string) *exec.Cmd {
	return desktop.Shell(command)
}

// trustView is the pairing state of the trust store.
type trustView struct{ store *trust.Store }

func (t trustView) Paired(id string) bool {
	_, ok := t.store.Get(id)
	return ok
}
