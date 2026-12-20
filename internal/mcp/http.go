package mcp

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Defaults of the Streamable HTTP server. They keep a long-running server
// bounded: an idle session is closed, and one agent cannot flood the endpoint
// and starve the others.
const (
	DefaultHTTPSessionTimeout = 30 * time.Minute
	DefaultHTTPRateLimit      = 20.0 // requests per second, per session
	DefaultHTTPRateBurst      = 40
)

// HTTPOptions configures the Streamable HTTP transport.
//
// The zero value is the safe default: a loopback address (:0 when Addr is
// empty), a 30 minute idle-session timeout, per-session rate limiting and the
// Origin check required by the MCP specification.
type HTTPOptions struct {
	// Addr is the listen address, loopback only.
	Addr string
	// Token is the bearer token every request must carry. It is required.
	Token string
	// SessionTimeout closes a session that saw no request for this long.
	// Zero uses DefaultHTTPSessionTimeout; a negative value keeps sessions
	// forever (not recommended).
	SessionTimeout time.Duration
	// Stateless serves every request with a temporary session, as the
	// 2026-07-28 revision of MCP recommends. Server-initiated requests
	// (elicitation) are rejected in this mode by the protocol itself.
	Stateless bool
	// JSONResponse answers with application/json instead of an SSE stream.
	JSONResponse bool
	// EventStore enables stream resumption.
	EventStore sdk.EventStore
	// StreamKeepAlive is how long an SSE stream may stay silent before a
	// comment line keeps it open. Zero uses the SDK default; a negative
	// value disables it.
	StreamKeepAlive time.Duration
	// RateLimit is the sustained request rate of one session, in requests
	// per second. Zero uses DefaultHTTPRateLimit; a negative value disables
	// the limiter.
	RateLimit float64
	// RateBurst is how many requests one session may make at once. Zero uses
	// DefaultHTTPRateBurst.
	RateBurst int
	// MaxRequestBodyBytes bounds one request body. Zero uses the SDK
	// default of 4 MiB.
	MaxRequestBodyBytes int64
}

// withDefaults fills the zero values.
func (o HTTPOptions) withDefaults() HTTPOptions {
	if o.Addr == "" {
		o.Addr = "127.0.0.1:0"
	}
	if o.SessionTimeout == 0 {
		o.SessionTimeout = DefaultHTTPSessionTimeout
	}
	if o.RateLimit == 0 {
		o.RateLimit = DefaultHTTPRateLimit
	}
	if o.RateBurst == 0 {
		o.RateBurst = DefaultHTTPRateBurst
	}
	return o
}

// RunHTTP serves Streamable HTTP on addr until ctx ends. It refuses to bind
// anything but a loopback address and requires the bearer token on every
// request. It is RunHTTPOptions with the default session timeout and rate
// limit.
func (s *Server) RunHTTP(ctx context.Context, addr, token string, log *slog.Logger) error {
	return s.RunHTTPOptions(ctx, HTTPOptions{Addr: addr, Token: token}, log)
}

// RunHTTPOptions serves Streamable HTTP with explicit options until ctx ends.
// The listener is bound here, so a caller that passed port 0 learns the real
// address from the log line, not from this call.
func (s *Server) RunHTTPOptions(ctx context.Context, opts HTTPOptions, log *slog.Logger) error {
	opts = opts.withDefaults()
	if opts.Token == "" {
		return errors.New("an HTTP MCP server needs a bearer token")
	}
	ln, err := net.Listen("tcp", opts.Addr)
	if err != nil {
		return err
	}
	if !isLoopback(ln.Addr()) {
		ln.Close()
		return fmt.Errorf("refusing to listen on %s: the MCP HTTP server must stay on localhost", ln.Addr())
	}
	srv := &http.Server{
		Handler:           s.HTTPHandler(opts, log),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		srv.Close()
	}()
	if log != nil {
		log.Info("MCP over HTTP", "addr", ln.Addr(), "sessionTimeout", opts.SessionTimeout)
	}
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// HTTPHandler builds the Streamable HTTP handler: Origin check, bearer token,
// per-session rate limit, then the MCP handler. It is exported inside the
// package for tests, which serve it with httptest.
func (s *Server) HTTPHandler(opts HTTPOptions, log *slog.Logger) http.Handler {
	opts = opts.withDefaults()
	handler := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return s.sdk }, &sdk.StreamableHTTPOptions{
		Stateless:                    opts.Stateless,
		JSONResponse:                 opts.JSONResponse,
		Logger:                       log,
		EventStore:                   opts.EventStore,
		SessionTimeout:               opts.SessionTimeout,
		StreamKeepAlive:              opts.StreamKeepAlive,
		MaxRequestBodyBytes:          opts.MaxRequestBodyBytes,
		PropagateRequestCancellation: true,
	})
	var h http.Handler = handler
	if opts.RateLimit > 0 {
		h = limitSessions(newSessionLimiter(opts.RateLimit, opts.RateBurst), h)
	}
	h = requireBearer(opts.Token, h)
	return sameOrigin(h)
}

// sameOrigin enforces the Origin check the MCP specification marks MUST: a
// browser request from another origin is refused. A request without Origin
// (a CLI, an agent, a native client) is not a browser request and passes. A
// loopback origin is local and allowed; anything else is cross-origin, even
// when it claims the same host name as the request.
func sameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !originAllowed(r) {
			http.Error(w, "cross-origin request refused", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// originAllowed reports whether the request's Origin may call this server.
func originAllowed(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		// "null" (a sandboxed frame, a file:// page) and junk are refused.
		return false
	}
	host := u.Hostname()
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// requireBearer rejects requests without the token, comparing in constant
// time.
func requireBearer(token string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		given := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if subtle.ConstantTimeCompare([]byte(given), []byte(token)) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// limitSessions applies one rate limit per MCP session.
func limitSessions(lim *sessionLimiter, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !lim.allow(sessionKey(r)) {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "too many requests for this session", http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// sessionKey names the bucket of a request: its MCP session, or before the
// first initialize response, the peer and the bearer token.
func sessionKey(r *http.Request) string {
	if id := r.Header.Get("Mcp-Session-Id"); id != "" {
		return "session:" + id
	}
	sum := sha256.Sum256([]byte(r.Header.Get("Authorization")))
	return "peer:" + r.RemoteAddr + ":" + hex.EncodeToString(sum[:8])
}

// staleThreshold is the number of buckets from which idle sessions are
// reaped, and sweepInterval is how often the sweep may run. Between sweeps a
// request costs O(1); the sweep itself is O(n) and is amortised over a whole
// minute of requests.
const (
	staleThreshold = 1024
	sweepInterval  = time.Minute
)

// sessionLimiter is a token bucket per session. It is safe for concurrent use.
type sessionLimiter struct {
	rate  float64
	burst float64

	mu        sync.Mutex
	buckets   map[string]*bucket
	lastSweep time.Time
}

type bucket struct {
	tokens float64
	last   time.Time
	seen   time.Time
}

// newSessionLimiter returns a limiter with rate requests per second and burst
// requests at once.
func newSessionLimiter(rate float64, burst int) *sessionLimiter {
	if burst <= 0 {
		burst = 1
	}
	return &sessionLimiter{rate: rate, burst: float64(burst), buckets: map[string]*bucket{}}
}

// allow takes one token from the bucket of key, refilling it first.
func (l *sessionLimiter) allow(key string) bool {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.buckets[key]
	if b == nil {
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	if elapsed := now.Sub(b.last).Seconds(); elapsed > 0 {
		b.tokens += elapsed * l.rate
		if b.tokens > l.burst {
			b.tokens = l.burst
		}
		b.last = now
	}
	b.seen = now
	l.forgetStale(now)
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// forgetStale drops buckets of sessions that have been idle for a while, so
// the map does not grow with every session ever seen. The scan is the costly
// part with many sessions, so it runs at most once per sweepInterval; a stale
// bucket may then linger for up to a minute longer, which does not change any
// limit (an idle bucket has refilled to burst anyway). The caller holds l.mu.
func (l *sessionLimiter) forgetStale(now time.Time) {
	if len(l.buckets) < staleThreshold {
		return
	}
	if !l.lastSweep.IsZero() && now.Sub(l.lastSweep) < sweepInterval {
		return
	}
	l.lastSweep = now
	for key, b := range l.buckets {
		if now.Sub(b.seen) > DefaultHTTPSessionTimeout {
			delete(l.buckets, key)
		}
	}
}

// isLoopback reports whether the listener address is local.
func isLoopback(addr net.Addr) bool {
	host, _, err := net.SplitHostPort(addr.String())
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
