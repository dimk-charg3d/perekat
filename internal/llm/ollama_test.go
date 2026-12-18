package llm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestOllamaChat(t *testing.T) {
	var got olRequest
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/chat" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode: %v", err)
		}
		fmt.Fprint(w, `{"model":"llava","message":{"role":"assistant","content":"I see a tablet","tool_calls":[{"function":{"name":"perekat_screen_capture","arguments":{"device":"tablet"}}}]},"done":true,"done_reason":"stop","prompt_eval_count":5,"eval_count":7}`)
	})
	client, err := NewOllama(srv.URL, testOptions())
	if err != nil {
		t.Fatal(err)
	}
	temp := 0.1
	resp, err := client.Chat(context.Background(), Request{
		Model:       "llava",
		Messages:    []Message{UserMessage("check the tablet", Image{MIME: "image/png", Data: []byte("png")})},
		Tools:       []Tool{{Name: "perekat_screen_capture", Schema: `{"type":"object"}`}},
		Temperature: &temp,
		MaxTokens:   32,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Model != "llava" || got.Stream {
		t.Errorf("request = %+v", got)
	}
	if len(got.Messages) != 1 || len(got.Messages[0].Images) != 1 || got.Messages[0].Images[0] != base64.StdEncoding.EncodeToString([]byte("png")) {
		t.Errorf("messages = %+v", got.Messages)
	}
	if got.Options["temperature"] != 0.1 || got.Options["num_predict"] != float64(32) {
		t.Errorf("options = %v", got.Options)
	}
	if len(got.Tools) != 1 || got.Tools[0].Function.Name != "perekat_screen_capture" {
		t.Errorf("tools = %+v", got.Tools)
	}
	if resp.Message.Text() != "I see a tablet" || resp.Usage.TotalTokens != 12 {
		t.Errorf("response = %+v", resp)
	}
	if len(resp.Message.ToolCalls) != 1 {
		t.Fatalf("calls = %+v", resp.Message.ToolCalls)
	}
	call := resp.Message.ToolCalls[0]
	if call.ID != "ollama-1" || call.Name != "perekat_screen_capture" || call.Arguments != `{"device":"tablet"}` {
		t.Errorf("call = %+v", call)
	}
}

func TestOllamaStream(t *testing.T) {
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		for _, line := range []string{
			`{"model":"llava","message":{"role":"assistant","content":"A "},"done":false}`,
			`{"message":{"role":"assistant","content":"tablet"},"done":false}`,
			`{"message":{"role":"assistant","content":"","tool_calls":[{"function":{"name":"perekat_device_ui_tree","arguments":{"device":"tablet"}}}]},"done":false}`,
			`{"message":{"role":"assistant","content":""},"done":true,"done_reason":"stop","prompt_eval_count":2,"eval_count":3}`,
		} {
			fmt.Fprintln(w, line)
		}
	})
	client, err := NewOllama(srv.URL, testOptions())
	if err != nil {
		t.Fatal(err)
	}
	var deltas []string
	resp, err := client.Chat(context.Background(), Request{Model: "llava", Messages: []Message{UserMessage("hi")}}, func(s string) {
		deltas = append(deltas, s)
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(deltas, "") != "A tablet" || resp.Message.Text() != "A tablet" {
		t.Errorf("deltas = %v, text = %q", deltas, resp.Message.Text())
	}
	if len(resp.Message.ToolCalls) != 1 || resp.Message.ToolCalls[0].Name != "perekat_device_ui_tree" {
		t.Errorf("calls = %+v", resp.Message.ToolCalls)
	}
	if resp.Usage.TotalTokens != 5 || resp.DoneReason != "stop" {
		t.Errorf("response = %+v", resp)
	}
}

func TestOllamaTags(t *testing.T) {
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/tags" {
			t.Errorf("path = %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"models":[{"name":"llava:latest"},{"model":"qwen2.5"}]}`)
	})
	client, err := NewOllama(srv.URL, testOptions())
	if err != nil {
		t.Fatal(err)
	}
	models, err := client.Models(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(models, ",") != "llava:latest,qwen2.5" {
		t.Errorf("models = %v", models)
	}
}

func TestOllamaCapabilities(t *testing.T) {
	var got map[string]string
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/show" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode: %v", err)
		}
		fmt.Fprint(w, `{"capabilities":["completion","tools","vision"]}`)
	})
	client, err := NewOllama(srv.URL, testOptions())
	if err != nil {
		t.Fatal(err)
	}
	caps, err := client.Capabilities(context.Background(), "llava:latest")
	if err != nil {
		t.Fatal(err)
	}
	if got["model"] != "llava:latest" {
		t.Errorf("request = %v", got)
	}
	if strings.Join(caps, ",") != "completion,tools,vision" {
		t.Errorf("capabilities = %v", caps)
	}
}

func TestOllamaCapabilitiesUnknownModel(t *testing.T) {
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"model 'nope' not found"}`, http.StatusNotFound)
	})
	client, err := NewOllama(srv.URL, testOptions())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Capabilities(context.Background(), "nope"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("error = %v", err)
	}
}

func TestOllamaServerError(t *testing.T) {
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"error":"model 'x' not found"}`)
	})
	client, err := NewOllama(srv.URL, testOptions())
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Chat(context.Background(), Request{Model: "x"}, nil)
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("error = %v", err)
	}
}
