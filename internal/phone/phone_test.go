package phone

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/core"
	"github.com/charg3d/perekat/internal/discovery"
	"github.com/charg3d/perekat/internal/feature"
	"github.com/charg3d/perekat/internal/phonehost"
)

// post sends a request to the bridge and returns the recorder.
func post(t *testing.T, handler http.Handler, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
	return rec
}

func TestBridgeScreen(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	type result struct {
		data []byte
		err  error
	}
	got := make(chan result, 1)
	go func() {
		data, err := phonehost.Screen(ctx)
		got <- result{data, err}
	}()
	if e, ok := phonehost.Next(ctx); !ok || e.Type != "screen" {
		t.Fatalf("request event = %+v, %v", e, ok)
	}
	post(t, bridgeRoutes(), "/host/screen", "image bytes")
	r := <-got
	if r.err != nil || string(r.data) != "image bytes" {
		t.Fatalf("Screen() = %q, %v", r.data, r.err)
	}
}

func TestBridgeScreenError(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got := make(chan error, 1)
	go func() {
		_, err := phonehost.Screen(ctx)
		got <- err
	}()
	phonehost.Next(ctx)
	post(t, bridgeRoutes(), "/host/screen?error=no%20consent", "")
	if err := <-got; err == nil || err.Error() != "no consent" {
		t.Fatalf("Screen() error = %v", err)
	}
}

// failingReader stands for a body that ends in an error, as a dropped
// connection does.
type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("connection reset") }

func TestBridgeScreenReadError(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got := make(chan error, 1)
	go func() {
		_, err := phonehost.Screen(ctx)
		got <- err
	}()
	phonehost.Next(ctx)
	rec := httptest.NewRecorder()
	bridgeRoutes().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/host/screen", failingReader{}))
	if err := <-got; err == nil || !strings.Contains(err.Error(), "connection reset") {
		t.Fatalf("Screen() error = %v", err)
	}
}

func TestBridgeRejectsWrongMethod(t *testing.T) {
	rec := httptest.NewRecorder()
	bridgeRoutes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/host/screen", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", rec.Code)
	}
}

func TestBridgeAccessibilityIgnoresBadJSON(t *testing.T) {
	phonehost.SetAccessibility(true)
	t.Cleanup(func() { phonehost.SetAccessibility(false) })
	post(t, bridgeRoutes(), "/host/accessibility", "not json")
	if !phonehost.Accessibility() {
		t.Fatal("a malformed report changed the state")
	}
}

// Addresses the application reports are parsed leniently: a bad entry is
// dropped, never a reason to fail.
func TestSetNetworks(t *testing.T) {
	t.Cleanup(func() { discovery.SetLocalNets(nil) })
	SetNetworks([]string{"192.168.1.10/24", "garbage", "10.0.0.5/32", "", "::1/128"})
	ips := discovery.LocalIPs()
	want := map[string]bool{"192.168.1.10": false, "10.0.0.5": false}
	for _, ip := range ips {
		if _, ok := want[ip.String()]; ok {
			want[ip.String()] = true
		}
	}
	for ip, seen := range want {
		if !seen {
			t.Fatalf("%s is missing from %v", ip, ips)
		}
	}
	if len(ips) != 2 {
		t.Fatalf("addresses = %v", ips)
	}
}

func TestBridgeUITree(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got := make(chan []byte, 1)
	go func() {
		data, _ := phonehost.UITree(ctx)
		got <- data
	}()
	if e, ok := phonehost.Next(ctx); !ok || e.Type != "ui" {
		t.Fatalf("request event = %+v, %v", e, ok)
	}
	post(t, bridgeRoutes(), "/host/ui", `{"text":"hello"}`)
	if data := <-got; string(data) != `{"text":"hello"}` {
		t.Fatalf("UITree() = %q", data)
	}
}

func TestBridgeAccessibility(t *testing.T) {
	phonehost.SetAccessibility(false)
	post(t, bridgeRoutes(), "/host/accessibility", `{"active":true}`)
	if !phonehost.Accessibility() {
		t.Fatal("accessibility was not turned on")
	}
	post(t, bridgeRoutes(), "/host/accessibility", `{"active":false}`)
	if phonehost.Accessibility() {
		t.Fatal("accessibility was not turned off")
	}
}

// The application reports the display size so pixel touches can be placed on
// the screen; a malformed report changes nothing.
func TestBridgeDisplay(t *testing.T) {
	phonehost.SetDisplaySize(0, 0)
	t.Cleanup(func() { phonehost.SetDisplaySize(0, 0) })
	post(t, bridgeRoutes(), "/host/display", `{"width":1080,"height":2400}`)
	if width, height, ok := phonehost.DisplaySize(); !ok || width != 1080 || height != 2400 {
		t.Fatalf("DisplaySize() = %d, %d, %v", width, height, ok)
	}
	post(t, bridgeRoutes(), "/host/display", "not json")
	if width, height, _ := phonehost.DisplaySize(); width != 1080 || height != 2400 {
		t.Fatalf("a malformed report changed the size to %d, %d", width, height)
	}
}

func TestStateOf(t *testing.T) {
	caps := []feature.Capability{
		{Name: "clipboard", Version: feature.Version{Major: 1}},
		{Name: "screen", Version: feature.Version{Major: 2}},
	}
	devices := []core.DeviceInfo{
		{ID: "d1", Name: "tablet", Health: &core.LinkHealth{Transport: "relay", RTTMs: 12}},
	}
	data, err := json.Marshal(stateOf(caps, core.Limits{MaxPacket: 1024}, devices, true))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Caps    map[string]int `json:"caps"`
		Limits  core.Limits    `json:"limits"`
		Devices []struct {
			Name   string `json:"name"`
			Health struct {
				Transport string `json:"transport"`
				RTTMs     int64  `json:"rttMs"`
			} `json:"health"`
		} `json:"devices"`
		Accessibility bool `json:"accessibility"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.Caps["clipboard"] != 1 || got.Caps["screen"] != 2 {
		t.Fatalf("caps = %v", got.Caps)
	}
	if got.Limits.MaxPacket != 1024 {
		t.Fatalf("limits = %+v", got.Limits)
	}
	if len(got.Devices) != 1 || got.Devices[0].Name != "tablet" ||
		got.Devices[0].Health.Transport != "relay" || got.Devices[0].Health.RTTMs != 12 {
		t.Fatalf("devices = %+v", got.Devices)
	}
	if !got.Accessibility {
		t.Fatal("accessibility = false")
	}
}

func TestStateOfEmptyDevicesIsList(t *testing.T) {
	data, err := json.Marshal(stateOf(nil, core.Limits{}, nil, false))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"devices":[]`) {
		t.Fatalf("devices is not a list: %s", data)
	}
	if !strings.Contains(string(data), `"caps":{}`) {
		t.Fatalf("caps is not an object: %s", data)
	}
}

// drainClipboard empties what other tests left in the clipboard channel.
func drainClipboard() {
	for {
		select {
		case <-phonehost.Clipboard():
		default:
			return
		}
	}
}

func TestBridgeClipboardKeepsUnicode(t *testing.T) {
	drainClipboard()
	post(t, hostRoutes(&core.Core{}), "/host/clipboard", `"привет, мир 👋"`)
	select {
	case text := <-phonehost.Clipboard():
		if text != "привет, мир 👋" {
			t.Fatalf("clipboard = %q", text)
		}
	case <-time.After(time.Second):
		t.Fatal("the clipboard text was not delivered")
	}
}

func TestCleanClipboard(t *testing.T) {
	if got, err := cleanClipboard("a\x00b"); err != nil || got != "ab" {
		t.Fatalf("cleanClipboard dropped NUL: %q, %v", got, err)
	}
	if got, err := cleanClipboard("привет"); err != nil || got != "привет" {
		t.Fatalf("cleanClipboard changed Cyrillic: %q, %v", got, err)
	}
	for _, bad := range []string{"", string([]byte{0xff, 0xfe}), strings.Repeat("a", maxClipboardBytes+1)} {
		if _, err := cleanClipboard(bad); err == nil {
			t.Fatalf("cleanClipboard accepted %d bytes", len(bad))
		}
	}
}

// A zero or absurd display size would break every pixel gesture, so the last
// good one is kept.
func TestBridgeDisplayRejectsBadSize(t *testing.T) {
	phonehost.SetDisplaySize(100, 200)
	t.Cleanup(func() { phonehost.SetDisplaySize(0, 0) })
	for _, body := range []string{`{"width":0,"height":200}`, `{"width":100,"height":-1}`, `{"width":999999,"height":200}`} {
		post(t, bridgeRoutes(), "/host/display", body)
		if width, height, _ := phonehost.DisplaySize(); width != 100 || height != 200 {
			t.Fatalf("%s changed the size to %d, %d", body, width, height)
		}
	}
}
