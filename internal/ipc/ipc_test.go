package ipc

import (
	"bytes"
	"encoding/json"
	"flag"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/charg3d/perekat/internal/core"
	"github.com/charg3d/perekat/internal/identity"
	"github.com/charg3d/perekat/internal/link"
	"github.com/charg3d/perekat/internal/protocol"
	"github.com/charg3d/perekat/internal/trust"
	"github.com/charg3d/perekat/internal/version"
)

// newTestCore builds a real Core with a throwaway identity, trust store and
// data directory, so the API can be exercised without a daemon or a network.
func newTestCore(t *testing.T) *core.Core {
	t.Helper()
	// Keep desktop side effects (autostart files) out of the real config.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	const deviceID = "test_device_0123456789abcdef01234567"
	cert, err := identity.LoadOrCreateCert(t.TempDir(), deviceID)
	if err != nil {
		t.Fatalf("certificate: %v", err)
	}
	store, err := trust.Open(filepath.Join(t.TempDir(), "paired.json"))
	if err != nil {
		t.Fatalf("trust store: %v", err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	c, err := core.New(log, link.Config{
		Self: protocol.Identity{
			DeviceID:             deviceID,
			DeviceName:           "test",
			DeviceType:           "desktop",
			ProtocolVersion:      8,
			IncomingCapabilities: protocol.Capabilities,
			OutgoingCapabilities: protocol.Capabilities,
		},
		Cert: cert,
	}, store, t.TempDir())
	if err != nil {
		t.Fatalf("core: %v", err)
	}
	t.Cleanup(c.Close)
	return c
}

func getJSON(t *testing.T, url string, out any) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("GET %s: status %d: %s", url, resp.StatusCode, body)
	}
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatalf("GET %s: decode: %v", url, err)
		}
	}
}

func doJSON(t *testing.T, method, url string, in any) *http.Response {
	t.Helper()
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	return resp
}

func wantStatus(t *testing.T, resp *http.Response, want int) {
	t.Helper()
	defer resp.Body.Close()
	if resp.StatusCode != want {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, want %d: %s", resp.StatusCode, want, body)
	}
}

func TestRoutesUnique(t *testing.T) {
	c := newTestCore(t)
	seen := make(map[string]bool)
	for _, r := range routes(c) {
		key := r.Method + " " + r.Pattern
		if seen[key] {
			t.Errorf("duplicate route %s", key)
		}
		seen[key] = true
		if r.Handler == nil {
			t.Errorf("route %s has no handler", key)
		}
	}
}

var updateGolden = flag.Bool("update", false, "update golden files")

// TestRouteSnapshot freezes the daemon's route table. Any added, removed or
// renamed route must be an explicit, reviewed change: run with -update and
// commit the diff of testdata/routes.golden.
func TestRouteSnapshot(t *testing.T) {
	c := newTestCore(t)
	var lines []string
	for _, r := range routes(c) {
		lines = append(lines, r.Method+" "+r.Pattern)
	}
	sort.Strings(lines)
	got := strings.Join(lines, "\n") + "\n"

	path := filepath.Join("testdata", "routes.golden")
	if *updateGolden {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden file (run with -update to create it): %v", err)
	}
	if got != string(want) {
		t.Errorf("route table changed; if intended, run `go test ./internal/ipc -run TestRouteSnapshot -update` and review the diff\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func TestSocketPath(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", dir)
	path, err := SocketPath()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "perekat.sock"); path != want {
		t.Fatalf("SocketPath() = %q, want %q", path, want)
	}

	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", dir)
	path, err = SocketPath()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "perekat", "perekat.sock"); path != want {
		t.Fatalf("SocketPath() without runtime dir = %q, want %q", path, want)
	}
}

func TestHandlerBasics(t *testing.T) {
	c := newTestCore(t)
	srv := httptest.NewServer(Handler(c))
	defer srv.Close()
	base := srv.URL

	t.Run("self", func(t *testing.T) {
		var self protocol.Identity
		getJSON(t, base+"/self", &self)
		if self.DeviceID != "test_device_0123456789abcdef01234567" || self.DeviceName != "test" {
			t.Fatalf("self = %+v", self)
		}
	})

	t.Run("devices is an empty array", func(t *testing.T) {
		resp, err := http.Get(base + "/devices")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if got := strings.TrimSpace(string(body)); got != "[]" {
			t.Fatalf("/devices = %q, want []", got)
		}
	})

	t.Run("version", func(t *testing.T) {
		var v string
		getJSON(t, base+"/version", &v)
		if v != version.Version {
			t.Fatalf("version = %q, want %q", v, version.Version)
		}
	})

	t.Run("qr is a png", func(t *testing.T) {
		resp, err := http.Get(base + "/qr?text=hello")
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
		body, _ := io.ReadAll(resp.Body)
		if !bytes.HasPrefix(body, []byte("\x89PNG\r\n\x1a\n")) {
			t.Fatalf("body does not start with the PNG signature: % x", body[:8])
		}
	})

	t.Run("pair unknown device", func(t *testing.T) {
		wantStatus(t, doJSON(t, http.MethodPost, base+"/pair?device=missing", nil), http.StatusBadRequest)
	})

	t.Run("remote unknown device", func(t *testing.T) {
		wantStatus(t, doJSON(t, http.MethodPost, base+"/remote?device=missing", nil), http.StatusBadRequest)
	})

	t.Run("refresh", func(t *testing.T) {
		wantStatus(t, doJSON(t, http.MethodPost, base+"/refresh", nil), http.StatusOK)
	})
}

func TestHandlerSettings(t *testing.T) {
	c := newTestCore(t)
	srv := httptest.NewServer(Handler(c))
	defer srv.Close()

	var s core.Settings
	getJSON(t, srv.URL+"/settings", &s)
	if s.Name != "test" {
		t.Fatalf("name = %q", s.Name)
	}
	if s.Language != "ru" {
		t.Fatalf("default language = %q, want ru", s.Language)
	}

	s.Language = "en"
	s.Clipboard = false
	s.DownloadDir = t.TempDir()
	wantStatus(t, doJSON(t, http.MethodPut, srv.URL+"/settings", s), http.StatusOK)

	var got core.Settings
	getJSON(t, srv.URL+"/settings", &got)
	if got.Language != "en" || got.Clipboard {
		t.Fatalf("settings after save = %+v", got)
	}

	// A download folder that does not exist is refused.
	bad := got
	bad.DownloadDir = filepath.Join(t.TempDir(), "missing")
	wantStatus(t, doJSON(t, http.MethodPut, srv.URL+"/settings", bad), http.StatusBadRequest)
}

func TestHandlerCommands(t *testing.T) {
	c := newTestCore(t)
	srv := httptest.NewServer(Handler(c))
	defer srv.Close()

	var cmds map[string]string
	getJSON(t, srv.URL+"/commands", &cmds)
	if len(cmds) != 0 {
		t.Fatalf("initial commands = %v", cmds)
	}

	want := map[string]string{"hello": "echo hello"}
	wantStatus(t, doJSON(t, http.MethodPut, srv.URL+"/commands", want), http.StatusOK)

	var got map[string]string
	getJSON(t, srv.URL+"/commands", &got)
	if got["hello"] != "echo hello" {
		t.Fatalf("commands = %v", got)
	}

	// An entry without a command line is refused.
	wantStatus(t, doJSON(t, http.MethodPut, srv.URL+"/commands", map[string]string{"bad": "  "}), http.StatusBadRequest)
}

func TestHandlerUIState(t *testing.T) {
	c := newTestCore(t)
	srv := httptest.NewServer(Handler(c))
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/ui")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "{}" {
		t.Fatalf("default ui state = %q, want {}", body)
	}

	state := `{"tab":"files","recent":["a"]}`
	wantStatus(t, doJSON(t, http.MethodPut, srv.URL+"/ui", json.RawMessage(state)), http.StatusOK)

	resp, err = http.Get(srv.URL + "/ui")
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != state {
		t.Fatalf("ui state = %q, want %q", body, state)
	}
}

func TestHandlerFiles(t *testing.T) {
	c := newTestCore(t)
	srv := httptest.NewServer(Handler(c))
	defer srv.Close()

	dir := t.TempDir()
	content := "0123456789abcdef"
	file := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("list", func(t *testing.T) {
		resp := doJSON(t, http.MethodPost, srv.URL+"/fs?device="+core.SelfDevice,
			core.FSRequest{Op: "list", Path: dir})
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("status = %d: %s", resp.StatusCode, body)
		}
		var res core.FSResult
		if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
			t.Fatal(err)
		}
		if len(res.Entries) != 1 || res.Entries[0].Name != "note.txt" {
			t.Fatalf("entries = %+v", res.Entries)
		}
	})

	t.Run("bad request body", func(t *testing.T) {
		resp, err := http.Post(srv.URL+"/fs?device=self", "application/json", strings.NewReader("{"))
		if err != nil {
			t.Fatal(err)
		}
		wantStatus(t, resp, http.StatusBadRequest)
	})

	t.Run("raw full file", func(t *testing.T) {
		resp, err := http.Get(srv.URL + "/fs/raw?device=self&path=" + file)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK || string(body) != content {
			t.Fatalf("status = %d body = %q", resp.StatusCode, body)
		}
	})

	t.Run("raw range", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/fs/raw?device=self&path="+file, nil)
		req.Header.Set("Range", "bytes=2-5")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusPartialContent {
			t.Fatalf("status = %d, want 206", resp.StatusCode)
		}
		if string(body) != content[2:6] {
			t.Fatalf("range body = %q, want %q", body, content[2:6])
		}
	})

	t.Run("raw missing file", func(t *testing.T) {
		resp, err := http.Get(srv.URL + "/fs/raw?device=self&path=" + filepath.Join(dir, "nope"))
		if err != nil {
			t.Fatal(err)
		}
		wantStatus(t, resp, http.StatusNotFound)
	})

	t.Run("thumb missing file", func(t *testing.T) {
		resp, err := http.Get(srv.URL + "/fs/thumb?device=self&path=" + filepath.Join(dir, "nope") + "&size=64")
		if err != nil {
			t.Fatal(err)
		}
		wantStatus(t, resp, http.StatusNotFound)
	})

	t.Run("paste without paths", func(t *testing.T) {
		wantStatus(t, doJSON(t, http.MethodPost, srv.URL+"/fs/paste", Paste{Src: "self", Dst: "self"}), http.StatusBadRequest)
	})

	t.Run("upload", func(t *testing.T) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		part, err := mw.CreateFormFile("file", "up.txt")
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(part, "uploaded")
		mw.Close()

		resp, err := http.Post(srv.URL+"/fs/upload?device=self&dir="+dir, mw.FormDataContentType(), &buf)
		if err != nil {
			t.Fatal(err)
		}
		wantStatus(t, resp, http.StatusOK)

		got, err := os.ReadFile(filepath.Join(dir, "up.txt"))
		if err != nil {
			t.Fatalf("uploaded file: %v", err)
		}
		if string(got) != "uploaded" {
			t.Fatalf("uploaded content = %q", got)
		}
	})
}
