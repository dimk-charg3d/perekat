package llm

import (
	"context"
	"sync"
	"time"
)

// Candidate is one address to probe during discovery.
type Candidate struct {
	BaseURL string
	Kind    Kind
}

// DefaultCandidates are the local servers Perekat looks for: Ollama, a
// llama.cpp server and LM Studio.
func DefaultCandidates() []Candidate {
	return []Candidate{
		{BaseURL: "http://127.0.0.1:11434", Kind: KindOllama},
		{BaseURL: "http://127.0.0.1:8080", Kind: KindOpenAI},
		{BaseURL: "http://127.0.0.1:1234", Kind: KindOpenAI},
	}
}

// DiscoverOptions configure a discovery pass.
type DiscoverOptions struct {
	// Candidates defaults to DefaultCandidates.
	Candidates []Candidate
	// Timeout bounds one probe. It defaults to 400ms: a missing server on
	// loopback refuses at once, a hung one must not stall the command.
	Timeout time.Duration
	// AllowLAN permits non-loopback candidates.
	AllowLAN bool
}

// Endpoint is a model server that answered.
type Endpoint struct {
	Kind    Kind
	BaseURL string
	Models  []string
}

// Discover probes the candidates in parallel and returns those that answered,
// in candidate order. A probe that fails is simply absent: discovery never
// reports an error.
func Discover(ctx context.Context, opts DiscoverOptions) []Endpoint {
	candidates := opts.Candidates
	if candidates == nil {
		candidates = DefaultCandidates()
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 400 * time.Millisecond
	}
	found := make([]*Endpoint, len(candidates))
	var wg sync.WaitGroup
	for i, cand := range candidates {
		wg.Add(1)
		go func() {
			defer wg.Done()
			probeCtx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			ep, err := probe(probeCtx, cand, opts.AllowLAN)
			if err == nil {
				found[i] = ep
			}
		}()
	}
	wg.Wait()
	out := make([]Endpoint, 0, len(found))
	for _, ep := range found {
		if ep != nil {
			out = append(out, *ep)
		}
	}
	return out
}

// probe asks one candidate for its models.
func probe(ctx context.Context, cand Candidate, allowLAN bool) (*Endpoint, error) {
	opts := Options{Timeout: 0, AllowLAN: allowLAN}
	var provider Provider
	var err error
	switch cand.Kind {
	case KindOllama:
		provider, err = NewOllama(cand.BaseURL, opts)
	default:
		provider, err = NewOpenAI(cand.BaseURL, opts)
	}
	if err != nil {
		return nil, err
	}
	models, err := provider.Models(ctx)
	if err != nil {
		return nil, err
	}
	return &Endpoint{Kind: cand.Kind, BaseURL: provider.BaseURL(), Models: models}, nil
}
