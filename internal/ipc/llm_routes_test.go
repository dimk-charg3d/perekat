package ipc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

// fakeLLM is the local model as the routes see it.
type fakeLLM struct {
	models    []ModelEndpoint
	modelsErr error
	deltas    []string
	answer    LLMAnswer
	askErr    error
	got       LLMRequest
}

func (f *fakeLLM) Models(context.Context) ([]ModelEndpoint, error) { return f.models, f.modelsErr }

func (f *fakeLLM) Ask(_ context.Context, req LLMRequest, onEvent func(LLMEvent)) (LLMAnswer, error) {
	f.got = req
	if onEvent != nil {
		for _, d := range f.deltas {
			onEvent(LLMEvent{Delta: d})
		}
	}
	if f.askErr != nil {
		return LLMAnswer{}, f.askErr
	}
	return f.answer, nil
}

// readSSE reads the "data:" events of one answer and reports whether it ended
// with [DONE].
func readSSE(t *testing.T, resp *http.Response) ([]LLMEvent, bool) {
	t.Helper()
	defer resp.Body.Close()
	var events []LLMEvent
	done := false
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		data, ok := strings.CutPrefix(scanner.Text(), "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "[DONE]" {
			done = true
			continue
		}
		var ev LLMEvent
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			t.Fatalf("event %q: %v", data, err)
		}
		events = append(events, ev)
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return events, done
}

func TestLLMModelsRoute(t *testing.T) {
	backend := &fakeLLM{models: []ModelEndpoint{{
		Kind: "ollama", BaseURL: "http://127.0.0.1:11434", Models: []string{"llava"},
	}}}
	srv := httptest.NewServer(Handler(newTestCore(t), WithLLM(backend)))
	defer srv.Close()

	var got []ModelEndpoint
	getJSON(t, srv.URL+"/llm/models", &got)
	if len(got) != 1 || got[0].BaseURL != "http://127.0.0.1:11434" || len(got[0].Models) != 1 || got[0].Models[0] != "llava" {
		t.Fatalf("models = %+v", got)
	}
}

// No server found is an empty list, never null: the page counts the models.
func TestLLMModelsIsAnEmptyArray(t *testing.T) {
	srv := httptest.NewServer(Handler(newTestCore(t), WithLLM(&fakeLLM{})))
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/llm/models")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || strings.TrimSpace(string(body)) != "[]" {
		t.Fatalf("status = %d body = %q", resp.StatusCode, body)
	}
}

func TestLLMModelsFailure(t *testing.T) {
	srv := httptest.NewServer(Handler(newTestCore(t), WithLLM(&fakeLLM{modelsErr: errors.New("no model server")})))
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/llm/models")
	if err != nil {
		t.Fatal(err)
	}
	wantStatus(t, resp, http.StatusBadGateway)
}

func TestLLMRoutesUnavailable(t *testing.T) {
	srv := httptest.NewServer(Handler(newTestCore(t)))
	defer srv.Close()

	resp := doJSON(t, http.MethodGet, srv.URL+"/llm/models", nil)
	wantStatus(t, resp, http.StatusServiceUnavailable)
	resp = doJSON(t, http.MethodPost, srv.URL+"/llm/ask", map[string]string{"question": "hi"})
	wantStatus(t, resp, http.StatusServiceUnavailable)
}

func TestLLMAskStreamsSSE(t *testing.T) {
	backend := &fakeLLM{deltas: []string{"Hel", "lo"}, answer: LLMAnswer{Text: "Hello"}}
	srv := httptest.NewServer(Handler(newTestCore(t), WithLLM(backend)))
	defer srv.Close()

	resp := doJSON(t, http.MethodPost, srv.URL+"/llm/ask", LLMRequest{
		Question: "hi", Device: "tablet", Endpoint: "http://127.0.0.1:8080", Model: "llava",
	})
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.Fatalf("status = %d: %s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		resp.Body.Close()
		t.Fatalf("content type = %q", ct)
	}
	if backend.got.Question != "hi" || backend.got.Device != "tablet" || backend.got.Endpoint != "http://127.0.0.1:8080" || backend.got.Model != "llava" {
		t.Fatalf("backend saw %+v", backend.got)
	}

	events, done := readSSE(t, resp)
	if !done {
		t.Fatal("the answer did not end with [DONE]")
	}
	var deltas, texts []string
	for _, ev := range events {
		if ev.Delta != "" {
			deltas = append(deltas, ev.Delta)
		}
		if ev.Text != "" {
			texts = append(texts, ev.Text)
		}
	}
	if strings.Join(deltas, "") != "Hello" || len(texts) != 1 || texts[0] != "Hello" {
		t.Fatalf("events = %+v", events)
	}
}

func TestLLMAskRejects(t *testing.T) {
	srv := httptest.NewServer(Handler(newTestCore(t), WithLLM(&fakeLLM{})))
	defer srv.Close()

	resp := doJSON(t, http.MethodPost, srv.URL+"/llm/ask", map[string]string{"question": "   "})
	wantStatus(t, resp, http.StatusBadRequest)
	resp = doJSON(t, http.MethodPost, srv.URL+"/llm/ask", nil)
	wantStatus(t, resp, http.StatusBadRequest)
}

// The headers are already sent when the model fails, so the failure arrives as
// an error event, not as a status code the page would never see.
func TestLLMAskReportsFailureAsEvent(t *testing.T) {
	backend := &fakeLLM{deltas: []string{"half"}, askErr: errors.New("model died")}
	srv := httptest.NewServer(Handler(newTestCore(t), WithLLM(backend)))
	defer srv.Close()

	resp := doJSON(t, http.MethodPost, srv.URL+"/llm/ask", map[string]string{"question": "hi"})
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("status = %d", resp.StatusCode)
	}
	events, done := readSSE(t, resp)
	if done {
		t.Fatal("a failed answer ended with [DONE]")
	}
	if len(events) == 0 || events[len(events)-1].Error != "model died" {
		t.Fatalf("events = %+v", events)
	}
}

// Over the web API the token check comes first: a missing or wrong token is a
// 403 for the LLM routes too, and the right one streams.
func TestLLMRoutesOverHTTPToken(t *testing.T) {
	c := newTestCore(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- ServeHTTP(ctx, ln, c, "tok", fstest.MapFS{}, nil, WithLLM(&fakeLLM{answer: LLMAnswer{Text: "ok"}}))
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-serveDone; err != nil {
			t.Errorf("ServeHTTP: %v", err)
		}
	})
	base := "http://" + ln.Addr().String()

	for _, token := range []string{"", "nope"} {
		req, err := http.NewRequest(http.MethodGet, base+"/api/llm/models", nil)
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.Header.Set("X-Perekat-Token", token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		wantStatus(t, resp, http.StatusForbidden)
	}

	req, err := http.NewRequest(http.MethodPost, base+"/api/llm/ask", strings.NewReader(`{"question":"hi"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Perekat-Token", "tok")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("ask status = %d", resp.StatusCode)
	}
	events, done := readSSE(t, resp)
	if !done || len(events) == 0 || events[0].Text != "ok" {
		t.Fatalf("events = %+v, done = %v", events, done)
	}
}
