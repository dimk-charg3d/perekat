package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"

	"github.com/charg3d/perekat/internal/ipc"
	"github.com/charg3d/perekat/internal/llm"
	"github.com/charg3d/perekat/internal/mcp"
)

// localLLM is the local model behind the daemon's /llm routes. It is the same
// service the Agents page of the window uses: discovery for the model list and
// one question with the daemon's MCP tools.
type localLLM struct{}

// newLocalLLM returns the backend for ipc.WithLLM.
func newLocalLLM() ipc.LLMBackend { return localLLM{} }

// Models lists the local model servers that answer.
func (localLLM) Models(ctx context.Context) ([]ipc.ModelEndpoint, error) {
	endpoints, err := LocalEndpoints(ctx, AgentConfig{})
	if err != nil {
		return []ipc.ModelEndpoint{}, err
	}
	out := make([]ipc.ModelEndpoint, 0, len(endpoints))
	for _, ep := range endpoints {
		models := ep.Models
		if models == nil {
			models = []string{}
		}
		out = append(out, ipc.ModelEndpoint{Kind: string(ep.Kind), BaseURL: ep.BaseURL, Models: models})
	}
	return out, nil
}

// Ask runs one question through the agent loop and reports every text delta.
func (l localLLM) Ask(ctx context.Context, req ipc.LLMRequest, onEvent func(ipc.LLMEvent)) (ipc.LLMAnswer, error) {
	question := strings.TrimSpace(req.Question)
	if question == "" {
		return ipc.LLMAnswer{}, errors.New("no question given")
	}
	tools, closeTools := l.tools(ctx, req.Device)
	defer closeTools()
	ai, err := NewLocalAI(ctx, AgentConfig{Endpoint: req.Endpoint, Model: req.Model}, tools)
	if err != nil {
		return ipc.LLMAnswer{}, err
	}
	var onText func(string)
	if onEvent != nil {
		onText = func(delta string) { onEvent(ipc.LLMEvent{Delta: delta}) }
	}
	answer, err := ai.Ask(ctx, question, nil, onText)
	if err != nil {
		return ipc.LLMAnswer{}, err
	}
	return ipc.LLMAnswer{Text: answer}, nil
}

// tools opens the daemon's MCP tools for one question. They are optional:
// without a reachable daemon the model still answers, without them.
func (localLLM) tools(ctx context.Context, device string) (llm.ToolRunner, func()) {
	client, err := ipc.NewClient()
	if err != nil {
		return nil, func() {}
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	tools, err := OpenMCPTools(ctx, mcp.NewClient(client), log)
	if err != nil {
		return nil, func() {}
	}
	return WithDevice(tools, device), func() { _ = tools.Close() }
}
