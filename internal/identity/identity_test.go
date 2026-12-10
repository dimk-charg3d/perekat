package identity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestNewIDFormatAndUniqueness(t *testing.T) {
	// UUIDv4 with underscores: 8-4-4-4-12 hex digits, version 4, variant 10xx.
	format := regexp.MustCompile(`^[0-9a-f]{8}_[0-9a-f]{4}_4[0-9a-f]{3}_[89ab][0-9a-f]{3}_[0-9a-f]{12}$`)
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		id := newID()
		if !format.MatchString(id) {
			t.Fatalf("newID() = %q, not a UUIDv4 with underscores", id)
		}
		if seen[id] {
			t.Fatalf("newID() repeated %q", id)
		}
		seen[id] = true
	}
}

func TestSaveAndLoadOrCreate(t *testing.T) {
	dir := t.TempDir()
	want := Device{ID: newID(), Name: "test device", Type: "desktop"}
	if err := Save(dir, want); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(filepath.Join(dir, "identity.json"))
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("identity file mode = %o, want 600", got)
	}

	got, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("LoadOrCreate = %+v, want %+v", got, want)
	}
}

func TestLoadOrCreateCreatesIdentity(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested")
	d, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	if d.ID == "" || d.Name == "" || d.Type != "desktop" {
		t.Fatalf("unexpected generated identity: %+v", d)
	}
	data, err := os.ReadFile(filepath.Join(dir, "identity.json"))
	if err != nil {
		t.Fatal(err)
	}
	var onDisk Device
	if err := json.Unmarshal(data, &onDisk); err != nil {
		t.Fatal(err)
	}
	if onDisk != d {
		t.Fatalf("on disk %+v, returned %+v", onDisk, d)
	}

	// A second call must return the same identity instead of generating one.
	again, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	if again != d {
		t.Fatalf("second LoadOrCreate = %+v, want %+v", again, d)
	}
}

func TestLoadOrCreateMalformedIdentity(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "identity.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := LoadOrCreate(dir)
	if err == nil {
		t.Fatal("expected an error for a malformed identity file")
	}
	if !strings.Contains(err.Error(), path) {
		t.Errorf("error %q does not mention %q", err, path)
	}
}

func TestLoadOrCreatePathIsNotADirectory(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreate(file); err == nil {
		t.Fatal("expected an error when dir is a regular file")
	}
}

func TestSaveDirIsAFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Save(file, Device{ID: "id"}); err == nil {
		t.Fatal("expected an error when dir is a regular file")
	}
}

func TestDirOverride(t *testing.T) {
	want := t.TempDir()
	SetDir(want)
	defer SetDir("")
	if got, err := Dir(); err != nil || got != want {
		t.Fatalf("Dir() = %q, %v, want %q", got, err, want)
	}
}

func TestDirUsesUserConfigDir(t *testing.T) {
	SetDir("")
	base := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", base)
	got, err := Dir()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(base, "perekat"); got != want {
		t.Fatalf("Dir() = %q, want %q", got, want)
	}
}

func TestDirWithoutConfigOrHome(t *testing.T) {
	SetDir("")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")
	if _, err := Dir(); err == nil {
		t.Fatal("expected an error when neither XDG_CONFIG_HOME nor HOME is set")
	}
}

func TestLoadOrCreateSaveError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)
	if _, err := LoadOrCreate(dir); err == nil {
		t.Fatal("expected an error saving into a read-only directory")
	}
}

func TestLoadOrCreateCertPersists(t *testing.T) {
	dir := t.TempDir()
	first, err := LoadOrCreateCert(dir, "device-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Certificate) == 0 || first.PrivateKey == nil {
		t.Fatal("generated certificate is incomplete")
	}
	for _, name := range []string{"cert.pem", "key.pem"} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != 0o600 {
			t.Errorf("%s mode = %o, want 600", name, got)
		}
	}

	second, err := LoadOrCreateCert(dir, "device-1")
	if err != nil {
		t.Fatal(err)
	}
	if string(first.Certificate[0]) != string(second.Certificate[0]) {
		t.Fatal("the certificate changed between calls")
	}
}

func TestLoadOrCreateCertRegeneratesWhenKeyMissing(t *testing.T) {
	dir := t.TempDir()
	if _, err := LoadOrCreateCert(dir, "device-1"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "key.pem")); err != nil {
		t.Fatal(err)
	}
	cert, err := LoadOrCreateCert(dir, "device-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(cert.Certificate) == 0 {
		t.Fatal("expected a regenerated certificate")
	}
	if _, err := os.Stat(filepath.Join(dir, "key.pem")); err != nil {
		t.Fatalf("key was not recreated: %v", err)
	}
}

func TestLoadOrCreateCertRejectsCorruptCert(t *testing.T) {
	dir := t.TempDir()
	if _, err := LoadOrCreateCert(dir, "device-1"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cert.pem"), []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreateCert(dir, "device-1"); err == nil {
		t.Fatal("expected an error for a corrupt certificate")
	}
}

func TestLoadOrCreateCertReadOnlyDir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)
	if _, err := LoadOrCreateCert(dir, "device-1"); err == nil {
		t.Fatal("expected an error writing into a read-only directory")
	}
}

func TestLoadOrCreateCertReturnsLoadError(t *testing.T) {
	dir := t.TempDir()
	// A directory named key.pem makes reading the key fail with something
	// other than fs.ErrNotExist.
	if err := os.Mkdir(filepath.Join(dir, "key.pem"), 0o700); err != nil {
		t.Fatal(err)
	}
	certPEM := []byte("-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n")
	if err := os.WriteFile(filepath.Join(dir, "cert.pem"), certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := LoadOrCreateCert(dir, "device-1")
	if err == nil {
		t.Fatal("expected an error")
	}
}
