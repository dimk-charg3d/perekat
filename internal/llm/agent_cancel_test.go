package llm

import (
	"context"
	"errors"
	"testing"
)

// cancelProvider cancels the run while it answers.
type cancelProvider struct {
	cancel context.CancelFunc
	calls  int
}

func (p *cancelProvider) Kind() Kind      { return KindOpenAI }
func (p *cancelProvider) BaseURL() string { return "http://127.0.0.1:1" }
func (p *cancelProvider) Models(context.Context) ([]string, error) {
	return []string{"fake"}, nil
}
func (p *cancelProvider) Chat(context.Context, Request, func(string)) (Response, error) {
	p.calls++
	p.cancel()
	return toolCallResponse("t", `{}`), nil
}

func TestAgentStopsOnContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	provider := &scriptProvider{responses: []Response{textResponse("never")}}
	if _, err := (&Agent{Provider: provider, Model: "fake"}).Ask(ctx, "hi"); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v", err)
	}
	if len(provider.requests) != 0 {
		t.Errorf("the model was asked with a canceled context")
	}
}

func TestAgentStopsBetweenToolSteps(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	provider := &cancelProvider{cancel: cancel}
	tools := &fakeTools{result: "ok"}
	_, err := (&Agent{Provider: provider, Model: "fake", Tools: tools}).Ask(ctx, "go")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v", err)
	}
	if provider.calls != 1 {
		t.Errorf("model calls = %d, want 1", provider.calls)
	}
	if len(tools.calls) != 1 {
		t.Errorf("tool calls = %d, want 1", len(tools.calls))
	}
}

func TestAgentUsesPromptCache(t *testing.T) {
	provider := &scriptProvider{responses: []Response{textResponse("one"), textResponse("two")}}
	tools := &fakeTools{result: "ok"}
	cache := NewPromptCache()
	agent := &Agent{Provider: provider, Model: "fake", Tools: tools, Cache: cache, ToolsKey: "runner"}
	for i := 0; i < 2; i++ {
		if _, err := agent.Ask(context.Background(), "hi"); err != nil {
			t.Fatal(err)
		}
	}
	hits, misses := cache.Stats()
	if misses != 2 { // one prompt, one tool list
		t.Errorf("misses = %d, want 2", misses)
	}
	if hits != 2 { // second run reuses both
		t.Errorf("hits = %d, want 2", hits)
	}
}
