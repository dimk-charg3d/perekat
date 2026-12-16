package app

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"testing"
)

// freeAddr returns a loopback address that was free a moment ago.
func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return addr
}

func testBridge(t *testing.T) (*mcpBridge, string) {
	t.Helper()
	// The MCP bridge builds a local API client, whose socket lives under the
	// per-user config directory.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	addr := freeAddr(t)
	data, err := json.Marshal(mcpHTTPConfig{Addr: addr})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mcp_http.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	b, err := newMCPBridge(dir, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return b, dir
}

func TestMCPBridgeLifecycle(t *testing.T) {
	b, dir := testBridge(t)
	addr := b.Status().Addr

	status := b.Status()
	if status.HTTP || status.Addr != addr || status.Token == "" {
		t.Fatalf("initial status = %+v", status)
	}
	if check := b.Check(context.Background()); check.OK {
		t.Fatalf("check while off = %+v", check)
	}

	if _, err := b.SetHTTP(true); err != nil {
		t.Fatal(err)
	}
	if !b.Status().HTTP {
		t.Fatal("the bridge is not reported as running")
	}
	if check := b.Check(context.Background()); !check.OK {
		t.Fatalf("check while on = %+v", check)
	}

	// A saved "on" starts again with the next daemon.
	b.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	again, err := newMCPBridge(dir, log)
	if err != nil {
		t.Fatal(err)
	}
	if !again.Status().HTTP {
		again.Close()
		t.Fatal("the saved enabled bridge did not start")
	}
	if _, err := again.SetHTTP(false); err != nil {
		again.Close()
		t.Fatal(err)
	}
	if again.Status().HTTP {
		again.Close()
		t.Fatal("the bridge is still running after being turned off")
	}
	again.Close()

	// The disabled state is persisted too.
	third, err := newMCPBridge(dir, log)
	if err != nil {
		t.Fatal(err)
	}
	defer third.Close()
	if third.Status().HTTP {
		t.Fatal("the disabled bridge started anyway")
	}
}

func TestMCPBridgeRejectsBusyAddress(t *testing.T) {
	b, _ := testBridge(t)
	ln, err := net.Listen("tcp", b.Status().Addr)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if _, err := b.SetHTTP(true); err == nil {
		b.SetHTTP(false)
		t.Fatal("the bridge started on a busy address")
	}
	if b.Status().HTTP {
		t.Fatal("the bridge is reported as running after a failed start")
	}
}
