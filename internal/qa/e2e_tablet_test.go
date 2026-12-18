package qa

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/app"
	"github.com/charg3d/perekat/internal/core"
	"github.com/charg3d/perekat/internal/llm"
)

// TestTabletScreenOverStream is the "check the tablet" frame path end to end
// with mocks: the tablet serves screen.v1, the desktop asks for a bounded
// picture and gets one.
func TestTabletScreenOverStream(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, server := streamPair(ctx, "screen.v1")

	served := make(chan error, 1)
	go func() {
		served <- core.ScreenHandler(nil, func(context.Context) ([]byte, error) {
			return makePNG(40, 20), nil
		})(ctx, server)
	}()

	info, data, err := core.RequestScreen(ctx, client, core.ScreenOptions{MaxWidth: 20, MaxHeight: 20})
	if err != nil {
		t.Fatalf("RequestScreen: %v", err)
	}
	if info.Width != 20 || info.Height != 10 {
		t.Fatalf("frame is %dx%d, want 20x10", info.Width, info.Height)
	}
	if len(data) == 0 || info.Bytes != len(data) {
		t.Fatalf("header says %d bytes, got %d", info.Bytes, len(data))
	}
	if err := <-served; err != nil {
		t.Fatalf("the tablet handler: %v", err)
	}
	client.Close()
}

// TestTabletInputOverStream is the gesture path end to end: a tap is
// authorized, injected and answered.
func TestTabletInputOverStream(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, server := streamPair(ctx, "input.v1")

	var authorized, injected core.InputRequest
	served := make(chan error, 1)
	go func() {
		served <- core.InputHandler(
			func(_ context.Context, req core.InputRequest) error {
				authorized = req
				return nil
			},
			func(_ context.Context, req core.InputRequest) (json.RawMessage, error) {
				injected = req
				return nil, nil
			},
		)(ctx, server)
	}()

	if _, err := core.RequestInput(ctx, client, core.InputRequest{Op: core.InputTap, X: 3, Y: 4}); err != nil {
		t.Fatalf("RequestInput: %v", err)
	}
	if authorized.Op != core.InputTap || injected.X != 3 || injected.Y != 4 {
		t.Fatalf("authorized = %+v, injected = %+v", authorized, injected)
	}
	if err := <-served; err != nil {
		t.Fatalf("the tablet handler: %v", err)
	}
	client.Close()
}

// TestTabletUITreeOverStream checks the read-only path: the tree is authorized
// as a read and comes back to the caller.
func TestTabletUITreeOverStream(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, server := streamPair(ctx, "input.v1")

	served := make(chan error, 1)
	go func() {
		served <- core.InputHandler(
			func(_ context.Context, req core.InputRequest) error {
				if req.Op != core.InputUITree {
					return errors.New("a tree read was treated as a gesture")
				}
				return nil
			},
			func(context.Context, core.InputRequest) (json.RawMessage, error) {
				return json.RawMessage(`{"class":"Root","children":[]}`), nil
			},
		)(ctx, server)
	}()

	res, err := core.RequestInput(ctx, client, core.InputRequest{Op: core.InputUITree})
	if err != nil {
		t.Fatalf("RequestInput: %v", err)
	}
	if !res.OK || !strings.Contains(string(res.Tree), "Root") {
		t.Fatalf("tree = %+v", res)
	}
	if err := <-served; err != nil {
		t.Fatalf("the tablet handler: %v", err)
	}
	client.Close()
}

// TestTabletDeniedGesture checks that a refusal reaches the caller as an error
// and nothing is injected.
func TestTabletDeniedGesture(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, server := streamPair(ctx, "input.v1")

	injected := false
	go func() {
		_ = core.InputHandler(
			func(context.Context, core.InputRequest) error { return errors.New("not authorized: deny") },
			func(context.Context, core.InputRequest) (json.RawMessage, error) {
				injected = true
				return nil, nil
			},
		)(ctx, server)
	}()
	if _, err := core.RequestInput(ctx, client, core.InputRequest{Op: core.InputTap}); err == nil || !strings.Contains(err.Error(), "deny") {
		t.Fatalf("RequestInput = %v", err)
	}
	if injected {
		t.Fatal("a denied gesture was injected")
	}
	client.Close()
}

// scriptedProvider answers with a fixed script and records every request.
type scriptedProvider struct {
	answers  []llm.Response
	requests []llm.Request
}

func (p *scriptedProvider) Kind() llm.Kind  { return llm.KindOpenAI }
func (p *scriptedProvider) BaseURL() string { return "http://127.0.0.1:0" }
func (p *scriptedProvider) Models(context.Context) ([]string, error) {
	return []string{"mock"}, nil
}

func (p *scriptedProvider) Chat(_ context.Context, req llm.Request, onText func(string)) (llm.Response, error) {
	p.requests = append(p.requests, req)
	if len(p.answers) == 0 {
		return llm.Response{}, errors.New("the script has no more answers")
	}
	answer := p.answers[0]
	p.answers = p.answers[1:]
	if onText != nil {
		for _, part := range answer.Message.Parts {
			if part.Image == nil {
				onText(part.Text)
			}
		}
	}
	return answer, nil
}

// tabletTools is the MCP tool runner with one screenshot tool, as the daemon
// exposes it.
type tabletTools struct {
	calls []string
	args  []string
	fail  bool
}

func (t *tabletTools) Tools(context.Context) ([]llm.Tool, error) {
	return []llm.Tool{{
		Name:        "perekat_screen_capture",
		Description: "Capture a device's screen.",
		Schema:      `{"type":"object","properties":{"device":{"type":"string"}}}`,
	}}, nil
}

func (t *tabletTools) Call(_ context.Context, name, arguments string) (llm.ToolResult, error) {
	t.calls = append(t.calls, name)
	t.args = append(t.args, arguments)
	if t.fail {
		return llm.ToolResult{}, errors.New("the tablet is offline")
	}
	return llm.ToolResult{
		Text:   "frame captured",
		Images: []llm.Image{{MIME: "image/png", Data: makePNG(4, 2)}},
	}, nil
}

func toolCallAnswer(name, args string) llm.Response {
	return llm.Response{Message: llm.Message{
		Role:      llm.RoleAssistant,
		ToolCalls: []llm.ToolCall{{ID: "call-1", Name: name, Arguments: args}},
	}}
}

func textAnswer(text string) llm.Response {
	return llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{llm.TextPart(text)}}}
}

// TestAgentCheckTablet is the "check the tablet" flow of the local AI end to
// end with a scripted model and mock tools: the model asks for the screen, the
// device argument is filled in, the frame goes back as an image, and the model
// answers about it.
func TestAgentCheckTablet(t *testing.T) {
	provider := &scriptedProvider{answers: []llm.Response{
		toolCallAnswer("perekat_screen_capture", `{}`),
		textAnswer("На планшете открыт список файлов."),
	}}
	tools := &tabletTools{}
	agent := &llm.Agent{
		Provider: provider,
		Model:    "mock",
		Tools:    app.WithDevice(tools, "tablet"),
	}
	answer, err := agent.Ask(context.Background(), "Чекни планшет: что на экране?")
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if answer != "На планшете открыт список файлов." {
		t.Fatalf("answer = %q", answer)
	}
	if len(tools.calls) != 1 || tools.calls[0] != "perekat_screen_capture" {
		t.Fatalf("tools called = %v", tools.calls)
	}
	if !strings.Contains(tools.args[0], `"device":"tablet"`) {
		t.Fatalf("the default device was not filled in: %s", tools.args[0])
	}
	if len(provider.requests) != 2 {
		t.Fatalf("%d model turns, want 2", len(provider.requests))
	}
	// The frame must come back as an image the vision model can see.
	images := 0
	for _, msg := range provider.requests[1].Messages {
		images += len(msg.Images())
	}
	if images == 0 {
		t.Fatal("the captured frame was not passed back to the model")
	}
}

// TestAgentToolErrorIsReported checks that a failing tool becomes text the
// model sees, not a crash.
func TestAgentToolErrorIsReported(t *testing.T) {
	provider := &scriptedProvider{answers: []llm.Response{
		toolCallAnswer("perekat_screen_capture", `{"device":"tablet"}`),
		textAnswer("Планшет недоступен."),
	}}
	agent := &llm.Agent{Provider: provider, Model: "mock", Tools: &tabletTools{fail: true}}
	if _, err := agent.Ask(context.Background(), "Чекни планшет"); err != nil {
		t.Fatalf("Ask: %v", err)
	}
	var toolText string
	for _, msg := range provider.requests[1].Messages {
		if msg.Role == llm.RoleTool {
			toolText = msg.Text()
		}
	}
	if !strings.HasPrefix(toolText, "error:") {
		t.Fatalf("the tool error reached the model as %q", toolText)
	}
}

// TestAgentMaxSteps checks the loop bound: a model that always asks for a tool
// stops with an error instead of running forever.
func TestAgentMaxSteps(t *testing.T) {
	provider := &scriptedProvider{answers: []llm.Response{
		toolCallAnswer("perekat_screen_capture", `{}`),
		toolCallAnswer("perekat_screen_capture", `{}`),
		toolCallAnswer("perekat_screen_capture", `{}`),
	}}
	tools := &tabletTools{}
	agent := &llm.Agent{Provider: provider, Model: "mock", Tools: tools, MaxSteps: 2}
	_, err := agent.Ask(context.Background(), "Чекни планшет")
	if err == nil || !strings.Contains(err.Error(), "within 2 steps") {
		t.Fatalf("Ask = %v, want the step limit", err)
	}
	if len(tools.calls) != 2 {
		t.Fatalf("%d tool calls, want 2", len(tools.calls))
	}
}
