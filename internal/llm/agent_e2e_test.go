package llm_test

// The full "check the tablet" path: a local VLM asks for a screenshot, the MCP
// tool opens a real screen.v1 stream to a mock tablet, the picture goes back to
// the model, the model asks for a swipe, the agent policy asks a person, and
// the gesture travels over input.v1 while every decision lands in audit.jsonl.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/agentpolicy"
	"github.com/charg3d/perekat/internal/app"
	"github.com/charg3d/perekat/internal/compute"
	"github.com/charg3d/perekat/internal/core"
	"github.com/charg3d/perekat/internal/event"
	"github.com/charg3d/perekat/internal/ipc"
	"github.com/charg3d/perekat/internal/llm"
	"github.com/charg3d/perekat/internal/mcp"
	"github.com/charg3d/perekat/internal/protocol"
	"github.com/charg3d/perekat/internal/stream"
)

// pipeLink is one end of an in-memory packet pipe between two stream muxes.
type pipeLink struct {
	in   chan protocol.Packet
	done chan struct{}
	once *sync.Once
	peer *pipeLink

	mu       sync.Mutex
	deadline time.Time
}

func newPipePair() (*pipeLink, *pipeLink) {
	done := make(chan struct{})
	once := &sync.Once{}
	a := &pipeLink{in: make(chan protocol.Packet, 256), done: done, once: once}
	b := &pipeLink{in: make(chan protocol.Packet, 256), done: done, once: once}
	a.peer, b.peer = b, a
	return a, b
}

func (l *pipeLink) Send(p protocol.Packet) error {
	select {
	case <-l.done:
		return errors.New("link closed")
	default:
	}
	select {
	case l.peer.in <- p:
		return nil
	case <-l.done:
		return errors.New("link closed")
	}
}

func (l *pipeLink) Receive() (protocol.Packet, error) {
	select {
	case p := <-l.in:
		return p, nil
	case <-l.done:
		return protocol.Packet{}, errors.New("link closed")
	}
}

func (l *pipeLink) Done() <-chan struct{} { return l.done }

func (l *pipeLink) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *pipeLink) SetWriteDeadline(t time.Time) error {
	l.mu.Lock()
	l.deadline = t
	l.mu.Unlock()
	return nil
}

// tinyPNG is a small valid picture the mock tablet screen returns.
func tinyPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 8, 4))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// errUnused marks a daemon method the end-to-end path must not reach.
var errUnused = errors.New("not used by the end-to-end test")

// mockDaemon is the MCP daemon: its screen and gesture reach a mock tablet
// over real screen.v1 and input.v1 streams, and its policy is a real broker.
type mockDaemon struct {
	tablet    mcp.Device
	laptopMux *stream.Mux
	broker    *agentpolicy.Broker

	mu         sync.Mutex
	screenInfo core.ScreenInfo
	gesture    core.InputRequest
}

func (d *mockDaemon) Devices(context.Context) ([]mcp.Device, error) {
	return []mcp.Device{d.tablet}, nil
}

func (d *mockDaemon) Screen(ctx context.Context, device string, maxWidth int, maxBytes int64) ([]byte, error) {
	if device != d.tablet.ID && !strings.EqualFold(device, d.tablet.Name) {
		return nil, fmt.Errorf("screen: no device %q", device)
	}
	s, err := d.laptopMux.Open(ctx, stream.OpenOptions{Service: "screen.v1"})
	if err != nil {
		return nil, err
	}
	defer s.Close()
	info, data, err := core.RequestScreen(ctx, s, core.ScreenOptions{MaxWidth: maxWidth, MaxBytes: int(maxBytes), Format: "png"})
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	d.screenInfo = info
	d.mu.Unlock()
	return data, nil
}

func (d *mockDaemon) Gesture(ctx context.Context, g ipc.DeviceGesture) error {
	// Resolve the name to the id the trust store knows, as a daemon does.
	deviceID := g.Device
	if strings.EqualFold(deviceID, d.tablet.Name) {
		deviceID = d.tablet.ID
	}
	res, err := d.broker.AuthorizeResult(ctx, agentpolicy.Request{
		DeviceID: deviceID, Tool: "device_gesture", Action: agentpolicy.ActionExecute,
		Summary: fmt.Sprintf("%s on %s", g.Op, d.tablet.Name),
	})
	if err != nil {
		return err
	}
	if res.Decision != agentpolicy.Allow {
		return fmt.Errorf("gesture was not allowed: %s", res.Decision)
	}
	req := core.InputRequest{X: g.X, Y: g.Y, X2: g.X2, Y2: g.Y2, DurationMs: g.DurationMs, Key: g.Key, Text: g.Text}
	switch g.Op {
	case "tap":
		req.Op = core.InputTap
	case "swipe":
		req.Op = core.InputSwipe
	case "key":
		req.Op = core.InputKey
	case "text":
		req.Op = core.InputText
	default:
		return fmt.Errorf("unknown gesture %q", g.Op)
	}
	s, err := d.laptopMux.Open(ctx, stream.OpenOptions{Service: "input.v1"})
	if err != nil {
		return err
	}
	defer s.Close()
	if _, err := core.RequestInput(ctx, s, req); err != nil {
		return err
	}
	d.mu.Lock()
	d.gesture = req
	d.mu.Unlock()
	return nil
}

func (d *mockDaemon) Authorize(ctx context.Context, req agentpolicy.Request) (agentpolicy.Result, error) {
	return d.broker.AuthorizeResult(ctx, req)
}

func (d *mockDaemon) UITree(context.Context, string) (ipc.UITreeAnswer, error) {
	return ipc.UITreeAnswer{}, errUnused
}

func (d *mockDaemon) List(context.Context, string, string, int, int) (mcp.Listing, error) {
	return mcp.Listing{}, errUnused
}

func (d *mockDaemon) Read(context.Context, string, string, int64, int64) (mcp.Chunk, error) {
	return mcp.Chunk{}, errUnused
}

func (d *mockDaemon) Write(context.Context, string, string, []byte, bool) error { return errUnused }

func (d *mockDaemon) Mkdir(context.Context, string, string) error { return errUnused }

func (d *mockDaemon) Move(context.Context, string, string, string) error { return errUnused }

func (d *mockDaemon) Search(context.Context, string, string, string, int) ([]mcp.Entry, error) {
	return nil, errUnused
}

func (d *mockDaemon) Transfer(context.Context, string, []string, string, string, bool) error {
	return errUnused
}

func (d *mockDaemon) Clips(context.Context, int) ([]mcp.Clip, error) { return nil, errUnused }

func (d *mockDaemon) SetClip(context.Context, string) error { return errUnused }

func (d *mockDaemon) Notify(context.Context, string, string, string) error { return errUnused }

func (d *mockDaemon) Open(context.Context, string, string) error { return errUnused }

func (d *mockDaemon) Commands(context.Context, string) ([]mcp.Command, error) {
	return nil, errUnused
}

func (d *mockDaemon) Run(context.Context, string, string) error { return errUnused }

func (d *mockDaemon) ComputeRecipes(context.Context, string) ([]compute.Info, error) {
	return nil, errUnused
}

func (d *mockDaemon) ComputeSubmit(context.Context, string, compute.SubmitRequest) (compute.Task, error) {
	return compute.Task{}, errUnused
}

func (d *mockDaemon) ComputeStatus(context.Context, string, string) (compute.Task, error) {
	return compute.Task{}, errUnused
}

func (d *mockDaemon) ComputeLogs(context.Context, string, string, int64, int) ([]byte, bool, error) {
	return nil, false, errUnused
}

func (d *mockDaemon) ComputeCancel(context.Context, string, string) error { return errUnused }

func (d *mockDaemon) Audit(context.Context, int, int) ([]agentpolicy.AuditEntry, error) {
	return nil, errUnused
}

// vlmRequest is the part of the OpenAI request the mock model reads.
type vlmRequest struct {
	Messages []struct {
		Role      string          `json:"role"`
		Content   json.RawMessage `json:"content"`
		ToolCalls []struct {
			ID       string `json:"id"`
			Function struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			} `json:"function"`
		} `json:"tool_calls"`
	} `json:"messages"`
	Tools []struct {
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	} `json:"tools"`
}

// mockVLM is a scripted vision model: screenshot, describe and swipe, answer.
type mockVLM struct {
	mu          sync.Mutex
	calls       int
	toolNames   []string
	calledTools []string
	seenCalls   map[string]bool
	sawImage    bool
}

func (v *mockVLM) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/v1/chat/completions" {
		http.NotFound(w, r)
		return
	}
	var req vlmRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	v.calls++
	toolMsgs := 0
	lastTool := ""
	for _, m := range req.Messages {
		if m.Role == "tool" {
			toolMsgs++
			_ = json.Unmarshal(m.Content, &lastTool)
		}
		for _, call := range m.ToolCalls {
			if v.seenCalls == nil {
				v.seenCalls = map[string]bool{}
			}
			key := call.ID + "\x00" + call.Function.Name + "\x00" + call.Function.Arguments
			if !v.seenCalls[key] {
				v.seenCalls[key] = true
				v.calledTools = append(v.calledTools, call.Function.Name)
			}
		}
		if bytes.Contains(m.Content, []byte(`"image_url"`)) {
			v.sawImage = true
		}
	}
	_ = lastTool
	for _, tool := range req.Tools {
		v.toolNames = append(v.toolNames, tool.Function.Name)
	}

	// The answer streams as SSE, as a local server does when asked for it.
	var chunks []string
	switch toolMsgs {
	case 0:
		chunks = []string{
			`{"model":"mock-vlm","choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_screen","type":"function","function":{"name":"perekat_screen_capture","arguments":"{\"device\":\"tablet\"}"}}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		}
	case 1:
		chunks = []string{
			`{"model":"mock-vlm","choices":[{"delta":{"content":"На планшете открыт экран настроек."}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_gesture","type":"function","function":{"name":"perekat_device_gesture","arguments":"{\"device\":\"tablet\",\"op\":\"swipe\",\"x\":100,\"y\":200,\"x2\":100,\"y2\":600,\"durationMs\":250}"}}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		}
	default:
		chunks = []string{
			`{"model":"mock-vlm","choices":[{"delta":{"content":"Проверил планшет: "}}]}`,
			`{"choices":[{"delta":{"content":"на экране настройки, я пролистал его вниз."}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`,
		}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	flusher, _ := w.(http.Flusher)
	for _, chunk := range chunks {
		fmt.Fprintf(w, "data: %s\n\n", chunk)
		if flusher != nil {
			flusher.Flush()
		}
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
}

// approvalLog collects the approvals a person was asked about.
type approvalLog struct {
	mu    sync.Mutex
	items []agentpolicy.Approval
}

func (l *approvalLog) add(a agentpolicy.Approval) {
	l.mu.Lock()
	l.items = append(l.items, a)
	l.mu.Unlock()
}

func (l *approvalLog) all() []agentpolicy.Approval {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]agentpolicy.Approval(nil), l.items...)
}

// approveAll answers every approval that appears, as a person at the window
// would, and records what was asked.
func approveAll(t *testing.T, broker *agentpolicy.Broker) *approvalLog {
	t.Helper()
	log := &approvalLog{}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		seen := map[string]bool{}
		for {
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond):
			}
			for _, a := range broker.Pending() {
				if seen[a.ID] {
					continue
				}
				seen[a.ID] = true
				log.add(a)
				if err := broker.Decide(a.ID, agentpolicy.AllowOnce); err != nil {
					t.Errorf("deciding approval %s: %v", a.ID, err)
				}
			}
		}
	}()
	t.Cleanup(func() {
		close(stop)
		<-done
	})
	return log
}

func TestE2ECheckTablet(t *testing.T) {
	root := t.TempDir()
	auditPath := filepath.Join(t.TempDir(), "audit.jsonl")
	audit, err := agentpolicy.OpenAudit(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	defer audit.Close()
	broker := agentpolicy.New(agentpolicy.Config{
		Profile: agentpolicy.ProfileInteractive,
		Roots:   []string{root},
		Bus:     event.New(),
		Audit:   audit,
		Paired:  func(id string) bool { return id == "tablet-1" },
	})
	asked := approveAll(t, broker)

	// The mock tablet: real stream muxes on both sides of an in-memory pipe.
	la, lb := newPipePair()
	laptopMux, err := stream.New(stream.Config{
		Link: la,
		Self: protocol.Identity{DeviceID: "laptop-device"},
		Peer: protocol.Identity{DeviceID: "tablet-device"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer laptopMux.Close()
	tabletMux, err := stream.New(stream.Config{
		Link: lb,
		Self: protocol.Identity{DeviceID: "tablet-device"},
		Peer: protocol.Identity{DeviceID: "laptop-device"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer tabletMux.Close()

	picture := tinyPNG(t)
	if err := tabletMux.Handle("screen.v1", core.ScreenHandler(nil, func(context.Context) ([]byte, error) {
		return picture, nil
	})); err != nil {
		t.Fatal(err)
	}
	received := make(chan core.InputRequest, 1)
	if err := tabletMux.Handle("input.v1", core.InputHandler(
		func(context.Context, core.InputRequest) error { return nil },
		func(_ context.Context, req core.InputRequest) (json.RawMessage, error) {
			received <- req
			return nil, nil
		},
	)); err != nil {
		t.Fatal(err)
	}

	daemon := &mockDaemon{
		tablet:    mcp.Device{ID: "tablet-1", Name: "Tablet", Type: "tablet", Connected: true, Paired: true},
		laptopMux: laptopMux,
		broker:    broker,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	addr, token, stop, err := app.ServeMCP(ctx, daemon, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	tools, err := app.ConnectMCP(ctx, "http://"+addr+"/mcp", token)
	if err != nil {
		t.Fatal(err)
	}
	defer tools.Close()

	vlm := &mockVLM{}
	server := httptest.NewServer(vlm)
	defer server.Close()
	provider, err := llm.NewOpenAI(server.URL, llm.Options{Timeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}

	var streamed strings.Builder
	agent := &llm.Agent{
		Provider: provider,
		Model:    "mock-vlm",
		Tools:    tools,
		OnText:   func(s string) { streamed.WriteString(s) },
	}
	answer, err := agent.Ask(ctx, "чекни планшет")
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	if !strings.Contains(answer, "настройки") {
		t.Fatalf("answer = %q", answer)
	}
	if !strings.Contains(streamed.String(), "настройки") {
		t.Fatalf("the streamed text %q does not carry the answer", streamed.String())
	}

	// The screenshot came through screen.v1 and reached the model.
	daemon.mu.Lock()
	info := daemon.screenInfo
	gesture := daemon.gesture
	daemon.mu.Unlock()
	if info.Width != 8 || info.Height != 4 || info.Bytes == 0 {
		t.Fatalf("screen.v1 answer = %+v", info)
	}
	vlm.mu.Lock()
	sawImage, calledTools, toolNames := vlm.sawImage, append([]string(nil), vlm.calledTools...), append([]string(nil), vlm.toolNames...)
	vlm.mu.Unlock()
	if !sawImage {
		t.Fatal("the model never received the picture")
	}
	wantCalls := []string{"perekat_screen_capture", "perekat_device_gesture"}
	if strings.Join(calledTools, ",") != strings.Join(wantCalls, ",") {
		t.Fatalf("the model called %v, want %v", calledTools, wantCalls)
	}
	for _, want := range []string{"perekat_screen_capture", "perekat_device_gesture"} {
		found := false
		for _, name := range toolNames {
			if name == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("the model was not offered %s; tools = %v", want, toolNames)
		}
	}

	// The swipe went over input.v1 after an approval.
	if gesture.Op != core.InputSwipe || gesture.X != 100 || gesture.Y2 != 600 || gesture.DurationMs != 250 {
		t.Fatalf("gesture = %+v", gesture)
	}
	select {
	case got := <-received:
		if got.Op != core.InputSwipe || got.X2 != 100 || got.Y2 != 600 {
			t.Fatalf("tablet received %+v", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("input.v1 did not receive the swipe")
	}

	// A person was asked, and the question named the gesture.
	found := false
	for _, a := range asked.all() {
		if a.Request.Tool == "device_gesture" {
			found = true
			if a.Request.Action != agentpolicy.ActionExecute || a.Request.DeviceID != "tablet-1" {
				t.Fatalf("gesture approval = %+v", a)
			}
		}
	}
	if !found {
		t.Fatalf("no gesture approval was asked; asked = %+v", asked.all())
	}

	// Every decision is in the audit log, one JSON object per line.
	file, err := os.Open(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	seen := map[string]string{}
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		var entry agentpolicy.AuditEntry
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			t.Fatalf("audit line %q: %v", scanner.Text(), err)
		}
		seen[entry.Tool] = entry.Decision
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if seen["screen_capture"] != "allow" {
		t.Fatalf("screen capture was not audited: %+v", seen)
	}
	if seen["device_gesture"] != "allow" {
		t.Fatalf("gesture was not audited: %+v", seen)
	}
}
