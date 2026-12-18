package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/app"
)

// fakeModelServer is a local OpenAI-compatible server with the given models.
func fakeModelServer(t *testing.T, models ...string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		var data []string
		for _, m := range models {
			data = append(data, fmt.Sprintf(`{"id":%q}`, m))
		}
		fmt.Fprintf(w, `{"data":[%s]}`, strings.Join(data, ","))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestDoctorReportReady(t *testing.T) {
	srv := fakeModelServer(t, "qwen", "llava")
	lines, err := doctorReport(context.Background(), app.AgentConfig{Endpoint: srv.URL, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	report := strings.Join(lines, "\n")
	for _, want := range []string{"local AI:", "openai", srv.URL, "qwen, llava", "ready: qwen on"} {
		if !strings.Contains(report, want) {
			t.Errorf("report %q does not mention %q", report, want)
		}
	}
}

func TestDoctorReportModel(t *testing.T) {
	srv := fakeModelServer(t, "qwen")
	lines, err := doctorReport(context.Background(), app.AgentConfig{Endpoint: srv.URL, Model: "qwen", Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(lines, "\n"), "qwen is ready") {
		t.Errorf("report = %v", lines)
	}
	if _, err := doctorReport(context.Background(), app.AgentConfig{Endpoint: srv.URL, Model: "missing", Timeout: time.Second}); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Errorf("error = %v", err)
	}
}

func TestDoctorReportNoServer(t *testing.T) {
	srv := fakeModelServer(t)
	url := srv.URL
	srv.Close()
	lines, err := doctorReport(context.Background(), app.AgentConfig{Endpoint: url, Timeout: 100 * time.Millisecond})
	if err == nil {
		t.Fatal("a dead server was reported as ready")
	}
	if !strings.Contains(strings.Join(lines, "\n"), "local AI:") {
		t.Errorf("report = %v", lines)
	}
}

func TestDoctorReportOllamaCapabilities(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			fmt.Fprint(w, `{"models":[{"name":"llava:latest"}]}`)
		case "/api/show":
			fmt.Fprint(w, `{"capabilities":["completion","vision"]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	lines, err := doctorReport(context.Background(), app.AgentConfig{Endpoint: srv.URL, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	report := strings.Join(lines, "\n")
	for _, want := range []string{"ollama", srv.URL, "native /api/chat", "llava:latest", "capabilities: completion, vision", "no native tool calls"} {
		if !strings.Contains(report, want) {
			t.Errorf("report %q does not mention %q", report, want)
		}
	}
}

func TestDoctorReportOpenAIHasNoCapabilities(t *testing.T) {
	srv := fakeModelServer(t, "qwen")
	lines, err := doctorReport(context.Background(), app.AgentConfig{Endpoint: srv.URL, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	report := strings.Join(lines, "\n")
	if !strings.Contains(report, "OpenAI-compatible") || !strings.Contains(report, "capabilities: not reported") {
		t.Errorf("report = %q", report)
	}
}

func TestToolRefusalHint(t *testing.T) {
	hint := toolRefusalHint("read-only", "not authorized: decision deny")
	for _, want := range []string{"read-only", "perekat agent policy workspace", "Workspace"} {
		if !strings.Contains(hint, want) {
			t.Errorf("hint %q does not mention %q", hint, want)
		}
	}
	if got := toolRefusalHint("workspace", "not authorized"); got != "" {
		t.Errorf("a workspace refusal got the read-only hint: %q", got)
	}
	if got := toolRefusalHint("read-only", "dial unix: connection refused"); got != "" {
		t.Errorf("a network error got the read-only hint: %q", got)
	}
}

func TestModelLine(t *testing.T) {
	if got := modelLine(nil); got != "(no models loaded)" {
		t.Errorf("empty line = %q", got)
	}
	if got := modelLine([]string{"a", "b"}); got != "a, b" {
		t.Errorf("line = %q", got)
	}
}
