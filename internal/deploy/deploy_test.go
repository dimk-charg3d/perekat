package deploy

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func TestParseTarget(t *testing.T) {
	cases := []struct {
		in   string
		want Target
	}{
		{"example.com", Target{Host: "example.com", Port: 22, User: "root"}},
		{"alice@example.com", Target{Host: "example.com", Port: 22, User: "alice"}},
		{"alice@example.com:2222", Target{Host: "example.com", Port: 2222, User: "alice"}},
		{"root@10.0.0.1:1716", Target{Host: "10.0.0.1", Port: 1716, User: "root"}},
		{"host:1", Target{Host: "host", Port: 1, User: "root"}},
		{"host:65535", Target{Host: "host", Port: 65535, User: "root"}},
		{"[::1]:22", Target{Host: "::1", Port: 22, User: "root"}},
		{"alice@[::1]:2222", Target{Host: "::1", Port: 2222, User: "alice"}},
		{"[2001:db8::1]", Target{Host: "2001:db8::1", Port: 22, User: "root"}},
		{"::1", Target{Host: "::1", Port: 22, User: "root"}},
	}
	for _, c := range cases {
		got, err := ParseTarget(c.in)
		if err != nil {
			t.Errorf("ParseTarget(%q): %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("ParseTarget(%q) = %+v, want %+v", c.in, got, c.want)
		}
	}

	bad := []string{
		"",
		"@host",
		"user@",
		"host:",
		"host:abc",
		":22",
		"host:1:2",
		"host:0",
		"host:-1",
		"host:65536",
		"host:70000",
		"[]",
		"[]:22",
		"[::1",
		"[::1]22",
		"user@@host",
	}
	for _, in := range bad {
		if got, err := ParseTarget(in); err == nil {
			t.Errorf("ParseTarget(%q) = %+v, want an error", in, got)
		}
	}
}

func TestParseTargetPortRange(t *testing.T) {
	for _, in := range []string{"host:-1", "host:0", "host:65536", "host:70000"} {
		if _, err := ParseTarget(in); err == nil {
			t.Errorf("ParseTarget(%q) accepted an out-of-range port", in)
		}
	}
	for _, in := range []string{"host:1", "host:22", "host:65535"} {
		if _, err := ParseTarget(in); err != nil {
			t.Errorf("ParseTarget(%q) rejected a valid port: %v", in, err)
		}
	}
}

func TestParseTargetIPv6(t *testing.T) {
	cases := []struct {
		in   string
		want Target
	}{
		{"[::1]:22", Target{Host: "::1", Port: 22, User: "root"}},
		{"user@[::1]:22", Target{Host: "::1", Port: 22, User: "user"}},
		{"[::1]", Target{Host: "::1", Port: 22, User: "root"}},
		{"[2001:db8::1]:1716", Target{Host: "2001:db8::1", Port: 1716, User: "root"}},
	}
	for _, c := range cases {
		got, err := ParseTarget(c.in)
		if err != nil {
			t.Errorf("ParseTarget(%q): %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("ParseTarget(%q) = %+v, want %+v", c.in, got, c.want)
		}
	}
	for _, in := range []string{"[::1]:70000", "[::1]:0", "[::1]:abc", "[::1", "[]:22"} {
		if got, err := ParseTarget(in); err == nil {
			t.Errorf("ParseTarget(%q) = %+v, want an error", in, got)
		}
	}
}

func newSigner(t *testing.T) ssh.Signer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

func TestHostKeyCallbackMissingKnownHosts(t *testing.T) {
	cb := hostKeyCallback(filepath.Join(t.TempDir(), "absent"))
	remote := &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 22}
	if err := cb("example.com:22", remote, newSigner(t).PublicKey()); err == nil {
		t.Fatal("a host with no known_hosts entry was trusted silently")
	}
}

func TestHostKeyCallbackKnownHost(t *testing.T) {
	signer := newSigner(t)
	line := knownhosts.Line([]string{"example.com"}, signer.PublicKey())
	path := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	cb := hostKeyCallback(path)
	remote := &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 22}

	if err := cb("example.com:22", remote, signer.PublicKey()); err != nil {
		t.Fatalf("matching key rejected: %v", err)
	}
	if err := cb("example.com:22", remote, newSigner(t).PublicKey()); err == nil {
		t.Fatal("a different key for a known host was accepted")
	}
	if err := cb("other.example.com:22", remote, signer.PublicKey()); err == nil {
		t.Fatal("an unknown host was trusted silently")
	}
}

func TestHostKeyCallbackEmptyKnownHosts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cb := hostKeyCallback(path)
	remote := &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 22}
	if err := cb("example.com:22", remote, newSigner(t).PublicKey()); err == nil {
		t.Fatal("a host with an empty known_hosts was trusted silently")
	}
}

func TestDialCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := dial(ctx, Target{Host: "127.0.0.1", Port: 1, User: "root"})
	if err == nil {
		t.Fatal("expected an error dialing with a cancelled context")
	}
}

func TestInstallConnectionError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var messages []string
	_, err := Install(ctx, Target{Host: "127.0.0.1", Port: 1}, func(s string) {
		messages = append(messages, s)
	})
	if err == nil {
		t.Fatal("expected an error when the server cannot be reached")
	}
	if !strings.Contains(err.Error(), "cannot log in") {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(messages) == 0 || messages[0] != "Подключаюсь к серверу" {
		t.Fatalf("unexpected progress messages: %q", messages)
	}
}

func TestInstallScriptReferencesRelay(t *testing.T) {
	for _, want := range []string{"@PORT@", "/usr/local/bin/perekat-relay", "perekat-relay.service", "systemctl"} {
		if !strings.Contains(installScript, want) {
			t.Errorf("install script does not mention %q", want)
		}
	}
}
