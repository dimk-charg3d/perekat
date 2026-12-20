package llm

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"time"
)

// Target is one model on one local server: a link of a fallback chain.
type Target struct {
	// Name labels the target in logs. It defaults to the model name, then to
	// the server address.
	Name string
	// Provider is the server to talk to.
	Provider Provider
	// Model overrides Request.Model for this target. Empty keeps the model
	// the caller asked for.
	Model string
}

// label names a target in a log line.
func (t Target) label() string {
	switch {
	case t.Name != "":
		return t.Name
	case t.Model != "":
		return t.Model
	case t.Provider != nil:
		return t.Provider.BaseURL()
	default:
		return "target"
	}
}

// Profile is a named model setup: the first target is the fast local model,
// the rest are backups. A profile is just an ordered list; Chain gives it the
// fallback behavior.
type Profile struct {
	Name    string
	Targets []Target
}

// Chain builds the fallback chain of a profile.
func (p Profile) Chain(opts ChainOptions) *Chain { return NewChain(p.Targets, opts) }

// ChainOptions tune a Chain.
type ChainOptions struct {
	// PerTryTimeout bounds one attempt. Zero leaves the caller's context in
	// charge.
	PerTryTimeout time.Duration
	// Retries is how many extra attempts one target gets before the chain
	// moves on. Zero means one attempt per target.
	Retries int
	// Backoff waits between attempts of the same target. The wait stops early
	// when the context ends.
	Backoff time.Duration
	// Logf receives one line per failed attempt and per fallback, with the
	// reason. Nil is quiet.
	Logf func(format string, args ...any)
}

// errStreamStarted marks a failure after the answer already reached the
// caller: another server must not repeat the text.
var errStreamStarted = errors.New("answer already started streaming")

// Chain tries an ordered list of targets and falls back when another server
// may succeed: a timeout, HTTP 429, a 5xx or a transport error. A bad request
// (400, 401, 404) is not retried because every server would reject it the same
// way. Chain implements Provider.
type Chain struct {
	targets []Target
	opts    ChainOptions
}

// NewChain builds a chain. The first usable target is the primary.
func NewChain(targets []Target, opts ChainOptions) *Chain {
	return &Chain{targets: append([]Target(nil), targets...), opts: opts}
}

// first returns the first target with a provider.
func (c *Chain) first() (Target, bool) {
	for _, t := range c.targets {
		if t.Provider != nil {
			return t, true
		}
	}
	return Target{}, false
}

// Kind implements Provider.
func (c *Chain) Kind() Kind {
	if t, ok := c.first(); ok {
		return t.Provider.Kind()
	}
	return KindOpenAI
}

// BaseURL implements Provider.
func (c *Chain) BaseURL() string {
	if t, ok := c.first(); ok {
		return t.Provider.BaseURL()
	}
	return ""
}

// Models implements Provider: the first server that answers lists its models.
func (c *Chain) Models(ctx context.Context) ([]string, error) {
	var errs []error
	for _, t := range c.targets {
		if t.Provider == nil {
			continue
		}
		models, err := t.Provider.Models(ctx)
		if err == nil {
			return models, nil
		}
		c.logf("llm: %s: listing models failed: %v", t.label(), err)
		errs = append(errs, fmt.Errorf("%s: %w", t.label(), err))
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	if len(errs) == 0 {
		return nil, ErrNoModelServer
	}
	return nil, errors.Join(errs...)
}

// Chat implements Provider. It returns the first answer a target produces,
// or the joined errors when every target failed.
func (c *Chain) Chat(ctx context.Context, req Request, onText func(string)) (Response, error) {
	if len(c.targets) == 0 {
		return Response{}, fmt.Errorf("llm: the fallback chain has no targets")
	}
	if err := ctx.Err(); err != nil {
		return Response{}, err
	}
	var errs []error
	for i, t := range c.targets {
		if t.Provider == nil {
			continue
		}
		resp, err := c.try(ctx, t, req, onText)
		if err == nil {
			return resp, nil
		}
		errs = append(errs, fmt.Errorf("%s: %w", t.label(), err))
		if !canFallback(ctx, err) {
			return Response{}, err
		}
		if next, ok := c.next(i); ok {
			c.logf("llm: %s failed (%v); falling back to %s", t.label(), err, next.label())
		}
	}
	if len(errs) == 1 {
		return Response{}, errs[0]
	}
	return Response{}, errors.Join(errs...)
}

// next returns the first usable target after i.
func (c *Chain) next(i int) (Target, bool) {
	for _, t := range c.targets[i+1:] {
		if t.Provider != nil {
			return t, true
		}
	}
	return Target{}, false
}

// try runs one target, retrying it for errors another attempt may fix.
func (c *Chain) try(ctx context.Context, t Target, req Request, onText func(string)) (Response, error) {
	attempts := c.opts.Retries + 1
	if attempts < 1 {
		attempts = 1
	}
	if t.Model != "" {
		req.Model = t.Model
	}
	emitted := false
	stream := onText
	if onText != nil {
		stream = func(s string) {
			emitted = true
			onText(s)
		}
	}
	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		attemptCtx := ctx
		cancel := context.CancelFunc(func() {})
		if c.opts.PerTryTimeout > 0 {
			attemptCtx, cancel = context.WithTimeout(ctx, c.opts.PerTryTimeout)
		}
		resp, err := t.Provider.Chat(attemptCtx, req, stream)
		cancel()
		if err == nil {
			return resp, nil
		}
		lastErr = err
		if emitted {
			return Response{}, errors.Join(errStreamStarted, err)
		}
		if !canFallback(ctx, err) || attempt == attempts {
			return resp, err
		}
		c.logf("llm: %s attempt %d failed (%v); retrying", t.label(), attempt, err)
		if !sleepContext(ctx, c.opts.Backoff) {
			return Response{}, ctx.Err()
		}
	}
	return Response{}, lastErr
}

// canFallback reports whether another server (or attempt) may succeed. The
// caller's context must still be alive: a canceled or expired call has no
// time left for a fallback.
func canFallback(ctx context.Context, err error) bool {
	if errors.Is(err, errStreamStarted) {
		return false
	}
	if ctx.Err() != nil {
		return false
	}
	var status *StatusError
	if errors.As(err, &status) {
		return status.Status == http.StatusTooManyRequests || status.Status >= 500
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	// A refused or reset connection is a transport error: the server may be
	// down while the next one is up.
	var urlErr *url.Error
	return errors.As(err, &urlErr)
}

// sleepContext waits d unless the context ends first. It reports whether the
// wait completed.
func sleepContext(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// logf writes a chain log line when the caller asked for logs.
func (c *Chain) logf(format string, args ...any) {
	if c.opts.Logf != nil {
		c.opts.Logf(format, args...)
	}
}
