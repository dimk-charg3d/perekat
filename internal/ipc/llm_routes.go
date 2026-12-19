package ipc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// ModelEndpoint is one local model server as the Agents page shows it. The
// field names are the page's: llm.Endpoint itself has no JSON tags.
type ModelEndpoint struct {
	Kind    string   `json:"kind"`
	BaseURL string   `json:"baseURL"`
	Models  []string `json:"models"`
}

// LLMRequest is one question from the Agents page: the text, the device it is
// about (a default for the tools) and the server and model chosen in the page,
// either of which may be empty to discover.
type LLMRequest struct {
	Question string `json:"question"`
	Device   string `json:"device"`
	Endpoint string `json:"endpoint"`
	Model    string `json:"model"`
}

// LLMAnswer is the complete answer to a question.
type LLMAnswer struct {
	Text  string `json:"text"`
	Image string `json:"image,omitempty"`
}

// LLMEvent is one server-sent event of an answer: a piece of text as it is
// written, the whole text, a picture, or a failure.
type LLMEvent struct {
	Delta string `json:"delta,omitempty"`
	Text  string `json:"text,omitempty"`
	Image string `json:"image,omitempty"`
	Error string `json:"error,omitempty"`
}

// LLMBackend is the local model the /llm routes use. internal/app implements
// it: the IPC package cannot import app (app imports ipc), so the daemon hands
// it in through WithLLM.
type LLMBackend interface {
	Models(ctx context.Context) ([]ModelEndpoint, error)
	Ask(ctx context.Context, req LLMRequest, onEvent func(LLMEvent)) (LLMAnswer, error)
}

// registerLLMRoutes exposes the local model to the Agents page. Without a
// backend the routes answer 503, like the MCP ones, so the page reports the
// feature as missing instead of seeing a 404.
func registerLLMRoutes(backend LLMBackend) []route {
	unavailable := func(w http.ResponseWriter) bool {
		if backend != nil {
			return false
		}
		WriteError(w, http.StatusServiceUnavailable, "unavailable", "local AI is not configured")
		return true
	}
	return []route{
		{http.MethodGet, "/llm/models", func(w http.ResponseWriter, r *http.Request) {
			if unavailable(w) {
				return
			}
			models, err := backend.Models(r.Context())
			if err != nil {
				WriteError(w, http.StatusBadGateway, "llm_failed", err.Error())
				return
			}
			if models == nil {
				models = []ModelEndpoint{}
			}
			writeJSON(w, models)
		}},
		{http.MethodPost, "/llm/ask", func(w http.ResponseWriter, r *http.Request) {
			if unavailable(w) {
				return
			}
			var req LLMRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				WriteError(w, http.StatusBadRequest, "bad_request", err.Error())
				return
			}
			if strings.TrimSpace(req.Question) == "" {
				WriteError(w, http.StatusBadRequest, "bad_request", "no question given")
				return
			}
			serveAsk(w, r, backend, req)
		}},
	}
}

// serveAsk streams one answer as server-sent events, the shape the Agents page
// reads: "data:" JSON lines of delta, text, image or error, ended by [DONE].
// The headers go out first, so a failure of the model becomes an error event
// instead of an HTTP status the page could not see.
func serveAsk(w http.ResponseWriter, r *http.Request, backend LLMBackend, req LLMRequest) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)

	send := func(ev LLMEvent) error {
		data, err := json.Marshal(ev)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
			return err
		}
		return rc.Flush()
	}

	answer, err := backend.Ask(r.Context(), req, func(ev LLMEvent) { _ = send(ev) })
	if err != nil {
		_ = send(LLMEvent{Error: err.Error()})
		return
	}
	if answer.Text != "" {
		_ = send(LLMEvent{Text: answer.Text})
	}
	if answer.Image != "" {
		_ = send(LLMEvent{Image: answer.Image})
	}
	if _, err := fmt.Fprint(w, "data: [DONE]\n\n"); err == nil {
		_ = rc.Flush()
	}
}
