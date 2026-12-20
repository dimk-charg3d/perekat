package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/charg3d/perekat/internal/agentpolicy"
	"github.com/charg3d/perekat/internal/compute"
	"github.com/charg3d/perekat/internal/core"
	"github.com/charg3d/perekat/internal/identity"
	"github.com/charg3d/perekat/internal/ipc"
	"github.com/charg3d/perekat/internal/link"
	"github.com/charg3d/perekat/internal/protocol"
	"github.com/charg3d/perekat/internal/trust"
)

type fakeDaemon struct {
	devices  []Device
	listing  Listing
	chunk    Chunk
	entries  []Entry
	clips    []Clip
	commands []Command
	recipes  []compute.Info
	task     compute.Task
	logs     []byte
	more     bool
	png      []byte
	err      error
	audit    []agentpolicy.AuditEntry
	// screenBlock makes Screen wait for the context, for cancellation tests;
	// screenStarted is pinged when it begins.
	screenBlock   bool
	screenStarted chan struct{}
	decision      agentpolicy.Decision
	// auth, when set, is the real policy the tool asks, such as a Broker.
	auth func(context.Context, agentpolicy.Request) (agentpolicy.Result, error)

	gotDevice     string
	gesture       ipc.DeviceGesture
	gotMaxBytes   int64
	gotOffset     int64
	gotLimit      int
	gotListOffset int
	lastRequest   agentpolicy.Request
	wrote         []byte
	wroteAppend   bool
	transfers     int
	ran           string
}

func (f *fakeDaemon) Authorize(ctx context.Context, req agentpolicy.Request) (agentpolicy.Result, error) {
	f.lastRequest = req
	if f.auth != nil {
		return f.auth(ctx, req)
	}
	d := f.decision
	if d == "" {
		d = agentpolicy.Allow
	}
	return agentpolicy.Result{Decision: d}, f.err
}

func (f *fakeDaemon) Devices(context.Context) ([]Device, error) { return f.devices, f.err }

func (f *fakeDaemon) List(_ context.Context, _, _ string, offset, limit int) (Listing, error) {
	f.gotListOffset, f.gotLimit = offset, limit
	return f.listing, f.err
}

func (f *fakeDaemon) Read(_ context.Context, _, _ string, offset, maxBytes int64) (Chunk, error) {
	f.gotOffset, f.gotMaxBytes = offset, maxBytes
	return f.chunk, f.err
}

func (f *fakeDaemon) Write(_ context.Context, _, _ string, data []byte, appendTo bool) error {
	f.wrote, f.wroteAppend = data, appendTo
	return f.err
}

func (f *fakeDaemon) Mkdir(context.Context, string, string) error { return f.err }

func (f *fakeDaemon) Move(context.Context, string, string, string) error { return f.err }

func (f *fakeDaemon) Search(_ context.Context, _, _, _ string, limit int) ([]Entry, error) {
	f.gotLimit = limit
	return f.entries, f.err
}

func (f *fakeDaemon) Transfer(context.Context, string, []string, string, string, bool) error {
	f.transfers++
	return f.err
}

func (f *fakeDaemon) Clips(_ context.Context, limit int) ([]Clip, error) {
	f.gotLimit = limit
	return f.clips, f.err
}

func (f *fakeDaemon) SetClip(context.Context, string) error { return f.err }

func (f *fakeDaemon) Notify(context.Context, string, string, string) error { return f.err }

func (f *fakeDaemon) Open(context.Context, string, string) error { return f.err }

func (f *fakeDaemon) Screen(ctx context.Context, device string, maxWidth int, _ int64) ([]byte, error) {
	f.gotDevice, f.gotLimit = device, maxWidth
	if f.screenBlock {
		if f.screenStarted != nil {
			select {
			case f.screenStarted <- struct{}{}:
			default:
			}
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return f.png, f.err
}

func (f *fakeDaemon) Audit(context.Context, int, int) ([]agentpolicy.AuditEntry, error) {
	return f.audit, f.err
}

func (f *fakeDaemon) Commands(context.Context, string) ([]Command, error) {
	return f.commands, f.err
}

func (f *fakeDaemon) Run(_ context.Context, _, command string) error {
	f.ran = command
	return f.err
}

func (f *fakeDaemon) ComputeRecipes(_ context.Context, device string) ([]compute.Info, error) {
	f.gotDevice = device
	return f.recipes, f.err
}

func (f *fakeDaemon) ComputeSubmit(_ context.Context, device string, _ compute.SubmitRequest) (compute.Task, error) {
	f.gotDevice = device
	return f.task, f.err
}

func (f *fakeDaemon) ComputeStatus(_ context.Context, device, _ string) (compute.Task, error) {
	f.gotDevice = device
	return f.task, f.err
}

func (f *fakeDaemon) ComputeLogs(_ context.Context, device, _ string, _ int64, _ int) ([]byte, bool, error) {
	f.gotDevice = device
	return f.logs, f.more, f.err
}

func (f *fakeDaemon) ComputeCancel(_ context.Context, device, _ string) error {
	f.gotDevice = device
	return f.err
}

func (f *fakeDaemon) Gesture(_ context.Context, g ipc.DeviceGesture) error {
	f.gesture = g
	return f.err
}

func (f *fakeDaemon) UITree(_ context.Context, device string) (ipc.UITreeAnswer, error) {
	f.gotDevice = device
	return ipc.UITreeAnswer{Device: device, Format: "json", Tree: json.RawMessage(`{"ok":true}`)}, f.err
}

func TestDevicesList(t *testing.T) {
	f := &fakeDaemon{devices: []Device{{ID: "a", Name: "laptop"}, {ID: "b", Name: "phone"}}}
	_, out, err := New(f).devicesList(context.Background(), nil, noInput{})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Devices) != 2 || out.Devices[1].Name != "phone" {
		t.Fatalf("devices = %+v", out.Devices)
	}
	if f.lastRequest.Tool != "devices_list" || f.lastRequest.Action != agentpolicy.ActionRead {
		t.Fatalf("request = %+v", f.lastRequest)
	}
}

func TestDeviceInfo(t *testing.T) {
	f := &fakeDaemon{devices: []Device{{ID: "a", Name: "Laptop"}}}
	_, d, err := New(f).deviceInfo(context.Background(), nil, deviceIn{Device: "laptop"})
	if err != nil || d.ID != "a" {
		t.Fatalf("d = %+v, err = %v", d, err)
	}
	if _, _, err := New(f).deviceInfo(context.Background(), nil, deviceIn{Device: "nope"}); err == nil {
		t.Fatal("an unknown device was accepted")
	}
}

func TestReadText(t *testing.T) {
	f := &fakeDaemon{chunk: Chunk{Data: []byte("hello"), Truncated: true}}
	_, out, err := New(f).fsRead(context.Background(), nil, readIn{Device: "d", Path: "/a.txt", Offset: 10})
	if err != nil {
		t.Fatal(err)
	}
	if out.Text != "hello" || out.Bytes != 5 || !out.Truncated || out.Note != "" {
		t.Fatalf("out = %+v", out)
	}
	if f.gotOffset != 10 {
		t.Fatalf("offset = %d, want 10", f.gotOffset)
	}
	if out.NextOffset != 15 {
		t.Fatalf("nextOffset = %d, want 15", out.NextOffset)
	}
}

func TestReadBinaryIsNotShown(t *testing.T) {
	f := &fakeDaemon{chunk: Chunk{Data: []byte{0, 1, 2, 0xff}}}
	_, out, err := New(f).fsRead(context.Background(), nil, readIn{Device: "d", Path: "/a.bin"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Text != "" || out.Note == "" || out.Bytes != 4 {
		t.Fatalf("out = %+v", out)
	}
}

func TestReadClampsMaxBytes(t *testing.T) {
	f := &fakeDaemon{}
	s := New(f)
	if _, _, err := s.fsRead(context.Background(), nil, readIn{Device: "d", Path: "/a", MaxBytes: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	if f.gotMaxBytes != maxReadBytes {
		t.Fatalf("maxBytes = %d, want %d", f.gotMaxBytes, maxReadBytes)
	}
	if _, _, err := s.fsRead(context.Background(), nil, readIn{Device: "d", Path: "/a"}); err != nil {
		t.Fatal(err)
	}
	if f.gotMaxBytes != defaultReadBytes {
		t.Fatalf("default maxBytes = %d, want %d", f.gotMaxBytes, defaultReadBytes)
	}
}

func TestListPassesPagination(t *testing.T) {
	f := &fakeDaemon{listing: Listing{Entries: []Entry{{Name: "a"}}}}
	s := New(f)
	if _, _, err := s.fsList(context.Background(), nil, listIn{Device: "d", Path: "/", Offset: 5, Limit: 10000}); err != nil {
		t.Fatal(err)
	}
	if f.gotListOffset != 5 || f.gotLimit != maxListLimit {
		t.Fatalf("offset = %d, limit = %d", f.gotListOffset, f.gotLimit)
	}
}

func TestSearchClampsLimit(t *testing.T) {
	f := &fakeDaemon{entries: []Entry{{Name: "x"}}}
	s := New(f)
	if _, _, err := s.fsSearch(context.Background(), nil, searchIn{Device: "d", Path: "/", Query: "x", Limit: 10000}); err != nil {
		t.Fatal(err)
	}
	if f.gotLimit != maxSearchLimit {
		t.Fatalf("limit = %d, want %d", f.gotLimit, maxSearchLimit)
	}
	if _, _, err := s.fsSearch(context.Background(), nil, searchIn{Device: "d", Path: "/", Query: "x"}); err != nil {
		t.Fatal(err)
	}
	if f.gotLimit != defaultSearchLimit {
		t.Fatalf("default limit = %d, want %d", f.gotLimit, defaultSearchLimit)
	}
}

func TestClipsClampLimit(t *testing.T) {
	f := &fakeDaemon{clips: []Clip{{Text: "secret"}}}
	s := New(f)
	if _, _, err := s.clipboardHistory(context.Background(), nil, clipsIn{Limit: 10000}); err != nil {
		t.Fatal(err)
	}
	if f.gotLimit != maxClipsLimit {
		t.Fatalf("limit = %d, want %d", f.gotLimit, maxClipsLimit)
	}
	if _, _, err := s.clipboardHistory(context.Background(), nil, clipsIn{}); err != nil {
		t.Fatal(err)
	}
	if f.gotLimit != defaultClipsLimit {
		t.Fatalf("default limit = %d, want %d", f.gotLimit, defaultClipsLimit)
	}
}

func TestDaemonErrorIsToolError(t *testing.T) {
	f := &fakeDaemon{err: errors.New("daemon is not running")}
	_, _, err := New(f).devicesList(context.Background(), nil, noInput{})
	if err == nil || !strings.Contains(err.Error(), "daemon is not running") {
		t.Fatalf("err = %v", err)
	}
}

func TestDeniedToolDoesNotAct(t *testing.T) {
	f := &fakeDaemon{decision: agentpolicy.Deny}
	_, _, err := New(f).fsWrite(context.Background(), nil, writeIn{Device: "d", Path: "/a", Text: "x"})
	if err == nil {
		t.Fatal("a denied write succeeded")
	}
	if f.wrote != nil {
		t.Fatalf("wrote %q despite the denial", f.wrote)
	}
	if f.lastRequest.Tool != "fs_write" || f.lastRequest.Action != agentpolicy.ActionWrite {
		t.Fatalf("request = %+v", f.lastRequest)
	}
}

func TestWritePassesDataAndAppend(t *testing.T) {
	f := &fakeDaemon{}
	_, out, err := New(f).fsWrite(context.Background(), nil, writeIn{Device: "d", Path: "/a", Text: "hello", Append: true})
	if err != nil {
		t.Fatal(err)
	}
	if string(f.wrote) != "hello" || !f.wroteAppend || out.Bytes != 5 {
		t.Fatalf("wrote %q append %v out %+v", f.wrote, f.wroteAppend, out)
	}
}

func TestWriteBase64AndLimits(t *testing.T) {
	f := &fakeDaemon{}
	if _, _, err := New(f).fsWrite(context.Background(), nil, writeIn{Device: "d", Path: "/a", Text: "aGVsbG8=", Encoding: "base64"}); err != nil {
		t.Fatal(err)
	}
	if string(f.wrote) != "hello" {
		t.Fatalf("wrote %q", f.wrote)
	}
	if _, _, err := New(f).fsWrite(context.Background(), nil, writeIn{Device: "d", Path: "/a", Text: "x", Encoding: "rot13"}); err == nil {
		t.Fatal("an unknown encoding was accepted")
	}
	if _, _, err := New(f).fsWrite(context.Background(), nil, writeIn{Device: "d", Path: "/a", Text: strings.Repeat("x", maxReadBytes+1)}); err == nil {
		t.Fatal("an oversized write was accepted")
	}
}

func TestTransferAuthorizesEveryPath(t *testing.T) {
	f := &fakeDaemon{}
	_, _, err := New(f).fsTransfer(context.Background(), nil, transferIn{
		From: "a", To: "b", Paths: []string{"/one", "/two"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if f.transfers != 1 {
		t.Fatalf("transfers = %d", f.transfers)
	}
}

func TestClipboardGetSkipsSensitive(t *testing.T) {
	f := &fakeDaemon{clips: []Clip{
		{Text: "password=hunter2"},
		{Text: "-----BEGIN RSA PRIVATE KEY-----"},
		{Text: "hello world"},
	}}
	_, out, err := New(f).clipboardGet(context.Background(), nil, noInput{})
	if err != nil {
		t.Fatal(err)
	}
	if !out.Found || out.Text != "hello world" {
		t.Fatalf("out = %+v", out)
	}
	f.clips = []Clip{{Text: "token: abc"}}
	_, out, _ = New(f).clipboardGet(context.Background(), nil, noInput{})
	if out.Found {
		t.Fatalf("a sensitive clip was returned: %+v", out)
	}
}

func TestAuthorizeResolvesDevices(t *testing.T) {
	root := t.TempDir()
	broker := agentpolicy.New(agentpolicy.Config{
		Profile: agentpolicy.ProfileReadOnly,
		Roots:   []string{root},
		Paired:  func(id string) bool { return id == "d1" },
	})
	f := &fakeDaemon{
		devices: []Device{{ID: "d1", Name: "Laptop"}},
		auth:    broker.AuthorizeResult,
	}
	s := New(f)
	file := filepath.Join(root, "a.txt")

	// A name stands for its device: the tools document "the device id or name".
	if _, _, err := s.fsRead(context.Background(), nil, readIn{Device: "Laptop", Path: file}); err != nil {
		t.Fatalf("a device name was not authorized: %v", err)
	}
	if f.lastRequest.DeviceID != "d1" {
		t.Fatalf("device id = %q, want d1", f.lastRequest.DeviceID)
	}
	// This device itself is not in the trust store; it is the broker's own.
	if _, _, err := s.fsRead(context.Background(), nil, readIn{Device: "self", Path: file}); err != nil {
		t.Fatalf("this device was not authorized: %v", err)
	}
	if f.lastRequest.DeviceID != "" {
		t.Fatalf("device id = %q, want empty for this device", f.lastRequest.DeviceID)
	}
	// An unknown name stays denied.
	if _, _, err := s.fsRead(context.Background(), nil, readIn{Device: "Ghost", Path: file}); err == nil {
		t.Fatal("an unknown device was authorized")
	}
	// Two devices with one name cannot be told apart: deny.
	f.devices = []Device{{ID: "d1", Name: "Same"}, {ID: "d2", Name: "Same"}}
	if _, _, err := s.fsRead(context.Background(), nil, readIn{Device: "Same", Path: file}); err == nil {
		t.Fatal("an ambiguous device name was authorized")
	}
}

func TestClipboardHistorySkipsSensitive(t *testing.T) {
	f := &fakeDaemon{clips: []Clip{
		{Text: "password=hunter2"},
		{Text: "-----BEGIN OPENSSH PRIVATE KEY-----"},
		{Text: "hello world"},
	}}
	_, out, err := New(f).clipboardHistory(context.Background(), nil, clipsIn{})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Clips) != 1 || out.Clips[0].Text != "hello world" {
		t.Fatalf("history = %+v, want only the non-sensitive entry", out.Clips)
	}
}

// startLocalAPI runs the daemon's local API on a socket in a temporary
// directory and returns a client for it.
func startLocalAPI(t *testing.T) *ipc.Client {
	t.Helper()
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	const deviceID = "test_device_0123456789abcdef01234567"
	cert, err := identity.LoadOrCreateCert(t.TempDir(), deviceID)
	if err != nil {
		t.Fatal(err)
	}
	store, err := trust.Open(filepath.Join(t.TempDir(), "paired.json"))
	if err != nil {
		t.Fatal(err)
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
		t.Fatal(err)
	}
	t.Cleanup(c.Close)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- ipc.Serve(ctx, c) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	api, err := ipc.NewClient()
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := api.Self(); err == nil {
			return api
		}
		if time.Now().After(deadline) {
			t.Fatal("the local API did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestClientMoveRenamesAFile(t *testing.T) {
	cl := NewClient(startLocalAPI(t))
	dir := t.TempDir()
	from := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(from, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	to := filepath.Join(dir, "b.txt")
	if err := cl.Move(context.Background(), "self", from, to); err != nil {
		t.Fatalf("renaming through Move: %v", err)
	}
	if _, err := os.Stat(to); err != nil {
		t.Fatalf("the file is not at its new name: %v", err)
	}
}

func TestClientMoveIntoAFolder(t *testing.T) {
	cl := NewClient(startLocalAPI(t))
	dir := t.TempDir()
	from := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(from, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := cl.Move(context.Background(), "self", from, sub); err != nil {
		t.Fatalf("moving into a folder: %v", err)
	}
	if _, err := os.Stat(filepath.Join(sub, "a.txt")); err != nil {
		t.Fatalf("the file did not arrive in the folder: %v", err)
	}
}

func TestCommandRun(t *testing.T) {
	f := &fakeDaemon{}
	if _, _, err := New(f).commandRun(context.Background(), nil, runIn{Device: "d", Command: "lock"}); err != nil {
		t.Fatal(err)
	}
	if f.ran != "lock" {
		t.Fatalf("ran = %q", f.ran)
	}
}

func TestComputeTools(t *testing.T) {
	f := &fakeDaemon{
		recipes: []compute.Info{{Name: "go-test"}},
		task:    compute.Task{ID: "t_1", State: compute.StateRunning},
		logs:    []byte("out"),
		more:    true,
	}
	s := New(f)
	if _, list, err := s.computeRecipes(context.Background(), nil, recipesIn{}); err != nil || len(list) != 1 {
		t.Fatalf("recipes = %+v, err %v", list, err)
	}
	if _, task, err := s.computeSubmit(context.Background(), nil, submitIn{Recipe: "go-test"}); err != nil || task.ID != "t_1" {
		t.Fatalf("task = %+v, err %v", task, err)
	}
	if _, out, err := s.computeLogs(context.Background(), nil, logsIn{ID: "t_1", Offset: 4}); err != nil || out.NextOffset != 7 || !out.More {
		t.Fatalf("logs = %+v, err %v", out, err)
	}
	if _, _, err := s.computeCancel(context.Background(), nil, taskIn{ID: "t_1"}); err != nil {
		t.Fatal(err)
	}
}

func TestScreenCaptureIsBounded(t *testing.T) {
	f := &fakeDaemon{png: testPNG(t, 200, 100)}
	res, out, err := New(f).screenCapture(context.Background(), nil, captureIn{MaxWidth: 50, MaxHeight: 50})
	if err != nil {
		t.Fatal(err)
	}
	if out.Width > 50 || out.Height > 50 {
		t.Fatalf("out = %+v", out)
	}
	if res == nil || len(res.Content) != 1 {
		t.Fatalf("result = %+v", res)
	}
	img, ok := res.Content[0].(*sdk.ImageContent)
	if !ok || img.MIMEType != "image/png" || len(img.Data) == 0 {
		t.Fatalf("content = %#v", res.Content[0])
	}
}

func testPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 100, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestScreenCaptureSendsDeviceAndWidth(t *testing.T) {
	f := &fakeDaemon{png: testPNG(t, 200, 100)}
	if _, _, err := New(f).screenCapture(context.Background(), nil, captureIn{Device: "tablet", MaxWidth: 40}); err != nil {
		t.Fatal(err)
	}
	if f.gotDevice != "tablet" || f.gotLimit != 40 {
		t.Fatalf("daemon saw device %q width %d", f.gotDevice, f.gotLimit)
	}
}

func TestComputeToolsNameTheDevice(t *testing.T) {
	f := &fakeDaemon{recipes: []compute.Info{{Name: "go-test"}}, task: compute.Task{ID: "t_1"}}
	s := New(f)
	if _, _, err := s.computeRecipes(context.Background(), nil, recipesIn{Device: "tablet"}); err != nil {
		t.Fatal(err)
	}
	if f.gotDevice != "tablet" {
		t.Fatalf("recipes device = %q", f.gotDevice)
	}
	if _, _, err := s.computeSubmit(context.Background(), nil, submitIn{Device: "tablet", Recipe: "go-test"}); err != nil {
		t.Fatal(err)
	}
	if f.gotDevice != "tablet" || f.lastRequest.DeviceID != "tablet" {
		t.Fatalf("submit device = %q, policy device = %q", f.gotDevice, f.lastRequest.DeviceID)
	}
}

func TestDeviceGestureTool(t *testing.T) {
	f := &fakeDaemon{}
	if _, _, err := New(f).deviceGesture(context.Background(), nil, gestureIn{
		Device: "adb:abc", Op: "swipe", X: 1, Y: 2, X2: 3, Y2: 4, DurationMs: 100,
	}); err != nil {
		t.Fatal(err)
	}
	if f.gesture.Device != "adb:abc" || f.gesture.Op != "swipe" || f.gesture.X2 != 3 || f.gesture.DurationMs != 100 {
		t.Fatalf("gesture = %+v", f.gesture)
	}
	for _, in := range []gestureIn{{Op: "tap"}, {Device: "self", Op: "tap"}} {
		if _, _, err := New(f).deviceGesture(context.Background(), nil, in); err == nil {
			t.Fatalf("gesture %+v was accepted", in)
		}
	}
}

func TestDeviceUITreeTool(t *testing.T) {
	f := &fakeDaemon{}
	_, out, err := New(f).deviceUITree(context.Background(), nil, uiTreeIn{Device: "tablet"})
	if err != nil {
		t.Fatal(err)
	}
	if f.gotDevice != "tablet" || out.Device != "tablet" || out.Format != "json" || out.Tree != `{"ok":true}` {
		t.Fatalf("out = %+v, device = %q", out, f.gotDevice)
	}
	if _, _, err := New(f).deviceUITree(context.Background(), nil, uiTreeIn{}); err == nil {
		t.Fatal("an empty device was accepted")
	}
}
