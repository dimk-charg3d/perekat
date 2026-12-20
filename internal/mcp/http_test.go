package mcp

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

// okHandler is the end of the middleware chain in the tests.
func okHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
}

func TestOriginCheck(t *testing.T) {
	cases := []struct {
		name   string
		origin string
		host   string
		want   int
	}{
		{"no origin is not a browser", "", "127.0.0.1:8717", http.StatusOK},
		{"same origin", "http://127.0.0.1:8717", "127.0.0.1:8717", http.StatusOK},
		{"localhost page", "http://localhost:3000", "127.0.0.1:8717", http.StatusOK},
		{"loopback ip page", "http://127.0.0.1:9999", "127.0.0.1:8717", http.StatusOK},
		{"https loopback", "https://localhost", "127.0.0.1:8717", http.StatusOK},
		{"foreign site", "https://evil.example", "127.0.0.1:8717", http.StatusForbidden},
		{"foreign site with the same host name", "https://evil.example", "evil.example", http.StatusForbidden},
		{"sandboxed frame", "null", "127.0.0.1:8717", http.StatusForbidden},
		{"file page", "file:///tmp/x.html", "127.0.0.1:8717", http.StatusForbidden},
		{"not a url", "not a url", "127.0.0.1:8717", http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "http://"+tc.host+"/mcp", nil)
			r.Host = tc.host
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
			w := httptest.NewRecorder()
			sameOrigin(okHandler()).ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Fatalf("status = %d, want %d", w.Code, tc.want)
			}
		})
	}
}

// The zero options are safe: a bounded session lifetime and a rate limit.
func TestHTTPOptionsDefaults(t *testing.T) {
	o := HTTPOptions{}.withDefaults()
	if o.Addr != "127.0.0.1:0" || o.SessionTimeout != DefaultHTTPSessionTimeout || o.RateLimit != DefaultHTTPRateLimit || o.RateBurst != DefaultHTTPRateBurst {
		t.Fatalf("defaults = %+v", o)
	}
	// An explicit negative timeout and rate mean "off" and are kept.
	o = HTTPOptions{SessionTimeout: -1, RateLimit: -1}.withDefaults()
	if o.SessionTimeout != -1 || o.RateLimit != -1 {
		t.Fatalf("explicit off values were replaced: %+v", o)
	}
}

func TestBearerToken(t *testing.T) {
	h := requireBearer("s3cret", okHandler())
	for _, tc := range []struct {
		header string
		want   int
	}{
		{"", http.StatusUnauthorized},
		{"Bearer wrong", http.StatusUnauthorized},
		{"Bearer s3cret", http.StatusOK},
	} {
		r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/mcp", nil)
		if tc.header != "" {
			r.Header.Set("Authorization", tc.header)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("%q: status = %d, want %d", tc.header, w.Code, tc.want)
		}
	}
}

// One agent spending its bucket must not starve another session.
func TestSessionLimiterIsolates(t *testing.T) {
	lim := newSessionLimiter(0.0001, 2)
	if !lim.allow("agent-a") || !lim.allow("agent-a") {
		t.Fatal("the first two requests of a session were refused")
	}
	if lim.allow("agent-a") {
		t.Fatal("a third request passed a burst of two")
	}
	if !lim.allow("agent-b") {
		t.Fatal("another session was starved by the first")
	}
}

// The idle sweep is amortised: with many sessions it runs at most once per
// sweepInterval, so a request does not scan the whole map every time.
func TestSessionLimiterSweepIsAmortised(t *testing.T) {
	lim := newSessionLimiter(DefaultHTTPRateLimit, 1)
	old := time.Now().Add(-2 * DefaultHTTPSessionTimeout)
	fill := func() {
		for len(lim.buckets) < staleThreshold {
			k := "s" + strconv.Itoa(len(lim.buckets))
			lim.buckets[k] = &bucket{tokens: 1, last: time.Now(), seen: time.Now()}
		}
	}

	lim.buckets["stale"] = &bucket{tokens: 1, last: old, seen: old}
	fill()
	lim.allow("fresh")
	if _, ok := lim.buckets["stale"]; ok {
		t.Fatal("the first sweep did not drop an idle session")
	}

	// A bucket that goes idle just after a sweep waits for the next one.
	lim.buckets["stale2"] = &bucket{tokens: 1, last: old, seen: old}
	lim.allow("fresh")
	if _, ok := lim.buckets["stale2"]; !ok {
		t.Fatal("the sweep ran twice within one interval")
	}
}

// The HTTP handler refuses a cross-origin browser request before the MCP
// layer sees it, and serves the same request from a local origin.
func TestHTTPHandlerOrigin(t *testing.T) {
	s := New(&fakeDaemon{})
	ts := httptest.NewServer(s.HTTPHandler(HTTPOptions{Token: "tok", JSONResponse: true}, nil))
	defer ts.Close()

	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"origin-test","version":"1"}}}`
	post := func(origin string) int {
		req, err := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer tok")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		io.Copy(io.Discard, res.Body)
		return res.StatusCode
	}

	if code := post("https://evil.example"); code != http.StatusForbidden {
		t.Fatalf("cross-origin status = %d, want 403", code)
	}
	if code := post("http://localhost:1234"); code != http.StatusOK {
		t.Fatalf("local-origin status = %d, want 200", code)
	}
}

// A request without the bearer token never reaches MCP.
func TestHTTPHandlerNeedsToken(t *testing.T) {
	s := New(&fakeDaemon{})
	ts := httptest.NewServer(s.HTTPHandler(HTTPOptions{Token: "tok"}, nil))
	defer ts.Close()
	res, err := http.Post(ts.URL+"/mcp", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", res.StatusCode)
	}
}
