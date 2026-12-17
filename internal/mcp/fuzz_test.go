package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// jsonrpcMessage is the envelope of one JSON-RPC 2.0 message. Params stays
// raw: its shape depends on the method.
type jsonrpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

// toolCallParams is the params object of a tools/call request.
type toolCallParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// maxBatch bounds how many messages of a batch are exercised. A batch is
// bounded by the input anyway; the cap keeps one input from running the same
// work thousands of times.
const maxBatch = 16

// toolInputs decodes the arguments of every tool into its own input struct,
// exactly as the SDK does before a handler runs.
var toolInputs = map[string]func() any{
	"perekat_devices_list":      func() any { return new(noInput) },
	"perekat_device_info":       func() any { return new(deviceIn) },
	"perekat_fs_list":           func() any { return new(listIn) },
	"perekat_fs_read":           func() any { return new(readIn) },
	"perekat_fs_search":         func() any { return new(searchIn) },
	"perekat_fs_write":          func() any { return new(writeIn) },
	"perekat_fs_mkdir":          func() any { return new(mkdirIn) },
	"perekat_fs_move":           func() any { return new(moveIn) },
	"perekat_fs_transfer":       func() any { return new(transferIn) },
	"perekat_clipboard_history": func() any { return new(clipsIn) },
	"perekat_clipboard_get":     func() any { return new(noInput) },
	"perekat_clipboard_set":     func() any { return new(setClipIn) },
	"perekat_notify_send":       func() any { return new(notifyIn) },
	"perekat_ui_open":           func() any { return new(openIn) },
	"perekat_screen_capture":    func() any { return new(captureIn) },
	"perekat_device_ui_tree":    func() any { return new(uiTreeIn) },
	"perekat_device_gesture":    func() any { return new(gestureIn) },
	"perekat_command_list":      func() any { return new(deviceIn) },
	"perekat_command_run":       func() any { return new(runIn) },
	"perekat_compute_recipes":   func() any { return new(recipesIn) },
	"perekat_compute_submit":    func() any { return new(submitIn) },
	"perekat_compute_status":    func() any { return new(taskIn) },
	"perekat_compute_logs":      func() any { return new(logsIn) },
	"perekat_compute_cancel":    func() any { return new(taskIn) },
}

// toolCalls runs every tool handler with decoded arguments. The daemon is a
// fake, so a call touches no device, file or socket.
var toolCalls = map[string]func(*Server, context.Context, json.RawMessage) error{
	"perekat_devices_list": func(s *Server, ctx context.Context, raw json.RawMessage) error {
		var in noInput
		if err := decodeArgs(raw, &in); err != nil {
			return err
		}
		_, _, err := s.devicesList(ctx, nil, in)
		return err
	},
	"perekat_device_info": func(s *Server, ctx context.Context, raw json.RawMessage) error {
		var in deviceIn
		if err := decodeArgs(raw, &in); err != nil {
			return err
		}
		_, _, err := s.deviceInfo(ctx, nil, in)
		return err
	},
	"perekat_fs_list": func(s *Server, ctx context.Context, raw json.RawMessage) error {
		var in listIn
		if err := decodeArgs(raw, &in); err != nil {
			return err
		}
		_, _, err := s.fsList(ctx, nil, in)
		return err
	},
	"perekat_fs_read": func(s *Server, ctx context.Context, raw json.RawMessage) error {
		var in readIn
		if err := decodeArgs(raw, &in); err != nil {
			return err
		}
		_, _, err := s.fsRead(ctx, nil, in)
		return err
	},
	"perekat_fs_search": func(s *Server, ctx context.Context, raw json.RawMessage) error {
		var in searchIn
		if err := decodeArgs(raw, &in); err != nil {
			return err
		}
		_, _, err := s.fsSearch(ctx, nil, in)
		return err
	},
	"perekat_fs_write": func(s *Server, ctx context.Context, raw json.RawMessage) error {
		var in writeIn
		if err := decodeArgs(raw, &in); err != nil {
			return err
		}
		_, _, err := s.fsWrite(ctx, nil, in)
		return err
	},
	"perekat_fs_mkdir": func(s *Server, ctx context.Context, raw json.RawMessage) error {
		var in mkdirIn
		if err := decodeArgs(raw, &in); err != nil {
			return err
		}
		_, _, err := s.fsMkdir(ctx, nil, in)
		return err
	},
	"perekat_fs_move": func(s *Server, ctx context.Context, raw json.RawMessage) error {
		var in moveIn
		if err := decodeArgs(raw, &in); err != nil {
			return err
		}
		_, _, err := s.fsMove(ctx, nil, in)
		return err
	},
	"perekat_fs_transfer": func(s *Server, ctx context.Context, raw json.RawMessage) error {
		var in transferIn
		if err := decodeArgs(raw, &in); err != nil {
			return err
		}
		_, _, err := s.fsTransfer(ctx, nil, in)
		return err
	},
	"perekat_clipboard_history": func(s *Server, ctx context.Context, raw json.RawMessage) error {
		var in clipsIn
		if err := decodeArgs(raw, &in); err != nil {
			return err
		}
		_, _, err := s.clipboardHistory(ctx, nil, in)
		return err
	},
	"perekat_clipboard_get": func(s *Server, ctx context.Context, raw json.RawMessage) error {
		var in noInput
		if err := decodeArgs(raw, &in); err != nil {
			return err
		}
		_, _, err := s.clipboardGet(ctx, nil, in)
		return err
	},
	"perekat_clipboard_set": func(s *Server, ctx context.Context, raw json.RawMessage) error {
		var in setClipIn
		if err := decodeArgs(raw, &in); err != nil {
			return err
		}
		_, _, err := s.clipboardSet(ctx, nil, in)
		return err
	},
	"perekat_notify_send": func(s *Server, ctx context.Context, raw json.RawMessage) error {
		var in notifyIn
		if err := decodeArgs(raw, &in); err != nil {
			return err
		}
		_, _, err := s.notifySend(ctx, nil, in)
		return err
	},
	"perekat_ui_open": func(s *Server, ctx context.Context, raw json.RawMessage) error {
		var in openIn
		if err := decodeArgs(raw, &in); err != nil {
			return err
		}
		_, _, err := s.uiOpen(ctx, nil, in)
		return err
	},
	"perekat_screen_capture": func(s *Server, ctx context.Context, raw json.RawMessage) error {
		var in captureIn
		if err := decodeArgs(raw, &in); err != nil {
			return err
		}
		_, _, err := s.screenCapture(ctx, nil, in)
		return err
	},
	"perekat_device_ui_tree": func(s *Server, ctx context.Context, raw json.RawMessage) error {
		var in uiTreeIn
		if err := decodeArgs(raw, &in); err != nil {
			return err
		}
		_, _, err := s.deviceUITree(ctx, nil, in)
		return err
	},
	"perekat_device_gesture": func(s *Server, ctx context.Context, raw json.RawMessage) error {
		var in gestureIn
		if err := decodeArgs(raw, &in); err != nil {
			return err
		}
		_, _, err := s.deviceGesture(ctx, nil, in)
		return err
	},
	"perekat_command_list": func(s *Server, ctx context.Context, raw json.RawMessage) error {
		var in deviceIn
		if err := decodeArgs(raw, &in); err != nil {
			return err
		}
		_, _, err := s.commandList(ctx, nil, in)
		return err
	},
	"perekat_command_run": func(s *Server, ctx context.Context, raw json.RawMessage) error {
		var in runIn
		if err := decodeArgs(raw, &in); err != nil {
			return err
		}
		_, _, err := s.commandRun(ctx, nil, in)
		return err
	},
	"perekat_compute_recipes": func(s *Server, ctx context.Context, raw json.RawMessage) error {
		var in recipesIn
		if err := decodeArgs(raw, &in); err != nil {
			return err
		}
		_, _, err := s.computeRecipes(ctx, nil, in)
		return err
	},
	"perekat_compute_submit": func(s *Server, ctx context.Context, raw json.RawMessage) error {
		var in submitIn
		if err := decodeArgs(raw, &in); err != nil {
			return err
		}
		_, _, err := s.computeSubmit(ctx, nil, in)
		return err
	},
	"perekat_compute_status": func(s *Server, ctx context.Context, raw json.RawMessage) error {
		var in taskIn
		if err := decodeArgs(raw, &in); err != nil {
			return err
		}
		_, _, err := s.computeStatus(ctx, nil, in)
		return err
	},
	"perekat_compute_logs": func(s *Server, ctx context.Context, raw json.RawMessage) error {
		var in logsIn
		if err := decodeArgs(raw, &in); err != nil {
			return err
		}
		_, _, err := s.computeLogs(ctx, nil, in)
		return err
	},
	"perekat_compute_cancel": func(s *Server, ctx context.Context, raw json.RawMessage) error {
		var in taskIn
		if err := decodeArgs(raw, &in); err != nil {
			return err
		}
		_, _, err := s.computeCancel(ctx, nil, in)
		return err
	},
}

// decodeArgs is the SDK's step from raw JSON to a tool's typed input.
func decodeArgs(raw json.RawMessage, out any) error {
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// decodeEnvelope parses one JSON-RPC message; a malformed one is ignored, as
// the transport would answer it with an error.
func decodeEnvelope(data []byte) (jsonrpcMessage, bool) {
	var msg jsonrpcMessage
	if err := json.Unmarshal(data, &msg); err != nil {
		return jsonrpcMessage{}, false
	}
	return msg, true
}

// FuzzMCPJSONRPC feeds garbage JSON-RPC envelopes and tool arguments to the
// server's decoders and handlers. It must never panic, and the handlers' own
// limits must keep every allocation proportional to the input.
func FuzzMCPJSONRPC(f *testing.F) {
	seeds := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2026-07-28","capabilities":{},"clientInfo":{"name":"fuzz","version":"1"}}}`,
		`{"jsonrpc":"2.0","id":"a","method":"tools/list","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"perekat_devices_list","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"perekat_fs_read","arguments":{"device":"d","path":"/a.txt","offset":-1,"maxBytes":9223372036854775807}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"perekat_fs_write","arguments":{"device":"d","path":"../../etc/passwd","text":"x","encoding":"base64"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"perekat_screen_capture","arguments":{"device":"../../..","maxWidth":99999999,"maxHeight":-1}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"perekat_device_gesture","arguments":{"device":"tablet","op":"swipe","x":-1,"y":0,"x2":1e309,"durationMs":999999}}}`,
		`[{"jsonrpc":"2.0","id":7,"method":"tools/list"},{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"perekat_compute_logs","arguments":{"id":"x","offset":-5,"maxBytes":1e9}}}]`,
		`{"jsonrpc":"2.0","id":9,"method":"resources/read","params":{"uri":"perekat://devices"}}`,
		`{"jsonrpc":"2.0","id":10,"method":"prompts/get","params":{"name":"check_device","arguments":{"device":"d"}}}`,
		"{\"jsonrpc\":\"2.0\",\"id\":11,\"method\":\"tools/call\",\"params\":{\"name\":\"perekat_clipboard_set\",\"arguments\":{\"text\":\"a\\u0000b\"}}}",
		"{\x00\xff\xfe not json",
		``,
		`null`,
	}
	for _, seed := range seeds {
		f.Add([]byte(seed))
	}
	// Giant values and invalid UTF-8 are ordinary fuzz inputs too.
	f.Add([]byte(`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"perekat_notify_send","arguments":{"title":"` + strings.Repeat("x", 4096) + `","body":"` + strings.Repeat("\xff", 64) + `"}}}`))
	f.Add([]byte(strings.Repeat(`{"method":"tools/call","params":{"arguments":`, 64)))
	// Deep nesting must be refused by the decoder, not overflow the stack.
	f.Add([]byte(strings.Repeat("[", 100000)))
	f.Add([]byte(strings.Repeat(`{"a":`, 20000) + "1" + strings.Repeat("}", 20000)))

	f.Fuzz(func(t *testing.T, data []byte) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		msgs := []jsonrpcMessage{}
		if len(data) > 0 && data[0] == '[' {
			var batch []jsonrpcMessage
			if err := json.Unmarshal(data, &batch); err == nil {
				if len(batch) > maxBatch {
					batch = batch[:maxBatch]
				}
				msgs = batch
			}
		} else if msg, ok := decodeEnvelope(data); ok {
			msgs = []jsonrpcMessage{msg}
		}

		daemon := &fakeDaemon{
			devices: []Device{{ID: "tablet", Name: "Tablet", Type: "tablet"}},
			chunk:   Chunk{Data: []byte("hello\x00\xff")},
			entries: []Entry{{Name: "a"}},
			clips:   []Clip{{Text: "hello"}},
		}
		srv := New(daemon)
		for _, msg := range msgs {
			switch msg.Method {
			case "tools/call":
				var call toolCallParams
				if err := json.Unmarshal(msg.Params, &call); err != nil {
					continue
				}
				// Decode the arguments into the tool's own input type even
				// when the tool name is unknown: the SDK would reject it first.
				if makeInput, ok := toolInputs[call.Name]; ok {
					if err := decodeArgs(call.Arguments, makeInput()); err != nil {
						continue
					}
				}
				if run, ok := toolCalls[call.Name]; ok {
					_ = run(srv, ctx, call.Arguments)
				}
			case "resources/read":
				var params sdk.ReadResourceParams
				if err := json.Unmarshal(msg.Params, &params); err != nil {
					continue
				}
				req := &sdk.ReadResourceRequest{Params: &params}
				switch {
				case params.URI == "perekat://devices":
					_, _ = srv.resourceDevices(ctx, req)
				case strings.HasPrefix(params.URI, "perekat://device/"):
					if _, what, _, err := splitDeviceURI(params.URI); err == nil {
						if what == "fs" {
							_, _ = srv.resourceFile(ctx, req)
						} else {
							_, _ = srv.resourceClipboard(ctx, req)
						}
					}
				case strings.HasPrefix(params.URI, "perekat://tasks/"):
					_, _ = srv.resourceTaskLogs(ctx, req)
				}
			case "prompts/get":
				var params sdk.GetPromptParams
				if err := json.Unmarshal(msg.Params, &params); err != nil {
					continue
				}
				req := &sdk.GetPromptRequest{Params: &params}
				switch params.Name {
				case "collect-logs":
					_, _ = srv.promptCollectLogs(ctx, req)
				case "transfer-between-devices":
					_, _ = srv.promptTransfer(ctx, req)
				case "run-remote-build":
					_, _ = srv.promptBuild(ctx, req)
				}
			}
		}

		// The clamps are the memory bound: a hostile number never reaches
		// the daemon as a request for gigabytes.
		if daemon.gotMaxBytes > maxReadBytes {
			t.Fatalf("read asked the daemon for %d bytes", daemon.gotMaxBytes)
		}
		if daemon.gotLimit > maxClipsLimit && daemon.gotLimit > maxListLimit && daemon.gotLimit > maxSearchLimit {
			t.Fatalf("a tool asked the daemon for %d entries", daemon.gotLimit)
		}
	})
}
