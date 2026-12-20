package adb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The manager keeps several Android devices apart: which one a name means,
// which one is current, how often a lost device was retried and which port
// forwards must come back after a reconnect. The client alone stays stateless.

var (
	// ErrNoDevices says that adb listed nothing usable.
	ErrNoDevices = errors.New("adb: no devices are connected")
	// ErrUnknownDevice says that a name, alias, serial or model matched nothing.
	ErrUnknownDevice = errors.New("adb: no device matches the name")
	// ErrAmbiguous says that a name matched more than one device; the
	// manager never picks one of them silently.
	ErrAmbiguous = errors.New("adb: the device name matches more than one device")
	// ErrUnauthorized says that the device has not accepted this computer's
	// debugging key yet; only the person at the device can fix that.
	ErrUnauthorized = errors.New("adb: the device has not authorized this computer: accept the debugging key on the device")
	// ErrOffline says that adb still lists the device but cannot talk to it.
	ErrOffline = errors.New("adb: the device is offline")
)

// AmbiguousError lists what a query matched, so a caller can show the choices.
type AmbiguousError struct {
	Query   string
	Devices []Device
}

func (e *AmbiguousError) Error() string {
	var names []string
	for _, d := range e.Devices {
		names = append(names, describeDevice(d))
	}
	return fmt.Sprintf("%s: %q matches %s", ErrAmbiguous, e.Query, strings.Join(names, ", "))
}

// Is makes errors.Is(err, ErrAmbiguous) true for every ambiguity.
func (e *AmbiguousError) Is(target error) bool { return target == ErrAmbiguous }

// describeDevice names one device for a person: the model if it has one, the
// serial always, and the state when it is not usable.
func describeDevice(d Device) string {
	name := d.Model
	if name == "" {
		name = d.Product
	}
	if name == "" {
		return d.Serial
	}
	if !d.Usable() {
		return fmt.Sprintf("%s (%s, %s)", name, d.Serial, d.State)
	}
	return fmt.Sprintf("%s (%s)", name, d.Serial)
}

// deviceStateError explains why a listed device cannot take commands.
func deviceStateError(d Device) error {
	switch d.State {
	case "unauthorized":
		return fmt.Errorf("%w: %s", ErrUnauthorized, d.Serial)
	case "offline":
		return fmt.Errorf("%w: %s", ErrOffline, d.Serial)
	default:
		return fmt.Errorf("adb: device %s is %s", d.Serial, d.State)
	}
}

// Alias is one name a device answers to.
type Alias struct {
	Name   string `json:"name"`
	Serial string `json:"serial"`
}

// Backoff grows the wait between reconnect attempts. The zero value waits
// 500ms, doubles, and stops at 30s with a little jitter.
type Backoff struct {
	Min    time.Duration
	Max    time.Duration
	Factor float64
	// Jitter spreads a delay by this fraction either way, 0 to 1. Zero is
	// deterministic, which tests use.
	Jitter float64
}

// Delay is the wait before attempt (1 for the first retry).
func (b Backoff) Delay(attempt int) time.Duration {
	minimum := b.Min
	if minimum <= 0 {
		minimum = 500 * time.Millisecond
	}
	maximum := b.Max
	if maximum <= 0 {
		maximum = 30 * time.Second
	}
	if maximum < minimum {
		maximum = minimum
	}
	factor := b.Factor
	if factor <= 1 {
		factor = 2
	}
	if attempt < 1 {
		attempt = 1
	}
	d := float64(minimum)
	for i := 1; i < attempt && d < float64(maximum); i++ {
		d *= factor
	}
	if d > float64(maximum) {
		d = float64(maximum)
	}
	if b.Jitter > 0 {
		spread := d * b.Jitter
		d += (rand.Float64()*2 - 1) * spread
	}
	if d < float64(minimum) {
		d = float64(minimum)
	}
	if d > float64(maximum) {
		d = float64(maximum)
	}
	return time.Duration(d)
}

// Status is one device as the manager sees it now.
type Status struct {
	Serial string `json:"serial"`
	Alias  string `json:"alias,omitempty"`
	State  string `json:"state"`
	Usable bool   `json:"usable"`
	Model  string `json:"model,omitempty"`
	USB    bool   `json:"usb"`
	// Current is the device the manager last selected.
	Current bool `json:"current"`
	// Attempts counts reconnect attempts since the device was last usable.
	Attempts int `json:"attempts"`
	// LastError is why the last attempt failed, if it did.
	LastError string `json:"lastError,omitempty"`
	// NextRetry is when the watchdog tries again; zero when it does not.
	NextRetry time.Time `json:"nextRetry,omitempty"`
}

// Target is a device the watchdog keeps alive, with the forward that must be
// restored after every reconnect.
type Target struct {
	// Name is what the caller calls the device: an alias or a serial.
	Name string
	// Local and Remote are the adb forward endpoints, for example
	// "tcp:27183" and "tcp:27183". Empty means no forward.
	Local  string
	Remote string
}

// Event is one change the watchdog noticed.
type Event struct {
	At      time.Time `json:"at"`
	Target  string    `json:"target,omitempty"`
	Serial  string    `json:"serial,omitempty"`
	State   string    `json:"state"`
	Attempt int       `json:"attempt,omitempty"`
	Error   string    `json:"error,omitempty"`
	// Forwarded is set when the forward was (re)created.
	Forwarded bool `json:"forwarded,omitempty"`
}

// Manager tracks devices, aliases, reconnects and forwards around a Client.
// It is safe for concurrent use.
type Manager struct {
	Client  *Client
	Backoff Backoff
	// MaxAttempts bounds Ensure when the context has no deadline; zero
	// means 8.
	MaxAttempts int

	mu       sync.Mutex
	aliases  map[string]string
	current  string
	status   map[string]Status
	forwards map[string]Forward
	locks    map[string]*sync.Mutex
}

// NewManager returns a manager for a client.
func NewManager(c *Client) *Manager {
	if c == nil {
		c = &Client{}
	}
	return &Manager{
		Client:   c,
		aliases:  make(map[string]string),
		status:   make(map[string]Status),
		forwards: make(map[string]Forward),
		locks:    make(map[string]*sync.Mutex),
	}
}

// aliasPattern is what an alias may look like: a short token a person can
// type, never something adb would read as an option.
var aliasPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// SetAlias makes name mean serial. The name is matched without case.
func (m *Manager) SetAlias(name, serial string) error {
	name = strings.TrimSpace(name)
	if !aliasPattern.MatchString(name) {
		return fmt.Errorf("adb: invalid device alias %q", name)
	}
	if err := checkSerial(serial); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.aliases[strings.ToLower(name)] = serial
	return nil
}

// RemoveAlias forgets a name.
func (m *Manager) RemoveAlias(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.aliases, strings.ToLower(strings.TrimSpace(name)))
}

// Aliases lists the names, sorted.
func (m *Manager) Aliases() []Alias {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Alias, 0, len(m.aliases))
	for name, serial := range m.aliases {
		out = append(out, Alias{Name: name, Serial: serial})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Resolve turns an alias or a serial into a serial. A model name is not
// resolved here because it needs the device list; Choose does that.
func (m *Manager) Resolve(query string) (string, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return "", fmt.Errorf("%w: empty name", ErrUnknownDevice)
	}
	m.mu.Lock()
	serial, ok := m.aliases[strings.ToLower(query)]
	m.mu.Unlock()
	if ok {
		return serial, nil
	}
	if checkSerial(query) == nil {
		return query, nil
	}
	return "", fmt.Errorf("%w: %q", ErrUnknownDevice, query)
}

// Use makes a device current, so later calls can leave the name empty.
func (m *Manager) Use(query string) error {
	serial, err := m.Resolve(query)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.current = serial
	m.mu.Unlock()
	return nil
}

// Current returns the serial last selected, or "".
func (m *Manager) Current() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.current
}

// Devices lists what adb reports.
func (m *Manager) Devices(ctx context.Context) ([]Device, error) {
	return m.Client.List(ctx)
}

// matches reports whether a query names a device: by alias, serial, a unique
// serial prefix, or the model, product or device name adb printed.
func (m *Manager) matches(d Device, query string) bool {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return false
	}
	m.mu.Lock()
	aliasSerial, hasAlias := m.aliases[q]
	m.mu.Unlock()
	if hasAlias && aliasSerial == d.Serial {
		return true
	}
	serial := strings.ToLower(d.Serial)
	if serial == q || strings.HasPrefix(serial, q) {
		return true
	}
	for _, name := range []string{d.Model, d.Product, d.Device} {
		if name != "" && strings.ToLower(name) == q {
			return true
		}
	}
	return false
}

// resolveAmong finds the serial a name means, using the listed devices for a
// model name that Resolve alone cannot know.
func (m *Manager) resolveAmong(query string, devices []Device) (string, error) {
	if serial, err := m.Resolve(query); err == nil {
		return serial, nil
	}
	var found []Device
	for _, d := range devices {
		if m.matches(d, query) {
			found = append(found, d)
		}
	}
	switch len(found) {
	case 1:
		return found[0].Serial, nil
	case 0:
		return "", fmt.Errorf("%w: %q", ErrUnknownDevice, query)
	default:
		return "", &AmbiguousError{Query: query, Devices: found}
	}
}

// Choose returns the one device a query names. An empty query means the
// current device, else the only usable one: with several usable devices it
// refuses instead of guessing.
func (m *Manager) Choose(ctx context.Context, query string) (Device, error) {
	devices, err := m.Client.List(ctx)
	if err != nil {
		return Device{}, err
	}
	query = strings.TrimSpace(query)
	if query == "" {
		if current := m.Current(); current != "" {
			for _, d := range devices {
				if d.Serial == current {
					if !d.Usable() {
						return Device{}, deviceStateError(d)
					}
					return d, nil
				}
			}
		}
		var usable []Device
		for _, d := range devices {
			if d.Usable() {
				usable = append(usable, d)
			}
		}
		switch len(usable) {
		case 0:
			if len(devices) > 0 {
				return Device{}, deviceStateError(devices[0])
			}
			return Device{}, ErrNoDevices
		case 1:
			return usable[0], nil
		default:
			return Device{}, &AmbiguousError{Query: "the connected devices", Devices: usable}
		}
	}
	var found []Device
	for _, d := range devices {
		if m.matches(d, query) {
			found = append(found, d)
		}
	}
	switch len(found) {
	case 0:
		return Device{}, fmt.Errorf("%w: %q", ErrUnknownDevice, query)
	case 1:
		if !found[0].Usable() {
			return Device{}, deviceStateError(found[0])
		}
		return found[0], nil
	default:
		return Device{}, &AmbiguousError{Query: query, Devices: found}
	}
}

// Ensure returns a usable device, reconnecting it with exponential backoff
// while it is missing or offline. An unauthorized device is returned as an
// error at once: waiting cannot accept the key for the person.
func (m *Manager) Ensure(ctx context.Context, query string) (Device, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		query = m.Current()
	}
	maxAttempts := m.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 8
	}
	var lastErr error
	for attempt := 1; ; attempt++ {
		d, err := m.Choose(ctx, query)
		if err == nil {
			m.record(d.Serial, func(s *Status) {
				s.Attempts = 0
				s.LastError = ""
				s.NextRetry = time.Time{}
			})
			if query != "" {
				_ = m.Use(d.Serial)
			}
			return d, nil
		}
		lastErr = err
		if errors.Is(err, ErrUnauthorized) {
			return Device{}, err
		}
		if ctx.Err() != nil {
			return Device{}, ctx.Err()
		}
		if attempt >= maxAttempts {
			return Device{}, lastErr
		}
		if serial, rerr := m.Resolve(query); rerr == nil {
			_ = m.repair(ctx, serial)
		}
		delay := m.Backoff.Delay(attempt)
		m.recordSerial(query, func(s *Status) {
			s.Attempts = attempt
			s.LastError = lastErr.Error()
			s.NextRetry = time.Now().Add(delay)
		})
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return Device{}, ctx.Err()
		case <-timer.C:
		}
	}
}

// repair asks adb to bring a device back: a network device is connected
// again, a USB one is reconnected.
func (m *Manager) repair(ctx context.Context, serial string) error {
	if strings.Contains(serial, ":") {
		return m.Connect(ctx, serial)
	}
	return m.Reconnect(ctx, serial)
}

// checkHostPort accepts a Wi-Fi ADB address, host:port, and nothing else.
func checkHostPort(s string) error {
	if err := checkSerial(s); err != nil {
		return err
	}
	i := strings.LastIndexByte(s, ':')
	if i <= 0 || i == len(s)-1 {
		return fmt.Errorf("adb: %q is not host:port", s)
	}
	if _, err := strconv.Atoi(s[i+1:]); err != nil {
		return fmt.Errorf("adb: %q has no numeric port", s)
	}
	return nil
}

// Connect opens a device over Wi-Fi ADB, host:port.
func (m *Manager) Connect(ctx context.Context, hostport string) error {
	if err := checkHostPort(hostport); err != nil {
		return err
	}
	out, err := m.Client.global(ctx, "connect", hostport)
	if err != nil {
		return err
	}
	// adb exits 0 even when it cannot connect and says so instead.
	msg := strings.TrimSpace(string(out))
	if strings.Contains(msg, "cannot connect") || strings.Contains(msg, "failed to connect") || strings.Contains(msg, "unable to connect") {
		return fmt.Errorf("adb connect %s: %s", hostport, msg)
	}
	return nil
}

// Disconnect drops a Wi-Fi ADB device.
func (m *Manager) Disconnect(ctx context.Context, hostport string) error {
	if err := checkHostPort(hostport); err != nil {
		return err
	}
	_, err := m.Client.global(ctx, "disconnect", hostport)
	return err
}

// Reconnect asks adb to reset a device's connection. A network device is
// disconnected and connected again; a USB one has no per-serial command, so
// adb is asked to reset the offline devices (the help offers only
// "reconnect offline").
func (m *Manager) Reconnect(ctx context.Context, serial string) error {
	if err := checkSerial(serial); err != nil {
		return err
	}
	if strings.Contains(serial, ":") {
		if err := checkHostPort(serial); err != nil {
			return err
		}
		_, _ = m.Client.global(ctx, "disconnect", serial)
		return m.Connect(ctx, serial)
	}
	_, err := m.Client.global(ctx, "reconnect", "offline")
	return err
}

// Forward is one entry of `adb forward --list`.
type Forward struct {
	Serial string `json:"serial"`
	Local  string `json:"local"`
	Remote string `json:"remote"`
}

// forwardSpecPattern is what adb accepts as a forward endpoint. It keeps a
// caller-supplied name from becoming an adb option or shell word.
var forwardSpecPattern = regexp.MustCompile(`^(tcp|localabstract|localreserved|localfilesystem|dev|jdwp):[A-Za-z0-9_./-]+$`)

func checkForwardSpec(spec string) error {
	if !forwardSpecPattern.MatchString(spec) {
		return fmt.Errorf("adb: invalid forward endpoint %q", spec)
	}
	return nil
}

// Forwards lists the port forwards adb knows.
func (m *Manager) Forwards(ctx context.Context) ([]Forward, error) {
	out, err := m.Client.global(ctx, "forward", "--list")
	if err != nil {
		return nil, err
	}
	var forwards []Forward
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 {
			continue
		}
		forwards = append(forwards, Forward{Serial: fields[0], Local: fields[1], Remote: fields[2]})
	}
	return forwards, nil
}

// EnsureForward makes serial forward local to remote, once. It reports
// whether it had to create the forward; an existing identical one is left
// alone, and one with a different remote is replaced.
func (m *Manager) EnsureForward(ctx context.Context, serial, local, remote string) (bool, error) {
	if err := checkSerial(serial); err != nil {
		return false, err
	}
	if err := checkForwardSpec(local); err != nil {
		return false, err
	}
	if err := checkForwardSpec(remote); err != nil {
		return false, err
	}
	forwards, err := m.Forwards(ctx)
	if err != nil {
		return false, err
	}
	for _, f := range forwards {
		if f.Serial != serial || f.Local != local {
			continue
		}
		if f.Remote == remote {
			m.rememberForward(f)
			return false, nil
		}
		if _, err := m.Client.run(ctx, serial, "forward", "--remove", local); err != nil {
			return false, err
		}
	}
	if _, err := m.Client.run(ctx, serial, "forward", local, remote); err != nil {
		return false, err
	}
	m.rememberForward(Forward{Serial: serial, Local: local, Remote: remote})
	return true, nil
}

// RemoveForward drops one forward of a device.
func (m *Manager) RemoveForward(ctx context.Context, serial, local string) error {
	if err := checkSerial(serial); err != nil {
		return err
	}
	if err := checkForwardSpec(local); err != nil {
		return err
	}
	_, err := m.Client.run(ctx, serial, "forward", "--remove", local)
	m.mu.Lock()
	delete(m.forwards, serial+"\x00"+local)
	m.mu.Unlock()
	return err
}

func (m *Manager) rememberForward(f Forward) {
	m.mu.Lock()
	m.forwards[f.Serial+"\x00"+f.Local] = f
	m.mu.Unlock()
}

// KnownForwards lists the forwards the manager created or saw, also while
// their devices are away, so a watchdog can restore them after a reconnect.
func (m *Manager) KnownForwards() []Forward {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Forward, 0, len(m.forwards))
	for _, f := range m.forwards {
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Serial != out[j].Serial {
			return out[i].Serial < out[j].Serial
		}
		return out[i].Local < out[j].Local
	})
	return out
}

// WithDevice runs fn while holding the device's lock, so two commands that
// fight over one screen (uiautomator and input) run one at a time. It is not
// reentrant: fn must not call WithDevice for the same serial.
func (m *Manager) WithDevice(ctx context.Context, serial string, fn func(context.Context) error) error {
	if err := checkSerial(serial); err != nil {
		return err
	}
	lock := m.deviceLock(serial)
	lock.Lock()
	defer lock.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	return fn(ctx)
}

func (m *Manager) deviceLock(serial string) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	lock, ok := m.locks[serial]
	if !ok {
		lock = &sync.Mutex{}
		m.locks[serial] = lock
	}
	return lock
}

// Statuses lists the devices with their aliases and the watchdog's last
// attempts.
func (m *Manager) Statuses(ctx context.Context) ([]Status, error) {
	devices, err := m.Client.List(ctx)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Status, 0, len(devices))
	for _, d := range devices {
		s := Status{
			Serial: d.Serial, State: d.State, Usable: d.Usable(),
			Model: d.Model, USB: d.USB, Current: d.Serial == m.current,
		}
		for name, serial := range m.aliases {
			if serial == d.Serial && (s.Alias == "" || name < s.Alias) {
				s.Alias = name
			}
		}
		if old, ok := m.status[d.Serial]; ok {
			s.Attempts = old.Attempts
			s.LastError = old.LastError
			s.NextRetry = old.NextRetry
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Current != out[j].Current {
			return out[i].Current
		}
		return out[i].Serial < out[j].Serial
	})
	return out, nil
}

// record updates a device's status under the lock.
func (m *Manager) record(serial string, update func(*Status)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.status[serial]
	s.Serial = serial
	update(&s)
	m.status[serial] = s
}

// recordSerial updates the status of a serial or of the alias's device.
func (m *Manager) recordSerial(query string, update func(*Status)) {
	serial, err := m.Resolve(query)
	if err != nil {
		return
	}
	m.record(serial, update)
}

// Watch keeps the targets alive until ctx ends: it reconnects a missing or
// offline device with exponential backoff, reports unauthorized devices
// without touching them, and restores the forward once the device answers.
// Events are delivered on the returned channel, which closes with ctx. A
// caller that stops reading makes the watchdog drop events, not block.
func (m *Manager) Watch(ctx context.Context, interval time.Duration, targets ...Target) <-chan Event {
	if interval <= 0 {
		interval = time.Second
	}
	out := make(chan Event, 32)
	go func() {
		defer close(out)
		emit := func(e Event) bool {
			e.At = time.Now()
			select {
			case out <- e:
				return true
			case <-ctx.Done():
				return false
			default:
				return true // a slow reader loses events, never the watchdog
			}
		}
		attempts := make(map[string]int)
		retryAt := make(map[string]time.Time)
		last := make(map[string]string)
		forwarded := make(map[string]bool)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			m.watchOnce(ctx, targets, attempts, retryAt, last, forwarded, emit)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return out
}

func (m *Manager) watchOnce(ctx context.Context, targets []Target, attempts map[string]int, retryAt map[string]time.Time, last map[string]string, forwarded map[string]bool, emit func(Event) bool) {
	devices, err := m.Client.List(ctx)
	if err != nil {
		emit(Event{State: "error", Error: err.Error()})
		return
	}
	bySerial := make(map[string]Device, len(devices))
	for _, d := range devices {
		bySerial[d.Serial] = d
	}
	for _, target := range targets {
		serial, err := m.resolveAmong(target.Name, devices)
		if err != nil {
			emit(Event{Target: target.Name, State: "unknown", Error: err.Error()})
			continue
		}
		d, listed := bySerial[serial]
		state := "missing"
		if listed {
			state = d.State
		}
		m.record(serial, func(s *Status) {
			s.State = state
			s.Usable = state == "device"
			if listed {
				s.Model = d.Model
				s.USB = d.USB
			}
		})
		if state == "device" {
			attempts[serial] = 0
			retryAt[serial] = time.Time{}
			m.record(serial, func(s *Status) {
				s.Attempts = 0
				s.LastError = ""
				s.NextRetry = time.Time{}
			})
			if last[serial] != "device" {
				if !emit(Event{Target: target.Name, Serial: serial, State: "connected"}) {
					return
				}
				last[serial] = "device"
			}
			if target.Local != "" && target.Remote != "" {
				key := serial + "\x00" + target.Local
				if !forwarded[key] {
					created, err := m.EnsureForward(ctx, serial, target.Local, target.Remote)
					if err != nil {
						emit(Event{Target: target.Name, Serial: serial, State: "forward_failed", Error: err.Error()})
					} else {
						forwarded[key] = true
						if created {
							emit(Event{Target: target.Name, Serial: serial, State: "forwarded", Forwarded: true})
						}
					}
				}
			}
			continue
		}
		if state == "unauthorized" {
			if last[serial] != "unauthorized" {
				emit(Event{Target: target.Name, Serial: serial, State: "unauthorized", Error: ErrUnauthorized.Error()})
				last[serial] = "unauthorized"
			}
			continue
		}
		if last[serial] != "" && last[serial] != state {
			emit(Event{Target: target.Name, Serial: serial, State: state})
		}
		last[serial] = state
		if time.Now().Before(retryAt[serial]) {
			continue
		}
		attempts[serial]++
		var repairErr error
		if strings.Contains(serial, ":") {
			repairErr = m.Connect(ctx, serial)
		} else {
			repairErr = m.Reconnect(ctx, serial)
		}
		delay := m.Backoff.Delay(attempts[serial])
		retryAt[serial] = time.Now().Add(delay)
		event := Event{Target: target.Name, Serial: serial, State: "reconnect", Attempt: attempts[serial]}
		if repairErr != nil {
			event.State = "reconnect_failed"
			event.Error = repairErr.Error()
		}
		m.record(serial, func(s *Status) {
			s.Attempts = attempts[serial]
			s.LastError = event.Error
			s.NextRetry = retryAt[serial]
		})
		if !emit(event) {
			return
		}
	}
}

// LoadAliases reads names from a JSON file, {"tablet": "SER123"} or the
// object form [{"name": ..., "serial": ...}].
func (m *Manager) LoadAliases(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	names := make(map[string]string)
	if err := json.Unmarshal(data, &names); err != nil {
		var list []Alias
		if err2 := json.Unmarshal(data, &list); err2 != nil {
			return fmt.Errorf("adb: read aliases: %w", err)
		}
		for _, a := range list {
			names[a.Name] = a.Serial
		}
	}
	for name, serial := range names {
		if err := m.SetAlias(name, serial); err != nil {
			return fmt.Errorf("adb: read aliases: %w", err)
		}
	}
	return nil
}

// SaveAliases writes the names as a JSON object, readable only by the owner.
func (m *Manager) SaveAliases(path string) error {
	names := make(map[string]string)
	for _, a := range m.Aliases() {
		names[a.Name] = a.Serial
	}
	data, err := json.MarshalIndent(names, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".aliases-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
