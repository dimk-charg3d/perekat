package ipc

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/event"
)

// TestEventsStreamsAndFilters checks that one subscription carries only the
// requested topics and that the payload reaches the client as JSON.
func TestEventsStreamsAndFilters(t *testing.T) {
	c := newTestCore(t)
	srv := httptest.NewServer(Handler(c))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/events?topics=device.connected", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("status = %d, content type = %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	lines := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()

	c.Events().PublishTopic(event.TopicDeviceConnected, map[string]string{"id": "d1"})

	var data string
	deadline := time.After(2 * time.Second)
	for data == "" {
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatal("stream ended before an event")
			}
			if after, found := strings.CutPrefix(line, "data: "); found {
				data = after
			}
		case <-deadline:
			t.Fatal("no event arrived")
		}
	}
	var msg struct {
		Topic   string            `json:"topic"`
		Payload map[string]string `json:"payload"`
	}
	if err := json.Unmarshal([]byte(data), &msg); err != nil {
		t.Fatalf("event data %q: %v", data, err)
	}
	if msg.Topic != string(event.TopicDeviceConnected) || msg.Payload["id"] != "d1" {
		t.Fatalf("event = %+v", msg)
	}

	// A topic outside the filter must not arrive.
	c.Events().PublishTopic(event.TopicSettingsChanged, 1)
	select {
	case line := <-lines:
		if strings.HasPrefix(line, "data: ") {
			t.Fatalf("filtered topic arrived: %q", line)
		}
	case <-time.After(100 * time.Millisecond):
	}
}

// TestEventsUsesDefaultMessageEvents guards the web interface: events.js
// listens with EventSource.onmessage, which the browser only calls for
// unnamed events; the topic already travels inside the JSON payload.
func TestEventsUsesDefaultMessageEvents(t *testing.T) {
	c := newTestCore(t)
	srv := httptest.NewServer(Handler(c))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	lines := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	c.Events().PublishTopic(event.TopicDeviceConnected, map[string]string{"id": "d1"})

	deadline := time.After(2 * time.Second)
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatal("stream ended before an event")
			}
			if strings.HasPrefix(line, "event: ") {
				t.Fatalf("the event is named %q; onmessage never receives it", line)
			}
			if strings.HasPrefix(line, "data: ") {
				return
			}
		case <-deadline:
			t.Fatal("no event arrived")
		}
	}
}

// TestEventsHeartbeatAndShutdown checks that an idle stream sends comments and
// that cancelling the request stops the handler.
func TestEventsHeartbeatAndShutdown(t *testing.T) {
	c := newTestCore(t)
	rec := httptest.NewRecorder()
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/events", nil).WithContext(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		serveEvents(rec, req, c.Events(), 5*time.Millisecond)
	}()

	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("the stream did not stop after the request ended")
	}
	if body := rec.Body.String(); !strings.Contains(body, ": heartbeat") {
		t.Fatalf("no heartbeat in %q", body)
	}
}

func TestEventTopicsFromQuery(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/events?topics=device.connected,link.closed&topic=task.state", nil)
	got := eventTopics(req)
	want := []event.Topic{event.TopicDeviceConnected, event.TopicLinkClosed, event.TopicTaskState}
	if len(got) != len(want) {
		t.Fatalf("topics = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("topics = %v, want %v", got, want)
		}
	}
	if topics := eventTopics(httptest.NewRequest(http.MethodGet, "/events", nil)); topics != nil {
		t.Fatalf("topics without a filter = %v, want nil (all)", topics)
	}
}
