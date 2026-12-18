package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/llm"
)

// openAIServer fakes a local OpenAI-compatible server.
func openAIServer(t *testing.T, models ...string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			var data []string
			for _, m := range models {
				data = append(data, fmt.Sprintf(`{"id":%q}`, m))
			}
			fmt.Fprintf(w, `{"data":[%s]}`, strings.Join(data, ","))
		case "/v1/chat/completions":
			fmt.Fprint(w, `{"model":"qwen","choices":[{"message":{"role":"assistant","content":"the tablet is on the settings screen"}}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestLocalEndpointsConfigured(t *testing.T) {
	srv := openAIServer(t, "qwen", "llava")
	found, err := LocalEndpoints(context.Background(), AgentConfig{Endpoint: srv.URL, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0].Kind != llm.KindOpenAI || found[0].BaseURL != srv.URL {
		t.Fatalf("found = %+v", found)
	}
	if strings.Join(found[0].Models, ",") != "qwen,llava" {
		t.Errorf("models = %v", found[0].Models)
	}
}

func TestLocalEndpointsDiscovery(t *testing.T) {
	srv := openAIServer(t, "qwen")
	dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	deadURL := dead.URL
	dead.Close()
	found, err := LocalEndpoints(context.Background(), AgentConfig{
		Timeout:    time.Second,
		candidates: []llm.Candidate{{BaseURL: srv.URL, Kind: llm.KindOpenAI}, {BaseURL: deadURL, Kind: llm.KindOpenAI}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0].Models[0] != "qwen" {
		t.Fatalf("found = %+v", found)
	}
}

func TestLocalEndpointsNothingAnswers(t *testing.T) {
	srv := openAIServer(t)
	url := srv.URL
	srv.Close()
	_, err := LocalEndpoints(context.Background(), AgentConfig{Endpoint: url, Timeout: 100 * time.Millisecond})
	if err == nil || !strings.Contains(err.Error(), "no local model server answers") {
		t.Fatalf("error = %v", err)
	}
}

func TestLocalEndpointsNoServerFound(t *testing.T) {
	dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	deadURL := dead.URL
	dead.Close()
	_, err := LocalEndpoints(context.Background(), AgentConfig{
		Timeout:    100 * time.Millisecond,
		candidates: []llm.Candidate{{BaseURL: deadURL, Kind: llm.KindOpenAI}},
	})
	if err == nil || !strings.Contains(err.Error(), "no local model server found") {
		t.Fatalf("error = %v", err)
	}
}

func TestNewLocalAIRunsQuestion(t *testing.T) {
	srv := openAIServer(t, "qwen")
	ai, err := NewLocalAI(context.Background(), AgentConfig{Endpoint: srv.URL, Model: "qwen", Timeout: time.Second}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ai.Model != "qwen" || ai.Provider.Kind() != llm.KindOpenAI {
		t.Fatalf("agent = %+v", ai)
	}
	answer, err := ai.Ask(context.Background(), "check the tablet", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if answer != "the tablet is on the settings screen" {
		t.Errorf("answer = %q", answer)
	}
}

func TestNewLocalAITaggedModel(t *testing.T) {
	srv := openAIServer(t, "qwen:latest")
	ai, err := NewLocalAI(context.Background(), AgentConfig{Endpoint: srv.URL, Model: "qwen", Timeout: time.Second}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ai.Model != "qwen:latest" {
		t.Errorf("model = %q", ai.Model)
	}
}

func TestNewLocalAIUnknownModel(t *testing.T) {
	srv := openAIServer(t, "qwen")
	_, err := NewLocalAI(context.Background(), AgentConfig{Endpoint: srv.URL, Model: "missing", Timeout: time.Second}, nil)
	if err == nil || !strings.Contains(err.Error(), "missing") || !strings.Contains(err.Error(), "qwen") {
		t.Fatalf("error = %v", err)
	}
}

// refusingTools offers one tool and always refuses it, as a read-only daemon does.
type refusingTools struct{}

func (refusingTools) Tools(context.Context) ([]llm.Tool, error) {
	return []llm.Tool{{Name: "perekat_screen_capture", Schema: `{"type":"object"}`}}, nil
}

func (refusingTools) Call(context.Context, string, string) (llm.ToolResult, error) {
	return llm.ToolResult{}, errors.New("not authorized")
}

func TestLocalAIReportsToolRefusal(t *testing.T) {
	turns := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"qwen"}]}`)
		case "/v1/chat/completions":
			turns++
			if turns == 1 {
				fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"perekat_screen_capture","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
				return
			}
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"I cannot look at the screen."},"finish_reason":"stop"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	ai, err := NewLocalAI(context.Background(), AgentConfig{Endpoint: srv.URL, Timeout: time.Second}, refusingTools{})
	if err != nil {
		t.Fatal(err)
	}
	var gotErr error
	var gotText string
	ai.OnToolResult = func(_ llm.ToolCall, text string, err error) {
		gotErr, gotText = err, text
	}
	answer, err := ai.Ask(context.Background(), "check the tablet", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if answer != "I cannot look at the screen." {
		t.Errorf("answer = %q", answer)
	}
	if gotErr == nil || !strings.Contains(gotErr.Error(), "not authorized") {
		t.Errorf("tool error = %v", gotErr)
	}
	if gotText != "" {
		t.Errorf("tool text = %q", gotText)
	}
}

func TestNewLocalAIEmptyServer(t *testing.T) {
	srv := openAIServer(t)
	_, err := NewLocalAI(context.Background(), AgentConfig{Endpoint: srv.URL, Timeout: time.Second}, nil)
	if err == nil || !strings.Contains(err.Error(), "no models loaded") {
		t.Fatalf("error = %v", err)
	}
}
