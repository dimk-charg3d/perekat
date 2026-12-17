// Package featuretest provides an in-memory feature.Host for module tests.
package featuretest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os/exec"
	"sort"
	"sync"

	"github.com/charg3d/perekat/internal/event"
	"github.com/charg3d/perekat/internal/feature"
	"github.com/charg3d/perekat/internal/task"
)

// Devices is a mutable DeviceView.
type Devices struct {
	mu    sync.Mutex
	order []string
	byID  map[string]feature.DeviceInfo
}

// NewDevices returns an empty device view.
func NewDevices() *Devices { return &Devices{byID: map[string]feature.DeviceInfo{}} }

// Add puts a device in the view.
func (d *Devices) Add(info feature.DeviceInfo) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.byID[info.ID]; !ok {
		d.order = append(d.order, info.ID)
	}
	d.byID[info.ID] = info
}

// List implements feature.DeviceView in insertion order.
func (d *Devices) List() []feature.DeviceInfo {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]feature.DeviceInfo, 0, len(d.order))
	for _, id := range d.order {
		out = append(out, d.byID[id])
	}
	return out
}

// Get implements feature.DeviceView.
func (d *Devices) Get(id string) (feature.DeviceInfo, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	info, ok := d.byID[id]
	return info, ok
}

// Paired implements feature.DeviceView.
func (d *Devices) Paired(id string) bool {
	info, ok := d.Get(id)
	return ok && info.Paired
}

// Update implements feature.DeviceView.
func (d *Devices) Update(id string, fn func(*feature.DeviceInfo)) bool {
	if fn == nil {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	info, ok := d.byID[id]
	if !ok {
		return false
	}
	fn(&info)
	d.byID[id] = info
	return true
}

// Store is an in-memory feature.Store.
type Store struct {
	mu     sync.Mutex
	schema map[string]map[string]any
	values map[string]map[string]any
}

// NewStore returns an empty store.
func NewStore() *Store {
	return &Store{schema: map[string]map[string]any{}, values: map[string]map[string]any{}}
}

// Register implements feature.Store.
func (s *Store) Register(ns string, defaults map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, dup := s.schema[ns]; dup {
		return errors.New("namespace registered twice")
	}
	s.schema[ns] = defaults
	return nil
}

// Get implements feature.Store.
func (s *Store) Get(ns, key string, out any) (bool, error) {
	s.mu.Lock()
	defaults, ok := s.schema[ns]
	if !ok {
		s.mu.Unlock()
		return false, errors.New("unknown namespace")
	}
	value, known := defaults[key]
	if v, set := s.values[ns][key]; set {
		value = v
	}
	s.mu.Unlock()
	if !known {
		return false, errors.New("unknown key")
	}
	data, err := json.Marshal(value)
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(data, out)
}

// Set implements feature.Store.
func (s *Store) Set(ns, key string, v any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	defaults, ok := s.schema[ns]
	if !ok {
		return errors.New("unknown namespace")
	}
	if _, known := defaults[key]; !known {
		return errors.New("unknown key")
	}
	if s.values[ns] == nil {
		s.values[ns] = map[string]any{}
	}
	s.values[ns][key] = v
	return nil
}

// Snapshot implements feature.Store.
func (s *Store) Snapshot(ns string) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	defaults, ok := s.schema[ns]
	if !ok {
		return nil
	}
	out := make(map[string]any, len(defaults))
	for key, value := range defaults {
		out[key] = value
	}
	for key, value := range s.values[ns] {
		out[key] = value
	}
	return out
}

// Clipboard records what a module does with the local clipboard.
type Clipboard struct {
	mu    sync.Mutex
	Text  string
	Image []byte
	Hook  func([]byte)
}

func (c *Clipboard) Set(text string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Text = text
	return nil
}

func (c *Clipboard) SetImage(png []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Image = append([]byte(nil), png...)
	return nil
}

func (c *Clipboard) Watch(ctx context.Context, onChange func(string)) error {
	<-ctx.Done()
	return nil
}

func (c *Clipboard) SetImageHook(hook func(png []byte)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Hook = hook
}

// Desktop records the local actions a module asks for.
type Desktop struct {
	mu sync.Mutex

	Notifications []string
	Action        bool
	Opened        []string
	Ringed        int
	Locked        int
	Charge        int
	Charging      bool
	HasBattery    bool
	Paused        []string
	Resumed       []string
	Shells        []string
	Downloads     string
}

func (d *Desktop) Notify(title, body string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.Notifications = append(d.Notifications, title+"|"+body)
}

func (d *Desktop) NotifyAction(title, body, button string) bool {
	d.Notify(title, body+"|"+button)
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.Action
}

func (d *Desktop) Open(target string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.Opened = append(d.Opened, target)
	return nil
}

func (d *Desktop) Ring() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.Ringed++
}

func (d *Desktop) Lock() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.Locked++
	return nil
}

func (d *Desktop) Battery() (int, bool, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.Charge, d.Charging, d.HasBattery
}

// SetBattery changes what Battery reports.
func (d *Desktop) SetBattery(charge int, charging, ok bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.Charge, d.Charging, d.HasBattery = charge, charging, ok
}

// RingedCount returns how many ring requests arrived.
func (d *Desktop) RingedCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.Ringed
}

// LockedCount returns how many lock requests arrived.
func (d *Desktop) LockedCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.Locked
}

func (d *Desktop) PauseMedia() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.Paused = append([]string(nil), d.Paused...)
	return d.Paused
}

func (d *Desktop) ResumeMedia(paused []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.Resumed = append(d.Resumed, paused...)
}

func (d *Desktop) DownloadsDir() string { return d.Downloads }

// Shell records the command line and returns a harmless command.
func (d *Desktop) Shell(command string) *exec.Cmd {
	d.mu.Lock()
	d.Shells = append(d.Shells, command)
	d.mu.Unlock()
	return exec.Command("true")
}

// Shelled returns the command lines run so far.
func (d *Desktop) Shelled() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.Shells...)
}

// Trust is an in-memory TrustView.
type Trust struct {
	mu     sync.Mutex
	paired map[string]bool
}

// NewTrust returns an empty trust view.
func NewTrust() *Trust { return &Trust{paired: map[string]bool{}} }

// Pair marks a device paired.
func (t *Trust) Pair(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.paired[id] = true
}

func (t *Trust) Paired(id string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.paired[id]
}

// SentPacket is one packet a module sent.
type SentPacket struct {
	DeviceID string
	Type     string
	Body     any
}

// Host is a feature.Host that records what modules do.
type Host struct {
	Logger     *slog.Logger
	Bus        *event.Bus
	Settings2  *Store
	Devices2   *Devices
	Clipboard2 *Clipboard
	Desktop2   *Desktop
	Trust2     *Trust
	Dir        string

	mu   sync.Mutex
	sent []SentPacket
}

// NewHost returns a host with empty services.
func NewHost() *Host {
	return &Host{
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		Bus:        event.New(),
		Settings2:  NewStore(),
		Devices2:   NewDevices(),
		Clipboard2: &Clipboard{},
		Desktop2:   &Desktop{},
		Trust2:     NewTrust(),
		Dir:        ".",
	}
}

func (h *Host) Log() *slog.Logger            { return h.Logger }
func (h *Host) Events() *event.Bus           { return h.Bus }
func (h *Host) Settings() feature.Store      { return h.Settings2 }
func (h *Host) Devices() feature.DeviceView  { return h.Devices2 }
func (h *Host) Clipboard() feature.Clipboard { return h.Clipboard2 }
func (h *Host) Desktop() feature.Desktop     { return h.Desktop2 }
func (h *Host) Trust() feature.TrustView     { return h.Trust2 }
func (h *Host) DataDir() string              { return h.Dir }

func (h *Host) Tasks() *task.Registry { return nil }

func (h *Host) Send(deviceID, packetType string, body any) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sent = append(h.sent, SentPacket{DeviceID: deviceID, Type: packetType, Body: body})
	return nil
}

// Sent returns the packets sent so far.
func (h *Host) Sent() []SentPacket {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]SentPacket(nil), h.sent...)
}

// SentTypes returns the packet types sent so far, sorted.
func (h *Host) SentTypes() []string {
	var out []string
	for _, p := range h.Sent() {
		out = append(out, p.Type)
	}
	sort.Strings(out)
	return out
}
