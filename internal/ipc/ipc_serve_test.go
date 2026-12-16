package ipc

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/charg3d/perekat/internal/agentpolicy"
	"github.com/charg3d/perekat/internal/compute"
	"github.com/charg3d/perekat/internal/protocol"
)

func TestServeHTTPToken(t *testing.T) {
	c := newTestCore(t)
	const token = "secret-token"
	assets := fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte("<html>ui</html>")},
	}
	host := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "host")
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- ServeHTTP(ctx, ln, c, token, assets, host) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("ServeHTTP: %v", err)
		}
	})
	base := "http://" + ln.Addr().String()

	file := filepath.Join(t.TempDir(), "data.txt")
	if err := os.WriteFile(file, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}

	do := func(method, path, tokenHeader string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(method, base+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if tokenHeader != "" {
			req.Header.Set("X-Perekat-Token", tokenHeader)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	t.Run("no token", func(t *testing.T) {
		wantStatus(t, do(http.MethodGet, "/api/self", ""), http.StatusForbidden)
	})
	t.Run("wrong token", func(t *testing.T) {
		wantStatus(t, do(http.MethodGet, "/api/self", "nope"), http.StatusForbidden)
	})
	t.Run("header token", func(t *testing.T) {
		resp := do(http.MethodGet, "/api/self", token)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d", resp.StatusCode)
		}
		var self protocol.Identity
		if err := json.NewDecoder(resp.Body).Decode(&self); err != nil {
			t.Fatal(err)
		}
		if self.DeviceName != "test" {
			t.Fatalf("self = %+v", self)
		}
	})
	t.Run("query token only for files", func(t *testing.T) {
		wantStatus(t, do(http.MethodGet, "/api/self?token="+token, ""), http.StatusForbidden)
	})
	t.Run("query token for qr", func(t *testing.T) {
		resp := do(http.MethodGet, "/api/qr?text=hi&token="+token, "")
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d", resp.StatusCode)
		}
		body, _ := io.ReadAll(resp.Body)
		if !bytes.HasPrefix(body, []byte("\x89PNG")) {
			t.Fatal("not a PNG")
		}
	})
	t.Run("query token for raw file", func(t *testing.T) {
		resp := do(http.MethodGet, "/api/fs/raw?device=self&path="+file+"&token="+token, "")
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK || string(body) != "payload" {
			t.Fatalf("status = %d body = %q", resp.StatusCode, body)
		}
	})
	t.Run("raw file needs a token too", func(t *testing.T) {
		wantStatus(t, do(http.MethodGet, "/api/fs/raw?device=self&path="+file, ""), http.StatusForbidden)
	})
	t.Run("upload needs the header", func(t *testing.T) {
		wantStatus(t, do(http.MethodPost, "/api/upload?token="+token, ""), http.StatusForbidden)
	})
	t.Run("host handler", func(t *testing.T) {
		resp := do(http.MethodGet, "/api/host/anything", token)
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK || string(body) != "host" {
			t.Fatalf("status = %d body = %q", resp.StatusCode, body)
		}
	})
	t.Run("interface files need no token", func(t *testing.T) {
		resp, err := http.Get(base + "/")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "ui") {
			t.Fatalf("status = %d body = %q", resp.StatusCode, body)
		}
	})
}

func TestClientOverUnixSocket(t *testing.T) {
	c := newTestCore(t)
	runtimeDir := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", runtimeDir)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, c) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})

	socket := filepath.Join(runtimeDir, "perekat.sock")
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(socket); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("socket was not created")
		}
		time.Sleep(10 * time.Millisecond)
	}

	cl, err := NewClient()
	if err != nil {
		t.Fatal(err)
	}

	self, err := cl.Self()
	if err != nil || self.DeviceName != "test" {
		t.Fatalf("Self() = %+v, %v", self, err)
	}
	if devices, err := cl.Devices(); err != nil || len(devices) != 0 {
		t.Fatalf("Devices() = %v, %v", devices, err)
	}
	if settings, err := cl.Settings(); err != nil || settings.Name != "test" {
		t.Fatalf("Settings() = %+v, %v", settings, err)
	}
	if ui, err := cl.UIState(); err != nil || ui != "{}" {
		t.Fatalf("UIState() = %q, %v", ui, err)
	}
	if err := cl.SaveUIState(`{"tab":"files"}`); err != nil {
		t.Fatalf("SaveUIState: %v", err)
	}
	if ui, err := cl.UIState(); err != nil || ui != `{"tab":"files"}` {
		t.Fatalf("UIState() after save = %q, %v", ui, err)
	}
	if qr, err := cl.QR("hello"); err != nil || !bytes.HasPrefix(qr, []byte("\x89PNG")) {
		t.Fatalf("QR() = %d bytes, %v", len(qr), err)
	}
	if commands, err := cl.Commands(); err != nil || len(commands) != 0 {
		t.Fatalf("Commands() = %v, %v", commands, err)
	}
	if err := cl.SaveCommands(map[string]string{"hi": "echo hi"}); err != nil {
		t.Fatalf("SaveCommands: %v", err)
	}
	if commands, err := cl.Commands(); err != nil || commands["hi"] != "echo hi" {
		t.Fatalf("Commands() after save = %v, %v", commands, err)
	}
	// A call that the daemon rejects comes back as its error message.
	if err := cl.Ping("missing-device"); err == nil {
		t.Fatal("Ping of a missing device succeeded")
	}
	if clips, err := cl.Clips(); err != nil || len(clips) != 0 {
		t.Fatalf("Clips() = %v, %v", clips, err)
	}
	if notes, err := cl.Notifications(); err != nil || len(notes) != 0 {
		t.Fatalf("Notifications() = %v, %v", notes, err)
	}
	if transfers, err := cl.Transfers(); err != nil || len(transfers) != 0 {
		t.Fatalf("Transfers() = %v, %v", transfers, err)
	}
	if path, err := cl.CommandsPath(); err != nil || path == "" {
		t.Fatalf("CommandsPath() = %q, %v", path, err)
	}
	if _, err := cl.RelayStatus(); err != nil {
		t.Fatalf("RelayStatus: %v", err)
	}
	if err := cl.Refresh(); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if err := cl.RemoteOff(); err != nil {
		t.Fatalf("RemoteOff: %v", err)
	}
	settings, err := cl.Settings()
	if err != nil {
		t.Fatal(err)
	}
	settings.Language = "en"
	if err := cl.SaveSettings(settings); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}
	if got, err := cl.Settings(); err != nil || got.Language != "en" {
		t.Fatalf("Settings() after save = %+v, %v", got, err)
	}

	t.Run("Files proxies file content", func(t *testing.T) {
		dir := t.TempDir()
		file := filepath.Join(dir, "f.txt")
		if err := os.WriteFile(file, []byte("0123456789"), 0o600); err != nil {
			t.Fatal(err)
		}
		h := cl.Files()

		req := httptest.NewRequest(http.MethodGet, "/api/fs/raw?device=self&path="+file, nil)
		req.Header.Set("Range", "bytes=3-6")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusPartialContent {
			t.Fatalf("status = %d, want 206", rec.Code)
		}
		if got := rec.Body.String(); got != "3456" {
			t.Fatalf("body = %q, want 3456", got)
		}

		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/self", nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("non-file path status = %d, want 404", rec.Code)
		}
	})
}

// TestServeHTTPUsesDaemonOptions guards the seam between the socket API and the
// HTTP interfaces: both must serve the same broker and compute manager.
func TestServeHTTPUsesDaemonOptions(t *testing.T) {
	c := newTestCore(t)
	root := t.TempDir()
	b := agentpolicy.New(agentpolicy.Config{Profile: agentpolicy.ProfileWorkspace, Roots: []string{root}})

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "recipes.json"), []byte(`{"echo":{"argv":["sh","-c","printf hi"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cat, err := compute.LoadCatalog(filepath.Join(dir, "recipes.json"), dir, false)
	if err != nil {
		t.Fatal(err)
	}
	m, err := compute.NewManager(cat, &compute.Runner{}, filepath.Join(dir, "logs"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- ServeHTTP(ctx, ln, c, "tok", fstest.MapFS{}, nil, WithAgent(b), WithCompute(m))
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("ServeHTTP: %v", err)
		}
	})
	base := "http://" + ln.Addr().String()

	call := func(path string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, base+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Perekat-Token", "tok")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	resp := call("/api/agent/policy")
	defer resp.Body.Close()
	var policy struct {
		Profile string   `json:"profile"`
		Roots   []string `json:"roots"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&policy); err != nil {
		t.Fatal(err)
	}
	if policy.Profile != "workspace" || len(policy.Roots) != 1 || policy.Roots[0] != root {
		t.Fatalf("policy over HTTP = %+v, want the daemon's broker", policy)
	}

	resp = call("/api/compute/recipes")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("compute over HTTP = %d, want 200", resp.StatusCode)
	}
}

// TestServeHTTPEventTokenInQuery covers the EventSource client, which cannot
// set an Authorization header and therefore carries the token in the address.
func TestServeHTTPEventTokenInQuery(t *testing.T) {
	c := newTestCore(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- ServeHTTP(ctx, ln, c, "tok", fstest.MapFS{}, nil) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("ServeHTTP: %v", err)
		}
	})

	resp, err := http.Get("http://" + ln.Addr().String() + "/api/events?token=tok")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("events = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("content type = %q", ct)
	}
}
