package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/charg3d/perekat/internal/ipc"
	"github.com/charg3d/perekat/internal/mcp"
)

// defaultMCPAddr is where the MCP over HTTP endpoint listens unless the saved
// configuration names another address.
const defaultMCPAddr = "127.0.0.1:8717"

// mcpHTTPConfig is the saved state of the MCP over HTTP endpoint.
type mcpHTTPConfig struct {
	Enabled bool   `json:"enabled"`
	Addr    string `json:"addr,omitempty"`
}

// mcpBridge runs the MCP server over Streamable HTTP inside the daemon and
// reports its state to the agent routes. The server talks to this daemon
// through the local API, exactly like `perekat mcp`.
type mcpBridge struct {
	mu sync.Mutex

	dir   string
	log   *slog.Logger
	cfg   mcpHTTPConfig
	token string

	cancel context.CancelFunc
	done   chan struct{}
}

// newMCPBridge reads the saved configuration and starts the endpoint when it
// was left enabled.
func newMCPBridge(dir string, log *slog.Logger) (*mcpBridge, error) {
	b := &mcpBridge{dir: dir, log: log, cfg: mcpHTTPConfig{Addr: defaultMCPAddr}}
	data, err := os.ReadFile(filepath.Join(dir, "mcp_http.json"))
	switch {
	case err == nil:
		if err := json.Unmarshal(data, &b.cfg); err != nil {
			return nil, fmt.Errorf("mcp_http.json: %w", err)
		}
	case !os.IsNotExist(err):
		return nil, err
	}
	if b.cfg.Addr == "" {
		b.cfg.Addr = defaultMCPAddr
	}
	if b.token, err = mcp.LoadToken(dir); err != nil {
		return nil, err
	}
	if b.cfg.Enabled {
		if err := b.startLocked(); err != nil {
			return nil, err
		}
	}
	return b, nil
}

// Status reports whether the endpoint runs, its address and its bearer token.
func (b *mcpBridge) Status() ipc.MCPStatus {
	b.mu.Lock()
	defer b.mu.Unlock()
	return ipc.MCPStatus{HTTP: b.cancel != nil, Addr: b.cfg.Addr, Token: b.token}
}

// SetHTTP turns the endpoint on or off and saves the choice.
func (b *mcpBridge) SetHTTP(on bool) (ipc.MCPStatus, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if on && b.cancel == nil {
		if err := b.startLocked(); err != nil {
			return b.statusLocked(), err
		}
	}
	if !on {
		b.stopLocked()
	}
	b.cfg.Enabled = on
	if err := b.saveLocked(); err != nil {
		return b.statusLocked(), err
	}
	return b.statusLocked(), nil
}

// Check verifies that the endpoint listens and accepts the bearer token.
func (b *mcpBridge) Check(ctx context.Context) ipc.MCPCheck {
	b.mu.Lock()
	running, addr, token := b.cancel != nil, b.cfg.Addr, b.token
	b.mu.Unlock()
	if !running {
		return ipc.MCPCheck{Detail: "MCP over HTTP is off"}
	}

	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"perekat-check","version":"1"}}}`
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/mcp", strings.NewReader(body))
	if err != nil {
		return ipc.MCPCheck{Detail: err.Error()}
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return ipc.MCPCheck{Detail: err.Error()}
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return ipc.MCPCheck{Detail: "the bearer token was rejected"}
	case resp.StatusCode >= 200 && resp.StatusCode <= 299:
		return ipc.MCPCheck{OK: true, Detail: fmt.Sprintf("HTTP %d", resp.StatusCode)}
	default:
		detail := strings.TrimSpace(string(answer))
		if len(detail) > 200 {
			detail = detail[:200]
		}
		return ipc.MCPCheck{Detail: fmt.Sprintf("HTTP %d: %s", resp.StatusCode, detail)}
	}
}

// Close stops the endpoint without changing the saved configuration.
func (b *mcpBridge) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stopLocked()
}

func (b *mcpBridge) statusLocked() ipc.MCPStatus {
	return ipc.MCPStatus{HTTP: b.cancel != nil, Addr: b.cfg.Addr, Token: b.token}
}

// startLocked listens and serves until stopped. The caller holds b.mu.
func (b *mcpBridge) startLocked() error {
	// Check the address before starting: RunHTTP owns its listener, so a
	// busy port would otherwise look like a running server to the probe
	// below.
	probe, err := net.Listen("tcp", b.cfg.Addr)
	if err != nil {
		return err
	}
	probe.Close()

	client, err := ipc.NewClient()
	if err != nil {
		return err
	}
	server := mcp.New(mcp.NewClient(client))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	failed := make(chan error, 1)
	go func() {
		failed <- server.RunHTTP(ctx, b.cfg.Addr, b.token, b.log)
		close(done)
	}()

	// RunHTTP owns the listener, so wait until the address answers or the
	// server gives up.
	deadline := time.Now().Add(2 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp", b.cfg.Addr, 50*time.Millisecond)
		if err == nil {
			conn.Close()
			break
		}
		select {
		case err := <-failed:
			cancel()
			<-done
			return err
		default:
		}
		if time.Now().After(deadline) {
			cancel()
			<-done
			return fmt.Errorf("MCP over HTTP did not start on %s", b.cfg.Addr)
		}
		time.Sleep(10 * time.Millisecond)
	}
	b.cancel, b.done = cancel, done
	return nil
}

// stopLocked ends the server and waits for it. The caller holds b.mu.
func (b *mcpBridge) stopLocked() {
	if b.cancel == nil {
		return
	}
	b.cancel()
	<-b.done
	b.cancel, b.done = nil, nil
}

// saveLocked writes the configuration atomically. The caller holds b.mu.
func (b *mcpBridge) saveLocked() error {
	data, err := json.MarshalIndent(b.cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(b.dir, ".mcp_http-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(b.dir, "mcp_http.json"))
}
