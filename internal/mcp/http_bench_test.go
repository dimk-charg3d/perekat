package mcp

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

// BenchmarkSessionLimiter measures the token bucket that guards every MCP
// HTTP request: one hot session, and the map path with many sessions.
func BenchmarkSessionLimiter(b *testing.B) {
	for _, tc := range []struct {
		name  string
		keys  int
		burst int
	}{
		{"one-session", 1, 1 << 30},
		{"many-sessions", 4096, 1 << 30},
	} {
		b.Run(tc.name, func(b *testing.B) {
			lim := newSessionLimiter(DefaultHTTPRateLimit, tc.burst)
			keys := make([]string, tc.keys)
			for i := range keys {
				keys[i] = "session:" + strconv.Itoa(i)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				lim.allow(keys[i%len(keys)])
			}
		})
	}
}

// BenchmarkSessionKey measures naming the bucket of a request, which hashes
// the bearer token when no session id is present yet.
func BenchmarkSessionKey(b *testing.B) {
	r := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	r.RemoteAddr = "127.0.0.1:54321"
	r.Header.Set("Authorization", "Bearer 0123456789abcdef0123456789abcdef")
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		_ = sessionKey(r)
	}
}
