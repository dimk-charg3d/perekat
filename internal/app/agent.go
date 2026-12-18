// Package app assembles the daemon and the local services it exposes.
package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/charg3d/perekat/internal/llm"
)

// DefaultAskTimeout bounds one question. A local model may think for a while,
// but a dead server must not stall the caller forever.
const DefaultAskTimeout = 5 * time.Minute

// AgentConfig selects the local model server and the model to use.
type AgentConfig struct {
	// Endpoint is a server root such as http://127.0.0.1:8080. Empty means
	// discover the usual local ports.
	Endpoint string
	// Kind forces the API family of Endpoint; empty tries both.
	Kind llm.Kind
	// Model picks a model; empty takes the server's first one.
	Model string
	// AllowLAN permits a non-loopback Endpoint. It comes from explicit
	// configuration only.
	AllowLAN bool
	// Timeout bounds one completion. Zero means DefaultAskTimeout for a
	// question and a short probe during discovery.
	Timeout time.Duration
	// MaxSteps bounds the agent loop. Zero means llm.DefaultMaxSteps.
	MaxSteps int
	// System replaces the default system prompt.
	System string
	// candidates overrides the discovery ports in tests.
	candidates []llm.Candidate
}

// probeTimeout is how long one discovery probe may take.
func probeTimeout(timeout time.Duration) time.Duration {
	if timeout > 0 && timeout < time.Second {
		return timeout
	}
	return 400 * time.Millisecond
}

// chatTimeout is how long one question may take.
func chatTimeout(timeout time.Duration) time.Duration {
	if timeout > 0 {
		return timeout
	}
	return DefaultAskTimeout
}

// NewProvider builds a client for one API family.
func NewProvider(kind llm.Kind, baseURL string, cfg AgentConfig) (llm.Provider, error) {
	opts := llm.Options{Timeout: chatTimeout(cfg.Timeout), AllowLAN: cfg.AllowLAN}
	if kind == llm.KindOllama {
		return llm.NewOllama(baseURL, opts)
	}
	return llm.NewOpenAI(baseURL, opts)
}

// LocalEndpoints finds the model servers to use: the configured one, or every
// server on the usual loopback ports. It never waits on a dead server longer
// than a probe timeout.
func LocalEndpoints(ctx context.Context, cfg AgentConfig) ([]llm.Endpoint, error) {
	if cfg.Endpoint == "" {
		found := llm.Discover(ctx, llm.DiscoverOptions{Candidates: cfg.candidates, Timeout: probeTimeout(cfg.Timeout), AllowLAN: cfg.AllowLAN})
		if len(found) == 0 {
			return nil, llm.ErrNoModelServer
		}
		return found, nil
	}
	base, err := llm.ValidateBaseURL(cfg.Endpoint, cfg.AllowLAN)
	if err != nil {
		return nil, err
	}
	kinds := []llm.Kind{llm.KindOpenAI, llm.KindOllama}
	if cfg.Kind != "" {
		kinds = []llm.Kind{cfg.Kind}
	}
	var lastErr error
	for _, kind := range kinds {
		provider, err := NewProvider(kind, base, cfg)
		if err != nil {
			return nil, err
		}
		probeCtx, cancel := context.WithTimeout(ctx, probeTimeout(cfg.Timeout))
		models, err := provider.Models(probeCtx)
		cancel()
		if err == nil {
			return []llm.Endpoint{{Kind: kind, BaseURL: provider.BaseURL(), Models: models}}, nil
		}
		lastErr = err
	}
	return nil, fmt.Errorf("no local model server answers at %s: %w", base, lastErr)
}

// PickModel chooses an endpoint and a model. A name without a tag matches the
// tagged variants Ollama lists, so "llava" finds "llava:latest".
func PickModel(endpoints []llm.Endpoint, model string) (llm.Endpoint, string, error) {
	if model != "" {
		for _, ep := range endpoints {
			for _, name := range ep.Models {
				if modelMatches(name, model) {
					return ep, name, nil
				}
			}
		}
		return llm.Endpoint{}, "", fmt.Errorf("model %q is not served here; available: %s", model, modelList(endpoints))
	}
	for _, ep := range endpoints {
		if len(ep.Models) > 0 {
			return ep, ep.Models[0], nil
		}
	}
	return llm.Endpoint{}, "", fmt.Errorf("a local model server answered but has no models loaded")
}

// modelMatches reports whether a served model answers to a wanted name.
func modelMatches(name, want string) bool {
	return name == want || strings.HasPrefix(name, want+":")
}

// modelList renders every model of every endpoint.
func modelList(endpoints []llm.Endpoint) string {
	var names []string
	for _, ep := range endpoints {
		names = append(names, ep.Models...)
	}
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

// LocalAI is the agent service: a local model plus the tools it may call.
type LocalAI struct {
	Provider llm.Provider
	Model    string
	Tools    llm.ToolRunner
	MaxSteps int
	System   string
	// OnToolResult is told after a tool ran, so the caller can explain a
	// refusal to the person without hiding it from the model.
	OnToolResult func(llm.ToolCall, string, error)
}

// NewLocalAI discovers a server and picks a model. Tools may be nil.
func NewLocalAI(ctx context.Context, cfg AgentConfig, tools llm.ToolRunner) (*LocalAI, error) {
	endpoints, err := LocalEndpoints(ctx, cfg)
	if err != nil {
		return nil, err
	}
	ep, model, err := PickModel(endpoints, cfg.Model)
	if err != nil {
		return nil, err
	}
	provider, err := NewProvider(ep.Kind, ep.BaseURL, cfg)
	if err != nil {
		return nil, err
	}
	return &LocalAI{Provider: provider, Model: model, Tools: tools, MaxSteps: cfg.MaxSteps, System: cfg.System}, nil
}

// Ask runs one question through the agent loop. images may be nil; onText may
// be nil when the caller wants the complete answer only.
func (a *LocalAI) Ask(ctx context.Context, question string, images []llm.Image, onText func(string)) (string, error) {
	agent := &llm.Agent{
		Provider:     a.Provider,
		Model:        a.Model,
		Tools:        a.Tools,
		MaxSteps:     a.MaxSteps,
		System:       a.System,
		OnText:       onText,
		OnToolResult: a.OnToolResult,
	}
	return agent.Ask(ctx, question, images...)
}
