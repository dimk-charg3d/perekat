package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/charg3d/perekat/internal/agentpolicy"
	"github.com/charg3d/perekat/internal/compute"
)

// startSession connects an in-memory MCP client named name to the server and
// returns the session. The server lives until the test ends.
func startSession(t *testing.T, s *Server, name string, options ...*sdk.ClientOptions) *sdk.ClientSession {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	serverTransport, clientTransport := sdk.NewInMemoryTransports()
	done := make(chan error, 1)
	go func() { done <- s.sdk.Run(ctx, serverTransport) }()

	var opts *sdk.ClientOptions
	if len(options) > 0 {
		opts = options[0]
	}
	client := sdk.NewClient(&sdk.Implementation{Name: name, Version: "1"}, opts)
	// 2025-11-25 keeps server-initiated elicitation legal; the 2026 revision
	// replaces it with multi round-trip input requests.
	session, err := client.Connect(ctx, clientTransport, &sdk.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
	if err != nil {
		cancel()
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() {
		session.Close()
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("the server did not stop")
		}
	})
	return session
}

func callTool(t *testing.T, session *sdk.ClientSession, name string, args map[string]any) *sdk.CallToolResult {
	t.Helper()
	res, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("call %s: %v", name, err)
	}
	return res
}

func resultText(res *sdk.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*sdk.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func structured(t *testing.T, res *sdk.CallToolResult) map[string]any {
	t.Helper()
	if res.StructuredContent == nil {
		t.Fatal("no structuredContent")
	}
	data, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("structuredContent is not an object: %v", err)
	}
	return out
}

// The key tools declare an output schema and answer with structuredContent.
func TestStructuredOutput(t *testing.T) {
	f := &fakeDaemon{
		devices: []Device{{ID: "d1", Name: "laptop"}},
		listing: Listing{Path: "/", Entries: []Entry{{Name: "a.txt"}}},
		png:     testPNG(t, 20, 10),
		task:    compute.Task{ID: "t_1", State: compute.StateRunning},
	}
	session := startSession(t, New(f), "structured")

	tools, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{
		"perekat_devices_list": false, "perekat_screen_capture": false,
		"perekat_device_ui_tree": false, "perekat_device_gesture": false,
		"perekat_compute_status": false, "perekat_fs_list": false,
	}
	for _, tool := range tools.Tools {
		if _, ok := want[tool.Name]; ok {
			if tool.OutputSchema == nil {
				t.Errorf("%s has no outputSchema", tool.Name)
			}
			want[tool.Name] = true
		}
	}
	for name, ok := range want {
		if !ok {
			t.Errorf("%s is not registered", name)
		}
	}

	if out := structured(t, callTool(t, session, "perekat_devices_list", nil)); out["devices"] == nil {
		t.Fatalf("devices structuredContent = %v", out)
	}
	if out := structured(t, callTool(t, session, "perekat_fs_list", map[string]any{"device": "d1", "path": "/"})); out["path"] != "/" {
		t.Fatalf("fs structuredContent = %v", out)
	}
	if out := structured(t, callTool(t, session, "perekat_device_gesture", map[string]any{"device": "adb:abc", "op": "tap", "x": 1, "y": 2})); out["done"] != true {
		t.Fatalf("gesture structuredContent = %v", out)
	}
	if out := structured(t, callTool(t, session, "perekat_device_ui_tree", map[string]any{"device": "tablet"})); out["format"] != "json" {
		t.Fatalf("ui tree structuredContent = %v", out)
	}
	if out := structured(t, callTool(t, session, "perekat_compute_status", map[string]any{"id": "t_1"})); out["id"] != "t_1" {
		t.Fatalf("compute structuredContent = %v", out)
	}
	res := callTool(t, session, "perekat_screen_capture", map[string]any{"device": "tablet", "maxWidth": 20})
	if len(res.Content) == 0 {
		t.Fatal("the capture has no image content")
	}
	if _, ok := res.Content[0].(*sdk.ImageContent); !ok {
		t.Fatalf("first content = %T, want an image", res.Content[0])
	}
	if out := structured(t, res); out["bytes"] == nil {
		t.Fatalf("capture structuredContent = %v", out)
	}
}

// Each session is tagged with its own clientInfo, so the broker's audit can
// tell two agents sharing one endpoint apart.
func TestSessionsKeepTheirIdentity(t *testing.T) {
	f := &fakeDaemon{}
	s := New(f)
	first := startSession(t, s, "agent-a", nil)
	second := startSession(t, s, "agent-b", nil)

	callTool(t, first, "perekat_devices_list", nil)
	if f.lastRequest.Client != "agent-a/1" {
		t.Fatalf("first client = %q", f.lastRequest.Client)
	}
	callTool(t, second, "perekat_devices_list", nil)
	if f.lastRequest.Client != "agent-b/1" {
		t.Fatalf("second client = %q", f.lastRequest.Client)
	}
}

// Cancelling a call stops the waiting handler: the fake screen waits for the
// context, and the tool returns promptly instead of at the end of the session.
func TestCancellationStopsALongOperation(t *testing.T) {
	f := &fakeDaemon{screenBlock: true, screenStarted: make(chan struct{}, 1)}
	session := startSession(t, New(f), "cancel")

	ctx, cancel := context.WithCancel(context.Background())
	errs := make(chan error, 1)
	go func() {
		_, err := session.CallTool(ctx, &sdk.CallToolParams{
			Name: "perekat_screen_capture", Arguments: map[string]any{"device": "tablet"},
		})
		errs <- err
	}()
	select {
	case <-f.screenStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("the screen call did not start")
	}
	cancel()
	select {
	case err := <-errs:
		if err == nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want a cancellation", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the cancelled call kept running")
	}
}

// A broker refusal explains what to do next instead of a bare "not authorized".
func TestDeniedToolExplainsTheWayOut(t *testing.T) {
	f := &fakeDaemon{decision: agentpolicy.Deny}
	session := startSession(t, New(f), "denied")
	res := callTool(t, session, "perekat_fs_write", map[string]any{"device": "d", "path": "/a", "text": "x"})
	if !res.IsError {
		t.Fatal("a denied write is not an error")
	}
	text := resultText(res)
	for _, want := range []string{"Nothing was changed", "profile", "fs_write"} {
		if !strings.Contains(text, want) {
			t.Errorf("the refusal does not mention %q: %s", want, text)
		}
	}
}

// A client that supports elicitation is asked a non-secret question before a
// write; a decline stops it, an accept lets it through.
func TestElicitationBeforeAWrite(t *testing.T) {
	var asked []string
	opts := &sdk.ClientOptions{ElicitationHandler: func(_ context.Context, req *sdk.ElicitRequest) (*sdk.ElicitResult, error) {
		asked = append(asked, req.Params.Message)
		return &sdk.ElicitResult{Action: "accept", Content: map[string]any{"confirm": true}}, nil
	}}
	f := &fakeDaemon{}
	session := startSession(t, New(f), "human", opts)
	res := callTool(t, session, "perekat_fs_write", map[string]any{"device": "d", "path": "/a", "text": "hello"})
	if res.IsError {
		t.Fatalf("the accepted write failed: %s", resultText(res))
	}
	if string(f.wrote) != "hello" {
		t.Fatalf("wrote %q", f.wrote)
	}
	if len(asked) != 1 || strings.Contains(asked[0], "hello") {
		t.Fatalf("questions = %q, want one that does not carry the content", asked)
	}

	decline := &sdk.ClientOptions{ElicitationHandler: func(context.Context, *sdk.ElicitRequest) (*sdk.ElicitResult, error) {
		return &sdk.ElicitResult{Action: "decline"}, nil
	}}
	f2 := &fakeDaemon{}
	session2 := startSession(t, New(f2), "human-no", decline)
	res = callTool(t, session2, "perekat_fs_write", map[string]any{"device": "d", "path": "/a", "text": "hello"})
	if !res.IsError || f2.wrote != nil {
		t.Fatalf("a declined write was carried out: wrote %q", f2.wrote)
	}
}

// Resources: the list advertises the fixed resources and the templates, and
// each URI reads.
func TestResourcesOverTheProtocol(t *testing.T) {
	f := &fakeDaemon{
		devices: []Device{{ID: "d1", Name: "laptop"}},
		audit:   []agentpolicy.AuditEntry{{Tool: "fs_read", Decision: "allow", Client: "agent-a"}},
		chunk:   Chunk{Data: []byte("hello")},
	}
	s := New(f)
	session := startSession(t, s, "resources")

	list, err := session.ListResources(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	uris := map[string]bool{}
	for _, r := range list.Resources {
		uris[r.URI] = true
	}
	for _, want := range []string{"perekat://devices", "perekat://audit/recent"} {
		if !uris[want] {
			t.Errorf("resource %s is not listed", want)
		}
	}

	templates, err := session.ListResourceTemplates(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, r := range templates.ResourceTemplates {
		have[r.URITemplate] = true
	}
	for _, want := range []string{
		"perekat://device/{id}/state", "perekat://device/{id}/ui-tree",
		"perekat://device/{id}/fs/{+path}", "perekat://device/{id}/clipboard",
		"perekat://tasks/{id}/logs",
	} {
		if !have[want] {
			t.Errorf("template %s is not listed", want)
		}
	}

	for _, uri := range []string{
		"perekat://devices",
		"perekat://device/d1/state",
		"perekat://device/tablet/ui-tree",
		"perekat://audit/recent",
		"perekat://device/d1/fs/home/u/a.txt",
	} {
		res, err := session.ReadResource(context.Background(), &sdk.ReadResourceParams{URI: uri})
		if err != nil {
			t.Errorf("read %s: %v", uri, err)
			continue
		}
		if len(res.Contents) != 1 || res.Contents[0].Text == "" {
			t.Errorf("read %s = %+v", uri, res.Contents)
		}
	}
}

// The file resource is budgeted: a session cannot walk a file system through
// it, and the error points to the tools instead.
func TestFileResourceBudget(t *testing.T) {
	f := &fakeDaemon{chunk: Chunk{Data: []byte("hello")}}
	s := New(f)
	s.files = newResourceBudget(1, 10, time.Minute)
	req := readReq("perekat://device/d1/fs/a.txt")
	if _, err := s.resourceFile(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if _, err := s.resourceFile(context.Background(), req); err == nil || !strings.Contains(err.Error(), "perekat_fs_read") {
		t.Fatalf("second read = %v, want a budget error that names the tools", err)
	}
	// A different session has its own budget.
	if err := s.files.allow("session:other"); err != nil {
		t.Fatalf("another session was starved: %v", err)
	}
}

func TestFileResourceRejectsTreeWalking(t *testing.T) {
	s := New(&fakeDaemon{})
	for _, uri := range []string{
		"perekat://device/d1/fs/",
		"perekat://device/d1/fs/..",
		"perekat://device/d1/fs/../../etc/passwd",
		"perekat://device/d1/fs/",
	} {
		if _, err := s.resourceFile(context.Background(), readReq(uri)); err == nil {
			t.Errorf("read %s was accepted", uri)
		}
	}
}

func TestPromptsOverTheProtocol(t *testing.T) {
	session := startSession(t, New(&fakeDaemon{}), "prompts")
	list, err := session.ListPrompts(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, p := range list.Prompts {
		names[p.Name] = true
	}
	for _, want := range []string{"work-with-tablet", "safe-tablet-session", "debug-connection", "review-permissions"} {
		if !names[want] {
			t.Errorf("prompt %s is not listed", want)
		}
	}
	res, err := session.GetPrompt(context.Background(), &sdk.GetPromptParams{
		Name: "safe-tablet-session", Arguments: map[string]string{"device": "adb:abc", "goal": "open settings"},
	})
	if err != nil {
		t.Fatal(err)
	}
	text := res.Messages[0].Content.(*sdk.TextContent).Text
	for _, want := range []string{"adb:abc", "open settings", "one perekat_device_gesture", "password"} {
		if !strings.Contains(text, want) {
			t.Errorf("the prompt does not mention %q: %s", want, text)
		}
	}
}
