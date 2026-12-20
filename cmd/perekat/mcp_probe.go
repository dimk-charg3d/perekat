package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
)

// mcpProbeProtocolVersion is the protocol version the self-check asks for.
// The server may answer with a newer supported one; both are reported.
const mcpProbeProtocolVersion = "2025-11-25"

// maxProbeStderr is how much of the server's stderr is kept for diagnostics.
const maxProbeStderr = 64 << 10

// mcpProbeResult is what one successful stdio handshake learned.
type mcpProbeResult struct {
	ServerName      string
	ServerVersion   string
	ProtocolVersion string
	Tools           []string
}

// rpcError is the error object of a JSON-RPC answer.
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// rpcRequest is one request written to the server.
type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  any             `json:"params,omitempty"`
}

// probeMCP starts argv, speaks JSON-RPC over its stdin/stdout, and checks that
// initialize and tools/list work. It never touches the network or a device:
// listing tools does not call the daemon.
func probeMCP(ctx context.Context, argv []string) (res mcpProbeResult, err error) {
	if len(argv) == 0 {
		return res, errors.New("no command")
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return res, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return res, err
	}
	var stderr cappedBuffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return res, fmt.Errorf("start %s: %w", argv[0], err)
	}
	finished := false
	defer func() {
		stdin.Close()
		if !finished {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
		if err != nil {
			if s := strings.TrimSpace(stderr.String()); s != "" {
				err = fmt.Errorf("%w (server stderr: %s)", err, oneLine(s, 400))
			}
		}
	}()

	dec := json.NewDecoder(stdout)
	enc := json.NewEncoder(stdin)

	init := rpcRequest{
		JSONRPC: "2.0",
		ID:      json.RawMessage("1"),
		Method:  "initialize",
		Params: map[string]any{
			"protocolVersion": mcpProbeProtocolVersion,
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "perekat-self-test", "version": "1"},
		},
	}
	if err := enc.Encode(init); err != nil {
		return res, fmt.Errorf("sending initialize: %w", err)
	}
	raw, err := readRPCResult(dec, "1")
	if err != nil {
		return res, fmt.Errorf("initialize: %w", err)
	}
	var initAnswer struct {
		ProtocolVersion string `json:"protocolVersion"`
		ServerInfo      struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
	}
	if err := json.Unmarshal(raw, &initAnswer); err != nil {
		return res, fmt.Errorf("initialize answer: %w", err)
	}
	res.ServerName = initAnswer.ServerInfo.Name
	res.ServerVersion = initAnswer.ServerInfo.Version
	res.ProtocolVersion = initAnswer.ProtocolVersion

	if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}); err != nil {
		return res, fmt.Errorf("sending initialized: %w", err)
	}
	list := rpcRequest{
		JSONRPC: "2.0",
		ID:      json.RawMessage("2"),
		Method:  "tools/list",
		Params:  map[string]any{},
	}
	if err := enc.Encode(list); err != nil {
		return res, fmt.Errorf("sending tools/list: %w", err)
	}
	raw, err = readRPCResult(dec, "2")
	if err != nil {
		return res, fmt.Errorf("tools/list: %w", err)
	}
	var listAnswer struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(raw, &listAnswer); err != nil {
		return res, fmt.Errorf("tools/list answer: %w", err)
	}
	perekatTools := 0
	for _, tool := range listAnswer.Tools {
		res.Tools = append(res.Tools, tool.Name)
		if strings.HasPrefix(tool.Name, "perekat_") {
			perekatTools++
		}
	}
	if len(res.Tools) == 0 {
		return res, errors.New("the server listed no tools")
	}
	if perekatTools == 0 {
		return res, fmt.Errorf("the server listed %d tools but none named perekat_*: is this Perekat?", len(res.Tools))
	}
	finished = true
	return res, nil
}

// readRPCResult reads answers until the one with the given id, skipping
// notifications and unrelated answers.
func readRPCResult(dec *json.Decoder, id string) (json.RawMessage, error) {
	for {
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *rpcError       `json:"error"`
		}
		if err := dec.Decode(&msg); err != nil {
			return nil, fmt.Errorf("reading the answer: %w", err)
		}
		if len(msg.ID) == 0 || string(msg.ID) != id {
			continue
		}
		if msg.Error != nil {
			return nil, fmt.Errorf("the server answered with error %d: %s", msg.Error.Code, msg.Error.Message)
		}
		return msg.Result, nil
	}
}

// cappedBuffer keeps at most max bytes of what a process writes.
type cappedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.max == 0 {
		b.max = maxProbeStderr
	}
	if room := b.max - b.buf.Len(); room > 0 {
		if len(p) > room {
			b.buf.Write(p[:room])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *cappedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// oneLine folds whitespace and cuts a string to a readable length.
func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > max {
		s = s[:max] + "..."
	}
	return s
}
