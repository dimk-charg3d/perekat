//go:build linux && !phone

package pointer

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// hyprServer is a fake Hyprland control socket: it records the commands asked
// of it and answers with the given function, so the compositor-facing code can
// be tested without a session.
type hyprServer struct {
	mu   sync.Mutex
	cmds []string
}

func (h *hyprServer) record(cmd string) {
	h.mu.Lock()
	h.cmds = append(h.cmds, cmd)
	h.mu.Unlock()
}

func (h *hyprServer) commands() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.cmds...)
}

func startHypr(t *testing.T, reply func(string) string) *hyprServer {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", dir)
	t.Setenv("HYPRLAND_INSTANCE_SIGNATURE", "test-instance")

	sockDir := filepath.Join(dir, "hypr", "test-instance")
	if err := os.MkdirAll(sockDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", filepath.Join(sockDir, ".socket.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })

	h := &hyprServer{}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				buf := make([]byte, 4096)
				n, _ := conn.Read(buf)
				cmd := string(buf[:n])
				h.record(cmd)
				io.WriteString(conn, reply(cmd))
			}(conn)
		}
	}()
	return h
}

func TestPositionBoundsOption(t *testing.T) {
	h := startHypr(t, func(cmd string) string {
		switch cmd {
		case "cursorpos":
			return "100, 250\n"
		case "j/monitors":
			return `[
				{"X":0,"Y":0,"Width":1920,"Height":1080,"Scale":1,"Transform":0,"Disabled":false},
				{"X":1920,"Y":0,"Width":2560,"Height":1440,"Scale":2,"Transform":0,"Disabled":false},
				{"X":-500,"Y":0,"Width":800,"Height":600,"Scale":1,"Transform":0,"Disabled":true}
			]`
		case "j/getoption intopt":
			return `{"int":5}`
		case "j/getoption boolopt":
			return `{"bool":true}`
		case "j/getoption falseopt":
			return `{"bool":false}`
		case "j/getoption none":
			return `{}`
		case "j/getoption bad":
			return `not json`
		default:
			return "ok"
		}
	})

	if x, y, ok := Position(); !ok || x != 100 || y != 250 {
		t.Fatalf("Position() = %d,%d,%v, want 100,250,true", x, y, ok)
	}
	minX, minY, maxX, maxY, ok := Bounds()
	if !ok || minX != 0 || minY != 0 || maxX != 3200 || maxY != 1080 {
		t.Fatalf("Bounds() = %d,%d,%d,%d,%v, want 0,0,3200,1080,true", minX, minY, maxX, maxY, ok)
	}
	if !Supported() {
		t.Fatal("Supported() = false with a working socket")
	}
	for name, want := range map[string]int{
		"intopt": 5, "boolopt": 1, "falseopt": 0, "none": 0, "bad": 0,
	} {
		if got := Option(name); got != want {
			t.Errorf("Option(%q) = %d, want %d", name, got, want)
		}
	}

	Warp(10, 20)
	cmds := h.commands()
	var dispatches []string
	for _, cmd := range cmds {
		if strings.HasPrefix(cmd, "dispatch ") {
			dispatches = append(dispatches, cmd)
		}
	}
	if len(dispatches) != 1 || dispatches[0] != "dispatch hl.dsp.cursor.move({x = 10, y = 20})" {
		t.Fatalf("Warp commands = %q", dispatches)
	}
}

func TestWarpFallsBackToOldDispatcher(t *testing.T) {
	h := startHypr(t, func(cmd string) string {
		if strings.HasPrefix(cmd, "dispatch hl.dsp") {
			return "error: invalid dispatcher"
		}
		return "ok"
	})
	Warp(7, 8)
	cmds := h.commands()
	if len(cmds) != 2 {
		t.Fatalf("commands = %q, want the Lua form and the fallback", cmds)
	}
	if cmds[1] != "dispatch movecursor 7 8" {
		t.Fatalf("fallback command = %q", cmds[1])
	}
}

func TestBoundsTransformSwapsSize(t *testing.T) {
	startHypr(t, func(cmd string) string {
		if cmd == "j/monitors" {
			return `[{"X":0,"Y":0,"Width":1080,"Height":1920,"Scale":1,"Transform":1}]`
		}
		return "ok"
	})
	minX, minY, maxX, maxY, ok := Bounds()
	if !ok || minX != 0 || minY != 0 || maxX != 1920 || maxY != 1080 {
		t.Fatalf("Bounds() = %d,%d,%d,%d,%v, want 0,0,1920,1080,true", minX, minY, maxX, maxY, ok)
	}
}

func TestBoundsBadJSON(t *testing.T) {
	startHypr(t, func(cmd string) string {
		if cmd == "j/monitors" {
			return `not json`
		}
		return "ok"
	})
	if _, _, _, _, ok := Bounds(); ok {
		t.Fatal("Bounds() = ok with malformed JSON")
	}
}

func TestPositionMalformed(t *testing.T) {
	startHypr(t, func(cmd string) string {
		if cmd == "cursorpos" {
			return "not-a-position"
		}
		return "ok"
	})
	if _, _, ok := Position(); ok {
		t.Fatal("Position() = ok with a malformed answer")
	}
}

func TestSocketPicksNewestInstance(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", dir)
	t.Setenv("HYPRLAND_INSTANCE_SIGNATURE", "")

	if got := socket(); got != "" {
		t.Fatalf("socket() without instances = %q, want empty", got)
	}

	hypr := filepath.Join(dir, "hypr")
	oldDir, newDir := filepath.Join(hypr, "old"), filepath.Join(hypr, "new")
	for _, d := range []string{oldDir, newDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	oldSock := filepath.Join(oldDir, ".socket.sock")
	newSock := filepath.Join(newDir, ".socket.sock")
	for _, p := range []string{oldSock, newSock} {
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	os.Chtimes(oldSock, now.Add(-time.Hour), now.Add(-time.Hour))
	os.Chtimes(newSock, now, now)

	if got := socket(); got != newSock {
		t.Fatalf("socket() = %q, want the newest %q", got, newSock)
	}
}
