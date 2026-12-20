package llm

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// stubProvider is a scripted model server for chain tests.
type stubProvider struct {
	name string

	calls   int
	lastReq Request
	models  []string
	// errs are returned one per Chat before the provider settles into resp.
	errs []error
	resp Response
	// block waits for the context, as a hung server does.
	block bool
	// emit is streamed before the answer or the error.
	emit string
}

func (p *stubProvider) Kind() Kind      { return KindOpenAI }
func (p *stubProvider) BaseURL() string { return "http://" + p.name }
func (p *stubProvider) Models(context.Context) ([]string, error) {
	if p.models == nil {
		return nil, errors.New("no models")
	}
	return p.models, nil
}

func (p *stubProvider) Chat(ctx context.Context, req Request, onText func(string)) (Response, error) {
	p.calls++
	p.lastReq = req
	if p.block {
		<-ctx.Done()
		return Response{}, ctx.Err()
	}
	if p.emit != "" && onText != nil {
		onText(p.emit)
	}
	if len(p.errs) > 0 {
		err := p.errs[0]
		p.errs = p.errs[1:]
		return Response{}, err
	}
	return p.resp, nil
}

func TestChainFallsBackOn429(t *testing.T) {
	fast := &stubProvider{name: "fast", errs: []error{&StatusError{Provider: "openai", Status: http.StatusTooManyRequests, Body: "slow down"}}}
	backup := &stubProvider{name: "backup", resp: textResponse("from the backup")}
	var logs []string
	chain := NewChain([]Target{
		{Name: "fast", Provider: fast, Model: "small"},
		{Name: "backup", Provider: backup, Model: "big"},
	}, ChainOptions{
		Logf: func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) },
	})
	resp, err := chain.Chat(context.Background(), Request{Model: "asked"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Message.Text() != "from the backup" {
		t.Errorf("answer = %q", resp.Message.Text())
	}
	if fast.calls != 1 || backup.calls != 1 {
		t.Errorf("calls fast=%d backup=%d", fast.calls, backup.calls)
	}
	if fast.lastReq.Model != "small" || backup.lastReq.Model != "big" {
		t.Errorf("models fast=%q backup=%q", fast.lastReq.Model, backup.lastReq.Model)
	}
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "429") || !strings.Contains(joined, "falling back to backup") {
		t.Errorf("logs = %q", joined)
	}
}

func TestChainFallsBackOnTimeout(t *testing.T) {
	fast := &stubProvider{name: "fast", block: true}
	backup := &stubProvider{name: "backup", resp: textResponse("quick answer")}
	chain := NewChain([]Target{
		{Name: "fast", Provider: fast},
		{Name: "backup", Provider: backup},
	}, ChainOptions{PerTryTimeout: 20 * time.Millisecond})
	start := time.Now()
	resp, err := chain.Chat(context.Background(), Request{Model: "m"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("fallback took %v", time.Since(start))
	}
	if resp.Message.Text() != "quick answer" || backup.calls != 1 {
		t.Errorf("answer = %q, backup calls = %d", resp.Message.Text(), backup.calls)
	}
}

func TestChainDoesNotFallBackOnBadRequest(t *testing.T) {
	bad := &StatusError{Provider: "openai", Status: http.StatusBadRequest, Body: "bad schema"}
	fast := &stubProvider{name: "fast", errs: []error{bad}}
	backup := &stubProvider{name: "backup", resp: textResponse("should not run")}
	chain := NewChain([]Target{
		{Provider: fast}, {Provider: backup},
	}, ChainOptions{})
	_, err := chain.Chat(context.Background(), Request{Model: "m"}, nil)
	var status *StatusError
	if !errors.As(err, &status) || status.Status != http.StatusBadRequest {
		t.Fatalf("error = %v", err)
	}
	if backup.calls != 0 {
		t.Errorf("the backup ran for a bad request: %d calls", backup.calls)
	}
}

func TestChainRetriesTheSameTarget(t *testing.T) {
	fast := &stubProvider{name: "fast", errs: []error{
		&StatusError{Provider: "openai", Status: http.StatusTooManyRequests},
		&StatusError{Provider: "openai", Status: http.StatusServiceUnavailable},
	}, resp: textResponse("third time")}
	backup := &stubProvider{name: "backup", resp: textResponse("unused")}
	chain := NewChain([]Target{{Provider: fast}, {Provider: backup}}, ChainOptions{Retries: 2})
	resp, err := chain.Chat(context.Background(), Request{Model: "m"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Message.Text() != "third time" || fast.calls != 3 || backup.calls != 0 {
		t.Errorf("answer = %q, fast=%d backup=%d", resp.Message.Text(), fast.calls, backup.calls)
	}
}

func TestChainDoesNotFallBackAfterStreaming(t *testing.T) {
	fast := &stubProvider{name: "fast", emit: "partial ", errs: []error{&StatusError{Provider: "openai", Status: http.StatusTooManyRequests}}}
	backup := &stubProvider{name: "backup", resp: textResponse("repeated")}
	chain := NewChain([]Target{{Provider: fast}, {Provider: backup}}, ChainOptions{})
	var got strings.Builder
	_, err := chain.Chat(context.Background(), Request{Model: "m"}, func(s string) { got.WriteString(s) })
	if err == nil || !errors.Is(err, errStreamStarted) {
		t.Fatalf("error = %v", err)
	}
	if backup.calls != 0 {
		t.Errorf("the backup repeated a started answer")
	}
	if got.String() != "partial " {
		t.Errorf("streamed = %q", got.String())
	}
}

func TestChainStopsWhenContextIsCanceled(t *testing.T) {
	fast := &stubProvider{name: "fast", block: true}
	backup := &stubProvider{name: "backup", resp: textResponse("late")}
	chain := NewChain([]Target{{Provider: fast}, {Provider: backup}}, ChainOptions{PerTryTimeout: time.Second})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(10 * time.Millisecond)
		cancel()
	}()
	_, err := chain.Chat(ctx, Request{Model: "m"}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v", err)
	}
	if backup.calls != 0 {
		t.Errorf("the backup ran after cancellation")
	}
}

func TestChainModelsFallsBack(t *testing.T) {
	fast := &stubProvider{name: "fast"}
	backup := &stubProvider{name: "backup", models: []string{"qwen"}}
	chain := NewChain([]Target{{Provider: fast}, {Provider: backup}}, ChainOptions{})
	models, err := chain.Models(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0] != "qwen" {
		t.Errorf("models = %v", models)
	}
}
