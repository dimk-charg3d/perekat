package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// newServer starts a fake model server.
func newServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

// testOptions are client options without surprises.
func testOptions() Options { return Options{Timeout: 2 * time.Second} }

func TestOpenAIChat(t *testing.T) {
	var got oaRequest
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode: %v", err)
		}
		fmt.Fprint(w, `{"model":"qwen","choices":[{"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":1,"total_tokens":4}}`)
	})
	client, err := NewOpenAI(srv.URL, testOptions())
	if err != nil {
		t.Fatal(err)
	}
	temp := 0.2
	resp, err := client.Chat(context.Background(), Request{
		Model:       "qwen",
		Messages:    []Message{SystemMessage("be brief"), UserMessage("hello")},
		Tools:       []Tool{{Name: "t", Description: "d", Schema: `{"type":"object"}`}},
		Temperature: &temp,
		MaxTokens:   64,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Model != "qwen" || got.Stream {
		t.Errorf("request = %+v", got)
	}
	if len(got.Messages) != 2 || got.Messages[0].Role != "system" || got.Messages[1].Content != "hello" {
		t.Errorf("messages = %+v", got.Messages)
	}
	if len(got.Tools) != 1 || got.Tools[0].Function.Name != "t" || string(got.Tools[0].Function.Parameters) != `{"type":"object"}` {
		t.Errorf("tools = %+v", got.Tools)
	}
	if got.Temperature == nil || *got.Temperature != 0.2 || got.MaxTokens != 64 {
		t.Errorf("sampling = %+v", got)
	}
	if resp.Message.Text() != "hi" || resp.Model != "qwen" || resp.Usage.TotalTokens != 4 {
		t.Errorf("response = %+v", resp)
	}
}

func TestOpenAIStream(t *testing.T) {
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		for _, line := range []string{
			`data: {"model":"qwen","choices":[{"delta":{"content":"Hel"}}]}`,
			`data: {"choices":[{"delta":{"content":"lo"}}]}`,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"perekat_screen_capture","arguments":"{\"dev"}}]}}]}`,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"ice\":\"tablet\"}"}}]}}]}`,
			`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
			`data: [DONE]`,
		} {
			fmt.Fprintln(w, line)
			fmt.Fprintln(w)
			if flusher != nil {
				flusher.Flush()
			}
		}
	})
	client, err := NewOpenAI(srv.URL, testOptions())
	if err != nil {
		t.Fatal(err)
	}
	var deltas []string
	resp, err := client.Chat(context.Background(), Request{Model: "qwen", Messages: []Message{UserMessage("look")}}, func(s string) {
		deltas = append(deltas, s)
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(deltas, "") != "Hello" {
		t.Errorf("deltas = %q", deltas)
	}
	if resp.Message.Text() != "Hello" {
		t.Errorf("text = %q", resp.Message.Text())
	}
	if len(resp.Message.ToolCalls) != 1 {
		t.Fatalf("tool calls = %+v", resp.Message.ToolCalls)
	}
	call := resp.Message.ToolCalls[0]
	if call.ID != "call_1" || call.Name != "perekat_screen_capture" || call.Arguments != `{"device":"tablet"}` {
		t.Errorf("call = %+v", call)
	}
	if resp.DoneReason != "tool_calls" {
		t.Errorf("done reason = %q", resp.DoneReason)
	}
}

func TestOpenAIParallelToolCalls(t *testing.T) {
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, line := range []string{
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","function":{"name":"first","arguments":"{\"x\":"}}]}}]}`,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_b","function":{"name":"second","arguments":"{}"}}]}}]}`,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"1}"}}]}}]}`,
			`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
			`data: [DONE]`,
		} {
			fmt.Fprintln(w, line)
			fmt.Fprintln(w)
		}
	})
	client, err := NewOpenAI(srv.URL, testOptions())
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Chat(context.Background(), Request{Model: "qwen"}, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Message.ToolCalls) != 2 {
		t.Fatalf("calls = %+v", resp.Message.ToolCalls)
	}
	if first := resp.Message.ToolCalls[0]; first.ID != "call_a" || first.Name != "first" || first.Arguments != `{"x":1}` {
		t.Errorf("first = %+v", first)
	}
	if second := resp.Message.ToolCalls[1]; second.ID != "call_b" || second.Name != "second" || second.Arguments != "{}" {
		t.Errorf("second = %+v", second)
	}
}

func TestOpenAICancel(t *testing.T) {
	release := make(chan struct{})
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	defer close(release)
	client, err := NewOpenAI(srv.URL, Options{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	_, err = client.Chat(ctx, Request{Model: "x"}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("cancellation took %v", time.Since(start))
	}
}

func TestOpenAIVision(t *testing.T) {
	var got oaRequest
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode: %v", err)
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"a screen"}}]}`)
	})
	client, err := NewOpenAI(srv.URL, testOptions())
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Chat(context.Background(), Request{
		Model:    "vlm",
		Messages: []Message{UserMessage("what is this?", Image{MIME: "image/png", Data: []byte{1, 2, 3}})},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	parts, ok := got.Messages[0].Content.([]any)
	if !ok || len(parts) != 2 {
		t.Fatalf("content = %#v", got.Messages[0].Content)
	}
	text := parts[0].(map[string]any)
	if text["type"] != "text" || text["text"] != "what is this?" {
		t.Errorf("text part = %#v", text)
	}
	image := parts[1].(map[string]any)
	url := image["image_url"].(map[string]any)["url"].(string)
	if image["type"] != "image_url" || !strings.HasPrefix(url, "data:image/png;base64,") {
		t.Errorf("image part = %#v", image)
	}
}

func TestOpenAIModels(t *testing.T) {
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("path = %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"data":[{"id":"qwen"},{"id":"llava"}]}`)
	})
	client, err := NewOpenAI(srv.URL+"/v1", testOptions())
	if err != nil {
		t.Fatal(err)
	}
	models, err := client.Models(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(models, ",") != "qwen,llava" {
		t.Errorf("models = %v", models)
	}
	if client.BaseURL() != srv.URL {
		t.Errorf("base = %q, want %q", client.BaseURL(), srv.URL)
	}
}

func TestOpenAIStatusError(t *testing.T) {
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "model not found", http.StatusNotFound)
	})
	client, err := NewOpenAI(srv.URL, testOptions())
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Chat(context.Background(), Request{Model: "x"}, nil)
	var status *StatusError
	if !errors.As(err, &status) {
		t.Fatalf("error = %v", err)
	}
	if status.Status != http.StatusNotFound || !strings.Contains(status.Body, "model not found") {
		t.Errorf("status error = %+v", status)
	}
}

func TestOpenAITimeout(t *testing.T) {
	release := make(chan struct{})
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	defer close(release)
	client, err := NewOpenAI(srv.URL, Options{Timeout: 50 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err = client.Chat(context.Background(), Request{Model: "x"}, nil)
	if err == nil {
		t.Fatal("the hung server did not time out")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("timeout took %v", time.Since(start))
	}
}

func TestOpenAIToolMessages(t *testing.T) {
	var got oaRequest
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode: %v", err)
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"done"}}]}`)
	})
	client, err := NewOpenAI(srv.URL, testOptions())
	if err != nil {
		t.Fatal(err)
	}
	call := ToolCall{ID: "call_1", Name: "perekat_screen_capture", Arguments: `{"device":"tablet"}`}
	_, err = client.Chat(context.Background(), Request{
		Model: "qwen",
		Messages: []Message{
			UserMessage("look"),
			{Role: RoleAssistant, ToolCalls: []ToolCall{call, {ID: "call_2", Name: "noargs"}}},
			ToolMessage(call, "PNG"),
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	assistant := got.Messages[1]
	if assistant.Content != nil {
		t.Errorf("assistant content = %#v, want null beside tool calls", assistant.Content)
	}
	if len(assistant.ToolCalls) != 2 {
		t.Fatalf("assistant = %+v", assistant)
	}
	if assistant.ToolCalls[0].ID != "call_1" || assistant.ToolCalls[0].Type != "function" ||
		assistant.ToolCalls[0].Function.Name != "perekat_screen_capture" || assistant.ToolCalls[0].Function.Arguments != `{"device":"tablet"}` {
		t.Errorf("first call = %+v", assistant.ToolCalls[0])
	}
	if assistant.ToolCalls[1].Function.Arguments != "{}" {
		t.Errorf("missing arguments were not replaced: %+v", assistant.ToolCalls[1])
	}
	tool := got.Messages[2]
	if tool.Role != "tool" || tool.ToolCallID != "call_1" || tool.Content != "PNG" {
		t.Errorf("tool message = %+v", tool)
	}
}

func TestOpenAIStreamError(t *testing.T) {
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, `data: {"error":{"message":"out of memory"}}`)
	})
	client, err := NewOpenAI(srv.URL, testOptions())
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Chat(context.Background(), Request{Model: "x"}, func(string) {})
	if err == nil || !strings.Contains(err.Error(), "out of memory") {
		t.Fatalf("error = %v", err)
	}
}

func TestValidateBaseURL(t *testing.T) {
	cases := []struct {
		url      string
		allowLAN bool
		ok       bool
	}{
		{"http://127.0.0.1:11434", false, true},
		{"http://localhost:8080", false, true},
		{"http://[::1]:1234", false, true},
		{"http://192.168.1.10:8080", false, false},
		{"http://192.168.1.10:8080", true, true},
		{"https://example.com", false, false},
		{"ftp://127.0.0.1", false, false},
		{"http://user:pass@127.0.0.1:8080", false, false},
		{"not a url", false, false},
	}
	for _, c := range cases {
		got, err := ValidateBaseURL(c.url, c.allowLAN)
		if (err == nil) != c.ok {
			t.Errorf("ValidateBaseURL(%q, %v) = %q, %v", c.url, c.allowLAN, got, err)
		}
	}
}

// TestOpenAISSEStalledReportsContext checks that a stream cut off by the
// caller's context reports the context cause, not a truncated JSON event.
func TestOpenAISSEStalledReportsContext(t *testing.T) {
	req := Request{Model: "m", Messages: []Message{UserMessage("hi")}}
	run := func(t *testing.T, ctx context.Context) error {
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			io.WriteString(w, `data: {"choices":[{"delta":{"content":"par`)
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
			case <-release:
			}
		}))
		defer close(release)
		defer srv.Close()
		client, err := NewOpenAI(srv.URL, testOptions())
		if err != nil {
			t.Fatal(err)
		}
		_, err = client.Chat(ctx, req, func(string) {})
		return err
	}

	t.Run("deadline", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		if err := run(t, ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Chat = %v, want DeadlineExceeded", err)
		}
	})
	t.Run("cancel", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			time.Sleep(50 * time.Millisecond)
			cancel()
		}()
		err := run(t, ctx)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Chat = %v, want Canceled", err)
		}
		if strings.Contains(err.Error(), "bad stream event") {
			t.Fatalf("Chat = %v, want the context cause, not a truncated event", err)
		}
	})
}
