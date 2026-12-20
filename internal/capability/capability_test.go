package capability

import (
	"testing"
	"time"
)

func mustScope(t *testing.T, s string) Scope {
	t.Helper()
	sc, err := ParseScope(s)
	if err != nil {
		t.Fatalf("ParseScope(%q): %v", s, err)
	}
	return sc
}

func TestParseScope(t *testing.T) {
	good := []struct {
		in   string
		want Scope
	}{
		{"screen:read", "screen:read"},
		{"input:tap", "input:tap"},
		{"fs:read:/data", "fs:read:/data"},
		{"fs:read:/data/", "fs:read:/data"},
		{"fs:read:/data/../etc", "fs:read:/etc"},
		{"compute:exec", "compute:exec"},
		{" Screen : Read ", "screen:read"},
		{"screen:*", "screen:*"},
		{"compute:exec:recipe-a", "compute:exec:recipe-a"},
	}
	for _, tc := range good {
		got, err := ParseScope(tc.in)
		if err != nil {
			t.Errorf("ParseScope(%q) error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseScope(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	bad := []string{"", "screen", ":read", "screen:", "fs:read", "fs:read:relative", "scr een:read", "screen:re ad"}
	for _, in := range bad {
		if got, err := ParseScope(in); err == nil {
			t.Errorf("ParseScope(%q) = %q, want an error", in, got)
		}
	}
}

func TestScopeMatching(t *testing.T) {
	cases := []struct {
		granted Scope
		req     Scope
		want    bool
	}{
		{"screen:read", "screen:read", true},
		{"screen:read", "screen:write", false},
		{"screen:read", "input:tap", false},
		{"screen:read", "screen:read:left", true},
		{"screen:*", "screen:read", true},
		{"screen:*", "screen:write", true},
		{"screen:read:left", "screen:read", false},
		{"input:tap", "input:tap", true},
		{"input:tap", "input:swipe", false},
		{"compute:exec", "compute:exec", true},
		{"compute:exec", "compute:exec:recipe-a", true},
		{"compute:exec:recipe-a", "compute:exec:recipe-a", true},
		{"compute:exec:recipe-a", "compute:exec:recipe-b", false},
		{"compute:exec:recipe-a", "compute:exec", false},

		// Filesystem scopes are path prefixes with a boundary.
		{"fs:read:/data", "fs:read:/data", true},
		{"fs:read:/data", "fs:read:/data/a.txt", true},
		{"fs:read:/data", "fs:read:/data/sub/b.txt", true},
		{"fs:read:/data", "fs:read:/database", false},
		{"fs:read:/data", "fs:read:/data2/x", false},
		{"fs:read:/data", "fs:read:/", false},
		{"fs:read:/data", "fs:read:/etc/passwd", false},
		{"fs:read:/data", "fs:write:/data/a.txt", false},
		{"fs:read:/data/secret", "fs:read:/data", false},
		{"fs:read:/data", "screen:read", false},
	}
	for _, tc := range cases {
		if got := tc.granted.Allows(tc.req); got != tc.want {
			t.Errorf("%q allows %q = %v, want %v", tc.granted, tc.req, got, tc.want)
		}
	}
}

func TestScopePathCannotEscape(t *testing.T) {
	granted := mustScope(t, "fs:read:/data")
	req := mustScope(t, "fs:read:/data/../etc/passwd")
	if granted.Allows(req) {
		t.Fatalf("%q allowed %q after cleaning", granted, req)
	}
}

func TestParseTTL(t *testing.T) {
	now := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		ttl  string
		want time.Duration
	}{
		{"10m", 10 * time.Minute},
		{"1h", time.Hour},
		{"1h30m", 90 * time.Minute},
		{" 5m ", 5 * time.Minute},
	} {
		at, err := ParseTTL(tc.ttl, now)
		if err != nil {
			t.Errorf("ParseTTL(%q): %v", tc.ttl, err)
			continue
		}
		if at == nil || !at.Equal(now.Add(tc.want)) {
			t.Errorf("ParseTTL(%q) = %v, want %v", tc.ttl, at, now.Add(tc.want))
		}
	}

	at, err := ParseTTL("session", now)
	if err != nil || at != nil {
		t.Errorf("ParseTTL(session) = %v, %v; want nil, nil", at, err)
	}

	for _, bad := range []string{"", "0s", "-5m", "abc", "10"} {
		if _, err := ParseTTL(bad, now); err == nil {
			t.Errorf("ParseTTL(%q) succeeded, want an error", bad)
		}
	}
}

func TestFormatExpiry(t *testing.T) {
	now := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	in10 := now.Add(10 * time.Minute)
	past := now.Add(-time.Minute)
	for _, tc := range []struct {
		at   *time.Time
		want string
	}{
		{nil, "session"},
		{&in10, "10m0s"},
		{&past, "expired"},
	} {
		if got := FormatExpiry(tc.at, now); got != tc.want {
			t.Errorf("FormatExpiry = %q, want %q", got, tc.want)
		}
	}
}

func TestTokenState(t *testing.T) {
	now := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	later := now.Add(time.Hour)
	tok := Token{
		ID:        "ct_1",
		Scopes:    []Scope{mustScope(t, "screen:read"), mustScope(t, "fs:read:/data")},
		ExpiresAt: &later,
		MaxCalls:  3,
		Calls:     1,
	}
	if !tok.Active(now) || tok.Expired(now) {
		t.Fatal("token should be active before its expiry")
	}
	if tok.Active(later) || !tok.Expired(later) {
		t.Fatal("token should be expired at its expiry")
	}
	if got := tok.Remaining(); got != 2 {
		t.Errorf("Remaining = %d, want 2", got)
	}
	if got := tok.CallsText(); got != "1/3" {
		t.Errorf("CallsText = %q, want 1/3", got)
	}
	if !tok.Allows(mustScope(t, "fs:read:/data/x")) {
		t.Error("token should allow a path below its scope")
	}
	if tok.Allows(mustScope(t, "input:tap")) {
		t.Error("token should not allow a scope it does not hold")
	}

	session := Token{}
	if session.Expired(later) {
		t.Error("a session token never expires by time")
	}
	if got := session.Remaining(); got != -1 {
		t.Errorf("Remaining without a limit = %d, want -1", got)
	}
}
