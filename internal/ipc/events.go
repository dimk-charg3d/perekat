package ipc

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/charg3d/perekat/internal/core"
	"github.com/charg3d/perekat/internal/event"
)

// eventHeartbeat is how often an idle event stream sends a comment, so a
// proxy or a phone's web view notices that the connection is still alive.
const eventHeartbeat = 15 * time.Second

// registerEventRoutes exposes the daemon's event bus as server-sent events.
func registerEventRoutes(c *core.Core) []route {
	return []route{
		{http.MethodGet, "/events", func(w http.ResponseWriter, r *http.Request) {
			serveEvents(w, r, c.Events(), eventHeartbeat)
		}},
	}
}

// eventTopics reads the topic filter from ?topics=a,b and repeated ?topic=a.
// No filter means every topic.
func eventTopics(r *http.Request) []event.Topic {
	q := r.URL.Query()
	var names []string
	for _, list := range q["topics"] {
		names = append(names, strings.Split(list, ",")...)
	}
	names = append(names, q["topic"]...)

	seen := make(map[string]bool, len(names))
	var topics []event.Topic
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		topics = append(topics, event.Topic(name))
	}
	return topics
}

// serveEvents writes the subscribed events until the client goes away or the
// subscription ends. Every event is one "data:" line of JSON; idle time is
// filled with comment heartbeats.
func serveEvents(w http.ResponseWriter, r *http.Request, bus *event.Bus, heartbeat time.Duration) {
	ch, cancel := bus.SubscribeTopics(eventTopics(r)...)
	defer cancel()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	if _, err := fmt.Fprint(w, ": connected\n\n"); err != nil || rc.Flush() != nil {
		return
	}

	ticker := time.NewTicker(heartbeat)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case env, ok := <-ch:
			if !ok {
				return
			}
			data, err := json.Marshal(struct {
				Topic   event.Topic `json:"topic"`
				At      string      `json:"at"`
				Payload any         `json:"payload,omitempty"`
			}{env.Topic, env.At.Format(time.RFC3339Nano), env.Payload})
			if err != nil {
				// A payload that cannot be encoded is not worth ending the
				// stream over; the next event may encode fine.
				continue
			}
			if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", env.Topic, data); err != nil || rc.Flush() != nil {
				return
			}
		case <-ticker.C:
			if _, err := fmt.Fprint(w, ": heartbeat\n\n"); err != nil || rc.Flush() != nil {
				return
			}
		}
	}
}
