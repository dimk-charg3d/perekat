package phone

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/core"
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
