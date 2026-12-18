package llm

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// scriptProvider answers with a fixed script of responses.
type scriptProvider struct {
	requests  []Request
	responses []Response
}

func (p *scriptProvider) Kind() Kind      { return KindOpenAI }
func (p *scriptProvider) BaseURL() string { return "http://127.0.0.1:1" }
func (p *scriptProvider) Models(context.Context) ([]string, error) {
	return []string{"fake"}, nil
}
func (p *scriptProvider) Chat(_ context.Context, req Request, onText func(string)) (Response, error) {
	p.requests = append(p.requests, req)
	if len(p.responses) == 0 {
		return Response{}, errors.New("script is empty")
	}
	resp := p.responses[0]
	p.responses = p.responses[1:]
	if onText != nil {
		onText(resp.Message.Text())
	}
	return resp, nil
}

// fakeTools records calls.
type fakeTools struct {
	calls  []ToolCall
	result string
	images []Image
	err    error
}

func (f *fakeTools) Tools(context.Context) ([]Tool, error) {
	return []Tool{{Name: "perekat_screen_capture", Schema: `{"type":"object"}`}}, nil
}
func (f *fakeTools) Call(_ context.Context, name, arguments string) (ToolResult, error) {
	call := ToolCall{Name: name, Arguments: arguments}
	f.calls = append(f.calls, call)
	return ToolResult{Text: f.result, Images: f.images}, f.err
}

// toolCallResponse asks for one tool.
func toolCallResponse(name, args string) Response {
	return Response{Message: Message{
		Role:      RoleAssistant,
		ToolCalls: []ToolCall{{ID: "call_1", Name: name, Arguments: args}},
	}}
}

// textResponse answers in words.
func textResponse(text string) Response {
	return Response{Message: Message{Role: RoleAssistant, Parts: []Part{TextPart(text)}}}
}

func TestAgentRunsToolThenAnswers(t *testing.T) {
	provider := &scriptProvider{responses: []Response{
		toolCallResponse("perekat_screen_capture", `{"device":"tablet"}`),
		textResponse("The tablet shows a settings screen."),
	}}
	tools := &fakeTools{result: "PNG data"}
	var seen []ToolCall
	agent := &Agent{
		Provider: provider,
		Model:    "fake",
		Tools:    tools,
		OnToolCall: func(call ToolCall) {
			seen = append(seen, call)
		},
	}
	answer, err := agent.Ask(context.Background(), "check the tablet")
	if err != nil {
		t.Fatal(err)
	}
	if answer != "The tablet shows a settings screen." {
		t.Errorf("answer = %q", answer)
	}
	if len(tools.calls) != 1 || tools.calls[0].Name != "perekat_screen_capture" || tools.calls[0].Arguments != `{"device":"tablet"}` {
		t.Errorf("tools = %+v", tools.calls)
	}
	if len(seen) != 1 || seen[0].ID != "call_1" {
		t.Errorf("seen = %+v", seen)
	}
	if len(provider.requests) != 2 {
		t.Fatalf("requests = %d", len(provider.requests))
	}
	second := provider.requests[1].Messages
	if len(second) != 4 {
		t.Fatalf("second request messages = %d", len(second))
	}
	if second[2].Role != RoleAssistant || len(second[2].ToolCalls) != 1 {
		t.Errorf("assistant message = %+v", second[2])
	}
	if second[3].Role != RoleTool || second[3].ToolCallID != "call_1" || second[3].Text() != "PNG data" {
		t.Errorf("tool message = %+v", second[3])
	}
}

func TestAgentKeepsToolErrorsForTheModel(t *testing.T) {
	provider := &scriptProvider{responses: []Response{
		toolCallResponse("perekat_screen_capture", `{}`),
		textResponse("I could not look at the screen."),
	}}
	tools := &fakeTools{err: errors.New("not authorized")}
	agent := &Agent{Provider: provider, Model: "fake", Tools: tools}
	answer, err := agent.Ask(context.Background(), "look")
	if err != nil {
		t.Fatal(err)
	}
	if answer != "I could not look at the screen." {
		t.Errorf("answer = %q", answer)
	}
	toolMsg := provider.requests[1].Messages[3]
	if !strings.HasPrefix(toolMsg.Text(), "error:") || !strings.Contains(toolMsg.Text(), "not authorized") {
		t.Errorf("tool message = %q", toolMsg.Text())
	}
}

func TestAgentMaxSteps(t *testing.T) {
	provider := &scriptProvider{responses: []Response{
		toolCallResponse("t", `{}`),
		toolCallResponse("t", `{}`),
		toolCallResponse("t", `{}`),
	}}
	tools := &fakeTools{result: "ok"}
	agent := &Agent{Provider: provider, Model: "fake", Tools: tools, MaxSteps: 2}
	_, err := agent.Ask(context.Background(), "loop")
	if err == nil || !strings.Contains(err.Error(), "within 2 steps") {
		t.Fatalf("error = %v", err)
	}
	if len(tools.calls) != 2 {
		t.Errorf("calls = %d, want 2", len(tools.calls))
	}
}

func TestAgentRefusesToolsItCannotRun(t *testing.T) {
	provider := &scriptProvider{responses: []Response{toolCallResponse("perekat_screen_capture", `{}`)}}
	agent := &Agent{Provider: provider, Model: "fake"}
	_, err := agent.Ask(context.Background(), "look")
	if err == nil || !strings.Contains(err.Error(), "no tools are available") {
		t.Fatalf("error = %v", err)
	}
}

func TestAgentVision(t *testing.T) {
	provider := &scriptProvider{responses: []Response{textResponse("a tablet")}}
	agent := &Agent{Provider: provider, Model: "vlm"}
	_, err := agent.Ask(context.Background(), "what is this?", Image{MIME: "image/png", Data: []byte("png")})
	if err != nil {
		t.Fatal(err)
	}
	user := provider.requests[0].Messages[1]
	if len(user.Images()) != 1 || user.Text() != "what is this?" {
		t.Errorf("user message = %+v", user)
	}
}

func TestAgentToolImagesReachTheModel(t *testing.T) {
	provider := &scriptProvider{responses: []Response{
		toolCallResponse("perekat_screen_capture", `{}`),
		textResponse("I see the settings screen."),
	}}
	tools := &fakeTools{result: "1920x1080 PNG", images: []Image{{MIME: "image/png", Data: []byte("png")}}}
	agent := &Agent{Provider: provider, Model: "vlm", Tools: tools}
	if _, err := agent.Ask(context.Background(), "check the tablet"); err != nil {
		t.Fatal(err)
	}
	msgs := provider.requests[1].Messages
	if len(msgs) != 5 {
		t.Fatalf("messages = %d", len(msgs))
	}
	if msgs[3].Role != RoleTool || msgs[3].Text() != "1920x1080 PNG" {
		t.Errorf("tool message = %+v", msgs[3])
	}
	if msgs[4].Role != RoleUser || len(msgs[4].Images()) != 1 || !strings.Contains(msgs[4].Text(), "perekat_screen_capture") {
		t.Errorf("image message = %+v", msgs[4])
	}
}

func TestAgentRunsTextToolCall(t *testing.T) {
	provider := &scriptProvider{responses: []Response{
		textResponse("I will look.\n<tool_call>{\"name\":\"perekat_screen_capture\",\"arguments\":{\"device\":\"tablet\"}}</tool_call>"),
		textResponse("The tablet shows settings."),
	}}
	tools := &fakeTools{result: "PNG data"}
	var results []string
	agent := &Agent{
		Provider: provider, Model: "fake", Tools: tools,
		OnToolResult: func(_ ToolCall, text string, err error) {
			if err != nil {
				t.Errorf("tool error = %v", err)
			}
			results = append(results, text)
		},
	}
	answer, err := agent.Ask(context.Background(), "check the tablet")
	if err != nil {
		t.Fatal(err)
	}
	if answer != "The tablet shows settings." {
		t.Errorf("answer = %q", answer)
	}
	if len(tools.calls) != 1 || tools.calls[0].Name != "perekat_screen_capture" || tools.calls[0].Arguments != `{"device":"tablet"}` {
		t.Fatalf("tools = %+v", tools.calls)
	}
	if len(results) != 1 || results[0] != "PNG data" {
		t.Errorf("tool results = %v", results)
	}
	// The model is told the fallback format and gets the call back with the
	// block text removed.
	system := provider.requests[0].Messages[0].Text()
	if !strings.Contains(system, "<tool_call>") {
		t.Errorf("system prompt %q does not explain the fallback", system)
	}
	assistant := provider.requests[1].Messages[2]
	if len(assistant.ToolCalls) != 1 || assistant.ToolCalls[0].Name != "perekat_screen_capture" {
		t.Errorf("assistant message = %+v", assistant)
	}
	if strings.Contains(assistant.Text(), "<tool_call>") || assistant.Text() != "I will look." {
		t.Errorf("assistant text = %q", assistant.Text())
	}
}

func TestAgentPrefersNativeToolCalls(t *testing.T) {
	provider := &scriptProvider{responses: []Response{
		{
			Message: Message{
				Role:      RoleAssistant,
				Parts:     []Part{TextPart(`<tool_call>{"name":"text_tool"}</tool_call>`)},
				ToolCalls: []ToolCall{{ID: "native-1", Name: "native_tool", Arguments: "{}"}},
			},
		},
		textResponse("done"),
	}}
	tools := &fakeTools{result: "ok"}
	agent := &Agent{Provider: provider, Model: "fake", Tools: tools}
	if _, err := agent.Ask(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if len(tools.calls) != 1 || tools.calls[0].Name != "native_tool" {
		t.Fatalf("calls = %+v", tools.calls)
	}
}

func TestAgentValidatesInput(t *testing.T) {
	if _, err := (&Agent{}).Ask(context.Background(), "hi"); err == nil {
		t.Error("an agent without a provider answered")
	}
	provider := &scriptProvider{}
	if _, err := (&Agent{Provider: provider}).Ask(context.Background(), "hi"); err == nil {
		t.Error("an agent without a model answered")
	}
}
