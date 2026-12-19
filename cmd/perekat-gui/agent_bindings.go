// The Agents page bindings that were missing from the window: the screen of a
// device, the Android devices over adb, the local models and one question to
// them. Each one reuses the daemon's own code instead of a second version of
// it: the local API client for the screen and adb, and internal/app for the
// model, exactly as "perekat ask" and "perekat llm doctor" do.

package main

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/charg3d/perekat/internal/adb"
	"github.com/charg3d/perekat/internal/app"
	"github.com/charg3d/perekat/internal/llm"
	"github.com/charg3d/perekat/internal/mcp"
)

// askDeltaEvent is the Wails event that carries one piece of a streamed
// answer; agents/data.js listens on the same name.
const askDeltaEvent = "agent:ask:delta"

// ModelEndpoint is one local model server as the Agents page shows it. The
// field names are the page's: llm.Endpoint itself has no JSON tags and would
// arrive as "BaseURL" and "Models".
type ModelEndpoint struct {
	Kind    string   `json:"kind"`
	BaseURL string   `json:"baseURL"`
	Models  []string `json:"models"`
}

// modelEndpoints maps the discovered servers to the page's shape. A server
// with no models loaded still gets an empty list, never null.
func modelEndpoints(endpoints []llm.Endpoint) []ModelEndpoint {
	out := make([]ModelEndpoint, 0, len(endpoints))
	for _, ep := range endpoints {
		models := ep.Models
		if models == nil {
			models = []string{}
		}
		out = append(out, ModelEndpoint{Kind: string(ep.Kind), BaseURL: ep.BaseURL, Models: models})
	}
	return out
}

// LLMModels lists the local model servers that answer. It is the discovery of
// "perekat llm doctor" without the report: the page shows the address and the
// number of models itself.
func (a *App) LLMModels() ([]ModelEndpoint, error) {
	endpoints, err := app.LocalEndpoints(a.callContext(), app.AgentConfig{})
	if err != nil {
		return []ModelEndpoint{}, err
	}
	return modelEndpoints(endpoints), nil
}

// ADBDevices lists the Android devices reachable over adb.
func (a *App) ADBDevices() ([]adb.Device, error) {
	devices, err := a.client.ADBDevices(a.callContext())
	if devices == nil {
		devices = []adb.Device{}
	}
	return devices, err
}

// Screen takes one frame of a device and answers a data URI the page can put
// into an <img>. An empty device means this machine.
func (a *App) Screen(device string) (string, error) {
	data, err := a.client.Screen(a.callContext(), device, 0, 0)
	if err != nil {
		return "", err
	}
	return imageDataURI(data), nil
}

// imageDataURI wraps a picture as a data URI, naming its real type rather
// than assuming PNG.
func imageDataURI(data []byte) string {
	typ := http.DetectContentType(data)
	if !strings.HasPrefix(typ, "image/") {
		typ = "image/png"
	}
	return "data:" + typ + ";base64," + base64.StdEncoding.EncodeToString(data)
}

// AskRequest is one question to the local model, as the Agents page sends it:
// the text, the device it is about (a default for the tools) and the server
// and model chosen in the page, either of which may be empty to discover.
type AskRequest struct {
	Question string `json:"question"`
	Device   string `json:"device"`
	Endpoint string `json:"endpoint"`
	Model    string `json:"model"`
}

// AskAnswer is what the page shows: the model's text.
type AskAnswer struct {
	Text string `json:"text"`
}

// Ask asks the local model a question, with the daemon's tools when they can
// be opened, as "perekat ask" does. The answer streams to the page while it is
// written, and is returned whole as well.
func (a *App) Ask(req AskRequest) (AskAnswer, error) {
	question := strings.TrimSpace(req.Question)
	if question == "" {
		return AskAnswer{}, errors.New("no question given")
	}
	ctx := a.callContext()
	tools, closeTools := a.askTools(ctx, req.Device)
	defer closeTools()
	ai, err := app.NewLocalAI(ctx, app.AgentConfig{Endpoint: req.Endpoint, Model: req.Model}, tools)
	if err != nil {
		return AskAnswer{}, err
	}
	answer, err := a.askModel(ctx, ai, question)
	return AskAnswer{Text: answer}, err
}

// textAsker is the part of the local AI that Ask uses, so a test can watch
// what is passed to it without a model server.
type textAsker interface {
	Ask(ctx context.Context, question string, images []llm.Image, onText func(string)) (string, error)
}

// askModel runs one question and streams its text to the page.
func (a *App) askModel(ctx context.Context, ai textAsker, question string) (string, error) {
	return ai.Ask(ctx, question, nil, a.askText())
}

// askText is the emitter of streamed answer text: one Wails event per delta,
// which the page subscribes to. An empty delta and an app without a window are
// both quiet.
func (a *App) askText() func(string) {
	return func(delta string) {
		if delta == "" {
			return
		}
		if a.events != nil {
			a.events(askDeltaEvent, delta)
			return
		}
		if a.ctx != nil {
			runtime.EventsEmit(a.ctx, askDeltaEvent, delta)
		}
	}
}

// askTools opens the daemon's MCP tools for one question. Tools are optional:
// without a reachable daemon the model still answers, without them.
func (a *App) askTools(ctx context.Context, device string) (llm.ToolRunner, func()) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	tools, err := app.OpenMCPTools(ctx, mcp.NewClient(a.client), log)
	if err != nil {
		return nil, func() {}
	}
	return app.WithDevice(tools, device), func() { _ = tools.Close() }
}
