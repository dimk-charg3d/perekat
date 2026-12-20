package ipc

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/adb"
	"github.com/charg3d/perekat/internal/agentpolicy"
	"github.com/charg3d/perekat/internal/core"
)

// fakeADB installs a shell script as adb and returns a client for it.
func fakeADB(t *testing.T, script string) *adb.Client {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "adb")
	body := "#!/bin/sh\nFAKE_DIR='" + dir + "'\n" + script
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return &adb.Client{Path: path, Timeout: 5 * time.Second}
}

func testPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 1, G: 2, B: 3, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestADBScreenRoute(t *testing.T) {
	shot := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(shot, testPNG(t, 40, 20), 0o644); err != nil {
		t.Fatal(err)
	}
	client := fakeADB(t, "cat '"+shot+"'\n")
	broker := agentpolicy.New(agentpolicy.Config{Profile: agentpolicy.ProfileWorkspace})
	srv := httptest.NewServer(Handler(newTestCore(t), WithAgent(broker), WithADB(client)))
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/screen?device=adb:abc&maxWidth=10&format=png")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "image/png" {
		t.Fatalf("content type = %q", ct)
	}
	data := mustRead(t, resp)
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width != 10 || cfg.Height != 5 {
		t.Fatalf("picture = %dx%d, %v", cfg.Width, cfg.Height, err)
	}
}

func TestADBScreenNeedsWorkspace(t *testing.T) {
	client := fakeADB(t, "exit 0\n")
	broker := agentpolicy.New(agentpolicy.Config{Profile: agentpolicy.ProfileReadOnly})
	srv := httptest.NewServer(Handler(newTestCore(t), WithAgent(broker), WithADB(client)))
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/screen?device=adb:abc")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}

// A 403 from the screen route carries the code the interface acts on: it
// says the workspace profile is missing, and after the switch the same call
// succeeds. This is the one-click path of the Agents page, end to end.
func TestADBScreenForbiddenCodeThenWorkspace(t *testing.T) {
	shot := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(shot, testPNG(t, 40, 20), 0o644); err != nil {
		t.Fatal(err)
	}
	client := fakeADB(t, "cat '"+shot+"'\n")
	broker := agentpolicy.New(agentpolicy.Config{Profile: agentpolicy.ProfileReadOnly})
	srv := httptest.NewServer(Handler(newTestCore(t), WithAgent(broker), WithADB(client)))
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/screen?device=adb:abc")
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusForbidden {
		resp.Body.Close()
		t.Fatalf("status = %d", resp.StatusCode)
	}
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		resp.Body.Close()
		t.Fatal(err)
	}
	resp.Body.Close()
	if env.Error.Code != "needs_workspace" || env.Error.Message == "" {
		t.Fatalf("error = %+v", env)
	}

	// The button: switch the profile to workspace, then repeat the request.
	put := doJSON(t, http.MethodPut, srv.URL+"/agent/policy", map[string]any{"policy": "workspace"})
	if put.StatusCode != http.StatusOK {
		body := mustRead(t, put)
		t.Fatalf("policy status = %d: %s", put.StatusCode, body)
	}
	put.Body.Close()

	again, err := http.Get(srv.URL + "/screen?device=adb:abc")
	if err != nil {
		t.Fatal(err)
	}
	defer again.Body.Close()
	if again.StatusCode != http.StatusOK {
		t.Fatalf("status after the switch = %d", again.StatusCode)
	}
	if ct := again.Header.Get("Content-Type"); ct != "image/png" {
		t.Fatalf("content type = %q", ct)
	}
}

func TestADBScreenWithoutADB(t *testing.T) {
	srv := httptest.NewServer(Handler(newTestCore(t)))
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/screen?device=adb:abc")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}

func TestADBUITreeRoute(t *testing.T) {
	client := fakeADB(t, `case "$*" in
  *uiautomator*) echo dumped ;;
  *"cat /sdcard/perekat-window-"*) echo '<hierarchy><node text="ok"/></hierarchy>' ;;
  *"rm -f"*) echo removed ;;
esac
`)
	broker := agentpolicy.New(agentpolicy.Config{Profile: agentpolicy.ProfileWorkspace})
	srv := httptest.NewServer(Handler(newTestCore(t), WithAgent(broker), WithADB(client)))
	defer srv.Close()

	var ans UITreeAnswer
	getJSON(t, srv.URL+"/device/ui_tree?device=adb:abc", &ans)
	var tree string
	if err := json.Unmarshal(ans.Tree, &tree); err != nil {
		t.Fatal(err)
	}
	if ans.Format != "xml" || !strings.Contains(tree, `<node text="ok"/>`) {
		t.Fatalf("answer = %+v (%s)", ans, tree)
	}
}

// The gesture route carries the frame binding through JSON into the input
// request, so a device can refuse a touch drawn on another screenshot.
func TestGestureCarriesFrameBinding(t *testing.T) {
	body, err := json.Marshal(DeviceGesture{Device: "tablet", Op: "tap", X: 1, Y: 2, FrameID: "f-1", Orientation: "portrait"})
	if err != nil {
		t.Fatal(err)
	}
	var g DeviceGesture
	if err := json.Unmarshal(body, &g); err != nil {
		t.Fatal(err)
	}
	req, err := g.inputRequest()
	if err != nil {
		t.Fatal(err)
	}
	if req.FrameID != "f-1" || req.Orientation != "portrait" || req.Op != core.InputTap {
		t.Fatalf("request = %+v", req)
	}
}

// The person approves a tap on an adb device through the broker.
func TestADBGestureApproved(t *testing.T) {
	client := fakeADB(t, `printf '%s\n' "$*" >> "$FAKE_DIR/args.log"
`)
	broker := agentpolicy.New(agentpolicy.Config{Profile: agentpolicy.ProfileInteractive, Timeout: 5 * time.Second})
	srv := httptest.NewServer(Handler(newTestCore(t), WithAgent(broker), WithADB(client)))
	defer srv.Close()

	go decideNext(t, broker, agentpolicy.AllowOnce)
	resp := postJSON(t, srv.URL+"/device/gesture", DeviceGesture{Device: "adb:abc", Op: "tap", X: 10, Y: 20}, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	args, err := os.ReadFile(filepath.Join(filepath.Dir(client.Path), "args.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(args), "shell input tap 10 20") {
		t.Fatalf("adb args = %q", args)
	}
}

// A gesture without an approval is denied and never reaches adb.
func TestADBGestureDenied(t *testing.T) {
	client := fakeADB(t, `printf '%s\n' "$*" >> "$FAKE_DIR/args.log"
`)
	broker := agentpolicy.New(agentpolicy.Config{Profile: agentpolicy.ProfileInteractive, Timeout: 30 * time.Millisecond})
	srv := httptest.NewServer(Handler(newTestCore(t), WithAgent(broker), WithADB(client)))
	defer srv.Close()

	resp := postJSON(t, srv.URL+"/device/gesture", DeviceGesture{Device: "adb:abc", Op: "tap", X: 1, Y: 1}, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(client.Path), "args.log")); err == nil {
		t.Fatal("a denied gesture reached adb")
	}
}

// A gesture on an adb device needs the interactive profile, not just a broker.
func TestADBGestureNeedsInteractive(t *testing.T) {
	client := fakeADB(t, "exit 0\n")
	broker := agentpolicy.New(agentpolicy.Config{Profile: agentpolicy.ProfileWorkspace, AllowedTools: []string{"device_gesture"}})
	srv := httptest.NewServer(Handler(newTestCore(t), WithAgent(broker), WithADB(client)))
	defer srv.Close()

	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	resp := postJSON(t, srv.URL+"/device/gesture", DeviceGesture{Device: "adb:abc", Op: "tap", X: 1, Y: 1}, &env)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if env.Error.Code != "needs_interactive" {
		t.Fatalf("error code = %q", env.Error.Code)
	}
}

func TestGestureAndTreeUnknownDevice(t *testing.T) {
	srv := httptest.NewServer(Handler(newTestCore(t)))
	defer srv.Close()
	if resp := postJSON(t, srv.URL+"/device/gesture", DeviceGesture{Device: "missing", Op: "tap"}, nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("gesture status = %d", resp.StatusCode)
	}
	if resp := postJSON(t, srv.URL+"/device/gesture", DeviceGesture{Device: "self", Op: "tap"}, nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("self gesture status = %d", resp.StatusCode)
	}
	if resp := postJSON(t, srv.URL+"/device/gesture", DeviceGesture{Device: "missing", Op: "fly"}, nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad op status = %d", resp.StatusCode)
	}
	resp, err := http.Get(srv.URL + "/device/ui_tree?device=missing")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("tree status = %d", resp.StatusCode)
	}
}

func TestComputeUnknownDevice(t *testing.T) {
	srv := httptest.NewServer(Handler(newTestCore(t)))
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/compute/recipes?device=missing")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	var env struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	json.NewDecoder(resp.Body).Decode(&env)
	if !strings.Contains(env.Error.Message, "no device named") {
		t.Fatalf("message = %q", env.Error.Message)
	}
}

// decideNext waits for the broker's next approval and answers it.
func decideNext(t *testing.T, b *agentpolicy.Broker, choice agentpolicy.Choice) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if list := b.Pending(); len(list) > 0 {
			if err := b.Decide(list[0].ID, choice); err != nil {
				t.Errorf("decide: %v", err)
			}
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Error("no approval was requested")
}

// An adb device is local: the broker's paired check must not treat its
// serial as an unknown Perekat device.
func TestADBGestureIsLocalForTheBroker(t *testing.T) {
	client := fakeADB(t, "exit 0\n")
	broker := agentpolicy.New(agentpolicy.Config{
		Profile: agentpolicy.ProfileInteractive,
		Timeout: 5 * time.Second,
		Paired:  func(id string) bool { return id == "" || id == "tablet" },
	})
	srv := httptest.NewServer(Handler(newTestCore(t), WithAgent(broker), WithADB(client)))
	defer srv.Close()

	go decideNext(t, broker, agentpolicy.AllowOnce)
	resp := postJSON(t, srv.URL+"/device/gesture", DeviceGesture{Device: "adb:abc", Op: "back"}, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}

func TestADBDevicesRoute(t *testing.T) {
	client := fakeADB(t, `cat <<'ADBEOF'
List of devices attached
R58M123	device product:beyond1 model:SM_G973F transport_id:1
192.168.1.5:5555	device model:Pixel transport_id:2
ADBEOF
`)
	srv := httptest.NewServer(Handler(newTestCore(t), WithADB(client)))
	defer srv.Close()

	var list []adb.Device
	getJSON(t, srv.URL+"/adb/devices", &list)
	if len(list) != 2 || list[0].Serial != "R58M123" || !list[0].USB || list[1].USB {
		t.Fatalf("devices = %+v", list)
	}
}
