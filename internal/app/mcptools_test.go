package app

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/charg3d/perekat/internal/agentpolicy"
	"github.com/charg3d/perekat/internal/compute"
	"github.com/charg3d/perekat/internal/ipc"
	"github.com/charg3d/perekat/internal/llm"
	"github.com/charg3d/perekat/internal/mcp"
)

// fakeDaemon is the part of the local API the MCP tools use.
type fakeDaemon struct {
	decision    agentpolicy.Decision
	lastRequest agentpolicy.Request
	screen      []byte
}

func (f *fakeDaemon) Devices(context.Context) ([]mcp.Device, error) {
	return []mcp.Device{{ID: "self", Name: "laptop"}}, nil
}
func (f *fakeDaemon) List(context.Context, string, string, int, int) (mcp.Listing, error) {
	return mcp.Listing{}, nil
}
func (f *fakeDaemon) Read(context.Context, string, string, int64, int64) (mcp.Chunk, error) {
	return mcp.Chunk{}, nil
}
func (f *fakeDaemon) Write(context.Context, string, string, []byte, bool) error { return nil }
func (f *fakeDaemon) Mkdir(context.Context, string, string) error               { return nil }
func (f *fakeDaemon) Move(context.Context, string, string, string) error        { return nil }
func (f *fakeDaemon) Search(context.Context, string, string, string, int) ([]mcp.Entry, error) {
	return nil, nil
}
func (f *fakeDaemon) Transfer(context.Context, string, []string, string, string, bool) error {
	return nil
}
func (f *fakeDaemon) Clips(context.Context, int) ([]mcp.Clip, error) { return nil, nil }
func (f *fakeDaemon) SetClip(context.Context, string) error          { return nil }
func (f *fakeDaemon) Notify(context.Context, string, string, string) error {
	return nil
}
func (f *fakeDaemon) Open(context.Context, string, string) error { return nil }
func (f *fakeDaemon) Screen(context.Context, string, int, int64) ([]byte, error) {
	return f.screen, nil
}
func (f *fakeDaemon) Commands(context.Context, string) ([]mcp.Command, error) { return nil, nil }
func (f *fakeDaemon) Run(context.Context, string, string) error               { return nil }
func (f *fakeDaemon) ComputeRecipes(context.Context, string) ([]compute.Info, error) {
	return nil, nil
}
func (f *fakeDaemon) ComputeSubmit(context.Context, string, compute.SubmitRequest) (compute.Task, error) {
	return compute.Task{}, nil
}
func (f *fakeDaemon) ComputeStatus(context.Context, string, string) (compute.Task, error) {
	return compute.Task{}, nil
}
func (f *fakeDaemon) ComputeLogs(context.Context, string, string, int64, int) ([]byte, bool, error) {
	return nil, false, nil
}
func (f *fakeDaemon) ComputeCancel(context.Context, string, string) error { return nil }
func (f *fakeDaemon) Gesture(context.Context, ipc.DeviceGesture) error    { return nil }
func (f *fakeDaemon) UITree(context.Context, string) (ipc.UITreeAnswer, error) {
	return ipc.UITreeAnswer{}, nil
}
func (f *fakeDaemon) Audit(context.Context, int, int) ([]agentpolicy.AuditEntry, error) {
	return nil, nil
}
func (f *fakeDaemon) Authorize(_ context.Context, req agentpolicy.Request) (agentpolicy.Result, error) {
	f.lastRequest = req
	return agentpolicy.Result{Decision: f.decision}, nil
}

// testPNG makes a small valid PNG.
func testPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// testLog discards MCP logs.
func testLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestMCPToolsCall(t *testing.T) {
	daemon := &fakeDaemon{decision: agentpolicy.Allow, screen: testPNG(t)}
	ctx := context.Background()
	tools, err := OpenMCPTools(ctx, daemon, testLog())
	if err != nil {
		t.Fatal(err)
	}
	defer tools.Close()

	list, err := tools.Tools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var capture *llm.Tool
	for i := range list {
		if list[i].Name == "perekat_screen_capture" {
			capture = &list[i]
		}
	}
	if capture == nil {
		t.Fatalf("perekat_screen_capture is missing from %d tools", len(list))
	}
	if !schemaHasDevice(capture.Schema) {
		t.Errorf("capture schema has no device property: %s", capture.Schema)
	}

	res, err := tools.Call(ctx, "perekat_screen_capture", `{"device":"tablet","maxWidth":320}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Images) != 1 || res.Images[0].MIME != "image/png" || len(res.Images[0].Data) == 0 {
		t.Errorf("result = %+v", res)
	}
	if daemon.lastRequest.Tool != "screen_capture" || daemon.lastRequest.Action != agentpolicy.ActionRead {
		t.Errorf("authorize request = %+v, want a read of the screen", daemon.lastRequest)
	}

	// The accessibility tree is read too, and it goes through the same policy.
	if _, err := tools.Call(ctx, "perekat_device_ui_tree", `{"device":"tablet"}`); err != nil {
		t.Fatal(err)
	}
	if daemon.lastRequest.Tool != "device_ui_tree" || daemon.lastRequest.Action != agentpolicy.ActionRead {
		t.Errorf("authorize request = %+v, want a read of the UI tree", daemon.lastRequest)
	}

	// A gesture is not authorized here: the device that carries it out asks
	// its owner with the execute action. So this call must not replace the
	// read above with a local question.
	read := daemon.lastRequest
	if _, err := tools.Call(ctx, "perekat_device_gesture", `{"device":"tablet","op":"tap","x":10,"y":20}`); err != nil {
		t.Fatal(err)
	}
	if daemon.lastRequest != read {
		t.Errorf("a gesture asked locally for %+v", daemon.lastRequest)
	}
}

func TestMCPToolsDenied(t *testing.T) {
	daemon := &fakeDaemon{decision: agentpolicy.Deny, screen: testPNG(t)}
	tools, err := OpenMCPTools(context.Background(), daemon, testLog())
	if err != nil {
		t.Fatal(err)
	}
	defer tools.Close()
	_, err = tools.Call(context.Background(), "perekat_screen_capture", `{}`)
	if err == nil || !strings.Contains(err.Error(), "does not allow") || !strings.Contains(err.Error(), "Nothing was changed") {
		t.Fatalf("error = %v", err)
	}
}

func TestMCPToolsBadArguments(t *testing.T) {
	daemon := &fakeDaemon{decision: agentpolicy.Allow}
	tools, err := OpenMCPTools(context.Background(), daemon, testLog())
	if err != nil {
		t.Fatal(err)
	}
	defer tools.Close()
	_, err = tools.Call(context.Background(), "perekat_screen_capture", `{not json`)
	if err == nil || !strings.Contains(err.Error(), "not JSON") {
		t.Fatalf("error = %v", err)
	}
}

// recordingTools remembers what it was asked.
type recordingTools struct {
	tools []llm.Tool
	calls []string
}

func (r *recordingTools) Tools(context.Context) ([]llm.Tool, error) { return r.tools, nil }
func (r *recordingTools) Call(_ context.Context, _ string, arguments string) (llm.ToolResult, error) {
	r.calls = append(r.calls, arguments)
	return llm.ToolResult{}, nil
}

func TestWithDevice(t *testing.T) {
	base := &recordingTools{tools: []llm.Tool{
		{Name: "perekat_screen_capture", Schema: `{"type":"object","properties":{"device":{"type":"string"},"maxWidth":{"type":"integer"}}}`},
		{Name: "perekat_devices_list", Schema: `{"type":"object","properties":{}}`},
	}}
	tools := WithDevice(base, "tablet")
	if _, err := tools.Tools(context.Background()); err != nil {
		t.Fatal(err)
	}
	tools.Call(context.Background(), "perekat_screen_capture", `{"maxWidth":100}`)
	tools.Call(context.Background(), "perekat_devices_list", `{}`)
	tools.Call(context.Background(), "perekat_screen_capture", `{"device":"phone"}`)

	want := []map[string]any{
		{"device": "tablet", "maxWidth": float64(100)},
		{},
		{"device": "phone"},
	}
	if len(base.calls) != len(want) {
		t.Fatalf("calls = %v", base.calls)
	}
	for i, raw := range base.calls {
		var got map[string]any
		if err := json.Unmarshal([]byte(raw), &got); err != nil {
			t.Fatalf("call %d = %q: %v", i, raw, err)
		}
		if len(got) != len(want[i]) {
			t.Errorf("call %d = %v, want %v", i, got, want[i])
			continue
		}
		for k, v := range want[i] {
			if got[k] != v {
				t.Errorf("call %d[%s] = %v, want %v", i, k, got[k], v)
			}
		}
	}
}

func TestWithDeviceNoDevice(t *testing.T) {
	base := &recordingTools{}
	if WithDevice(base, "") != llm.ToolRunner(base) {
		t.Error("an empty device changed the tools")
	}
	if WithDevice(nil, "tablet") != nil {
		t.Error("wrapping nil did not stay nil")
	}
}

func TestWithDeviceBrokenSchema(t *testing.T) {
	if schemaHasDevice("not json") {
		t.Error("a broken schema was read as having a device")
	}
	if got := withDeviceArg("not json", "tablet"); got != "not json" {
		t.Errorf("broken arguments changed to %q", got)
	}
}
