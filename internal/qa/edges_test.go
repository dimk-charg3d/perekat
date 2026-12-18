package qa

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/charg3d/perekat/internal/deploy"
	"github.com/charg3d/perekat/internal/mcp"
	"github.com/charg3d/perekat/internal/settings"
	"github.com/charg3d/perekat/internal/trust"
	"github.com/charg3d/perekat/internal/vfs"
)

// TestParseTargetEdges checks the SSH target parser: the old one cut at the
// first colon, so every IPv6 address became a host plus a nonsense port.
func TestParseTargetEdges(t *testing.T) {
	ok := []struct {
		in   string
		host string
		port int
		user string
	}{
		{"example.org", "example.org", 22, "root"},
		{"user@example.org:2222", "example.org", 2222, "user"},
		{"[::1]:22", "::1", 22, "root"},
		{"::1", "::1", 22, "root"},
		{"[2001:db8::1]", "2001:db8::1", 22, "root"},
	}
	for _, tc := range ok {
		got, err := deploy.ParseTarget(tc.in)
		if err != nil {
			t.Errorf("ParseTarget(%q): %v", tc.in, err)
			continue
		}
		if got.Host != tc.host || got.Port != tc.port || got.User != tc.user {
			t.Errorf("ParseTarget(%q) = %+v", tc.in, got)
		}
	}
	for _, bad := range []string{"", "@host", "a@b@c", ":22", "[::1", "[::1]x", "host:abc", "host:0", "host:70000", "a:b:c"} {
		if got, err := deploy.ParseTarget(bad); err == nil {
			t.Errorf("ParseTarget(%q) = %+v, want an error", bad, got)
		}
	}
}

// TestTrustRefusesCertificateSwap checks that a paired id cannot silently
// change its certificate: that would hand the device to whoever holds the new
// key.
func TestTrustRefusesCertificateSwap(t *testing.T) {
	s, err := trust.Open(filepath.Join(t.TempDir(), "paired.json"))
	if err != nil {
		t.Fatal(err)
	}
	first := trust.Entry{ID: "d1", Name: "Laptop", Cert: []byte("cert-a")}
	if err := s.Add(first); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(first); err != nil {
		t.Fatalf("the same certificate again: %v", err)
	}
	if err := s.Add(trust.Entry{ID: "d1", Cert: []byte("cert-b")}); !errors.Is(err, trust.ErrCertMismatch) {
		t.Fatalf("a swapped certificate: %v", err)
	}
	if got, _ := s.Get("d1"); string(got.Cert) != "cert-a" {
		t.Fatalf("the stored certificate changed: %q", got.Cert)
	}
}

// TestSettingsMigratesFlatFile checks that an old flat settings file is kept
// as a backup and its keys move into the "core" namespace.
func TestSettingsMigratesFlatFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(path, []byte(`{"theme":"dark","speed":2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := settings.Open(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "settings.v1.json")); err != nil {
		t.Fatalf("the old file was not kept: %v", err)
	}
	// The migrated file is the new format, with the old keys under "core".
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Version int                       `json:"version"`
		Modules map[string]map[string]any `json:"modules"`
	}
	if err := json.Unmarshal(data, &doc); err != nil || doc.Version != settings.Version {
		t.Fatalf("file = %s (%v)", data, err)
	}
	if doc.Modules["core"]["theme"] != "dark" {
		t.Fatalf("core module settings = %+v", doc.Modules["core"])
	}
}

// TestSettingsRefusesUnknownKeys checks the schema: only registered keys may
// be read or written, and a second registration of a namespace fails.
func TestSettingsRefusesUnknownKeys(t *testing.T) {
	s, err := settings.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Register("demo", map[string]any{"on": false}); err != nil {
		t.Fatal(err)
	}
	if err := s.Register("demo", map[string]any{"on": true}); err == nil {
		t.Fatal("a namespace was registered twice")
	}
	var on bool
	if ok, err := s.Get("demo", "on", &on); !ok || err != nil || on {
		t.Fatalf("default = %v %v %v", ok, err, on)
	}
	if err := s.Set("demo", "missing", true); err == nil {
		t.Fatal("an unregistered key was stored")
	}
	if err := s.Set("demo", "on", true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get("demo", "on", &on); err != nil || !on {
		t.Fatalf("stored value = %v %v", on, err)
	}
	if _, err := s.Get("nope", "on", &on); err == nil {
		t.Fatal("an unregistered namespace was read")
	}
}

// TestUnzipRefusesEscape checks the zip-slip guard: an entry named ../ cannot
// write outside the folder the archive is unpacked into.
func TestUnzipRefusesEscape(t *testing.T) {
	dir := t.TempDir()
	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	w, err := zw.Create("../escaped.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "evil.zip")
	if err := os.WriteFile(path, archive.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	svc := &vfs.Service{}
	if _, err := svc.Unzip(context.Background(), path, dir); err == nil {
		t.Fatal("an archive with ../ was unpacked")
	}
	if _, err := os.Stat(filepath.Join(dir, "escaped.txt")); err == nil {
		t.Fatal("the archive wrote outside its folder")
	}
}

// TestSensitiveTable pins the clipboard guard: secrets are hidden, ordinary
// text is not.
func TestSensitiveTable(t *testing.T) {
	for _, text := range []string{
		"password=hunter2",
		"api_key: abc",
		"Authorization: Bearer abc",
		"bearer abcdefghijklmnopqrstuvwxyz",
		"-----BEGIN OPENSSH PRIVATE KEY-----",
		"sk-abcdefghijklmnopqrstu",
		"4111 1111 1111 1111",
	} {
		if !mcp.Sensitive(text) {
			t.Errorf("Sensitive(%q) = false", text)
		}
	}
	for _, text := range []string{"hello world", "the file is /home/u/a.txt", "1234"} {
		if mcp.Sensitive(text) {
			t.Errorf("Sensitive(%q) = true", text)
		}
	}
}
