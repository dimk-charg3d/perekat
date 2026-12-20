package capability

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// clock is a settable clock shared by a test's stores.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *clock {
	return &clock{t: time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)}
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func openTestStore(t *testing.T, path string, c *clock) *Store {
	t.Helper()
	s, err := OpenWithClock(path, c.Now)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return s
}

func issue(t *testing.T, s *Store, scopes []string, ttl string, calls int) Issued {
	t.Helper()
	got, err := s.Issue(IssueSpec{Name: "agent", Owner: "builder", Scopes: scopes, TTL: ttl, MaxCalls: calls})
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	return got
}

func req(t *testing.T, scope string) Request {
	t.Helper()
	return Request{Scope: mustScope(t, scope), DeviceID: "dev_1", Tool: "screen"}
}

func TestIssueStoresOnlyTheHash(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	s := openTestStore(t, path, newClock())
	got := issue(t, s, []string{"screen:read", "fs:read:/data"}, "10m", 0)

	if !strings.HasPrefix(got.Secret, "pk_") {
		t.Fatalf("secret %q does not look like a secret", got.Secret)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read token file: %v", err)
	}
	if strings.Contains(string(data), got.Secret) {
		t.Fatal("the token file contains the secret")
	}
	if !strings.Contains(string(data), hashSecret(got.Secret)) {
		t.Fatal("the token file does not contain the hash")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Errorf("token file mode = %o, want 600", mode)
		}
	}
}

func TestIssueValidatesSpec(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), FileName), newClock())
	for _, spec := range []IssueSpec{
		{Scopes: nil, TTL: "10m"},
		{Scopes: []string{"screen"}, TTL: "10m"},
		{Scopes: []string{"screen:read"}, TTL: "nope"},
		{Scopes: []string{"screen:read"}, TTL: "10m", MaxCalls: -1},
	} {
		if _, err := s.Issue(spec); err == nil {
			t.Errorf("Issue(%+v) succeeded, want an error", spec)
		}
	}
}

func TestCheckDoesNotSpendButVerifyDoes(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), FileName), newClock())
	got := issue(t, s, []string{"screen:read"}, "10m", 0)

	tok, err := s.Check(got.Secret, req(t, "screen:read"))
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if tok.Calls != 0 {
		t.Fatalf("Check spent a call: %d", tok.Calls)
	}
	again, _ := s.Get(got.Token.ID)
	if again.Calls != 0 {
		t.Fatalf("Check persisted a call: %d", again.Calls)
	}

	used, err := s.Verify(got.Secret, req(t, "screen:read"))
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if used.Calls != 1 {
		t.Fatalf("Verify calls = %d, want 1", used.Calls)
	}
	again, _ = s.Get(got.Token.ID)
	if again.Calls != 1 {
		t.Fatalf("Verify did not persist the call: %d", again.Calls)
	}
}

func TestScopeMismatchDoesNotSpend(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), FileName), newClock())
	got := issue(t, s, []string{"screen:read"}, "10m", 5)

	if _, err := s.Verify(got.Secret, req(t, "input:tap")); !errors.Is(err, ErrScope) {
		t.Fatalf("Verify wrong scope error = %v, want ErrScope", err)
	}
	tok, _ := s.Get(got.Token.ID)
	if tok.Calls != 0 {
		t.Fatalf("a denied call was counted: %d", tok.Calls)
	}
}

func TestCallLimit(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), FileName), newClock())
	got := issue(t, s, []string{"screen:read"}, "10m", 2)

	for i := 1; i <= 2; i++ {
		used, err := s.Verify(got.Secret, req(t, "screen:read"))
		if err != nil {
			t.Fatalf("Verify %d: %v", i, err)
		}
		if used.Calls != i {
			t.Fatalf("calls = %d, want %d", used.Calls, i)
		}
	}
	if _, err := s.Verify(got.Secret, req(t, "screen:read")); !errors.Is(err, ErrLimit) {
		t.Fatalf("third Verify error = %v, want ErrLimit", err)
	}
	tok, _ := s.Get(got.Token.ID)
	if tok.Calls != 2 {
		t.Fatalf("calls after the limit = %d, want 2", tok.Calls)
	}
}

func TestExpiry(t *testing.T) {
	c := newClock()
	s := openTestStore(t, filepath.Join(t.TempDir(), FileName), c)
	short := issue(t, s, []string{"screen:read"}, "10m", 0)

	c.Advance(9 * time.Minute)
	if _, err := s.Verify(short.Secret, req(t, "screen:read")); err != nil {
		t.Fatalf("Verify before expiry: %v", err)
	}
	c.Advance(2 * time.Minute)
	if _, err := s.Verify(short.Secret, req(t, "screen:read")); !errors.Is(err, ErrExpired) {
		t.Fatalf("Verify after expiry error = %v, want ErrExpired", err)
	}
	if _, err := s.Check(short.Secret, req(t, "screen:read")); !errors.Is(err, ErrExpired) {
		t.Fatalf("Check after expiry error = %v, want ErrExpired", err)
	}

	session := issue(t, s, []string{"screen:read"}, "session", 0)
	c.Advance(24 * time.Hour)
	if _, err := s.Verify(session.Secret, req(t, "screen:read")); err != nil {
		t.Fatalf("session token expired by time: %v", err)
	}
}

func TestRevoke(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), FileName), newClock())
	first := issue(t, s, []string{"screen:read"}, "10m", 0)
	second := issue(t, s, []string{"input:tap"}, "session", 0)

	revoked, err := s.Revoke(first.Token.ID)
	if err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if !revoked.Revoked || revoked.RevokedAt == nil {
		t.Fatal("Revoke did not mark the token")
	}
	if _, err := s.Verify(first.Secret, req(t, "screen:read")); !errors.Is(err, ErrRevoked) {
		t.Fatalf("Verify revoked error = %v, want ErrRevoked", err)
	}
	// Revoking twice is idempotent.
	if _, err := s.Revoke(first.Token.ID); err != nil {
		t.Fatalf("second Revoke: %v", err)
	}

	active, err := s.List(false)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 1 || active[0].ID != second.Token.ID {
		t.Fatalf("active list = %+v, want only %s", active, second.Token.ID)
	}
	all, err := s.List(true)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("all list has %d tokens, want 2", len(all))
	}

	// Revoke by name, when it is unique.
	if _, err := s.Revoke(second.Token.Name); err != nil {
		t.Fatalf("Revoke by name: %v", err)
	}
	if _, err := s.Verify(second.Secret, req(t, "input:tap")); !errors.Is(err, ErrRevoked) {
		t.Fatalf("Verify after name revoke error = %v, want ErrRevoked", err)
	}
}

func TestRevokeUnknownAndAmbiguous(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), FileName), newClock())
	if _, err := s.Revoke("ct_missing"); !errors.Is(err, ErrUnknownToken) {
		t.Fatalf("Revoke unknown error = %v, want ErrUnknownToken", err)
	}
	issueNamed(t, s, "same")
	issueNamed(t, s, "same")
	if _, err := s.Revoke("same"); !errors.Is(err, ErrAmbiguous) {
		t.Fatalf("Revoke ambiguous error = %v, want ErrAmbiguous", err)
	}
}

func issueNamed(t *testing.T, s *Store, name string) Issued {
	t.Helper()
	got, err := s.Issue(IssueSpec{Name: name, Scopes: []string{"screen:read"}, TTL: "10m"})
	if err != nil {
		t.Fatalf("Issue(%q): %v", name, err)
	}
	return got
}

func TestTwoStoresSeeEachOther(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	c := newClock()
	a := openTestStore(t, path, c)
	b := openTestStore(t, path, c)

	got := issue(t, a, []string{"screen:read"}, "10m", 0)
	if _, err := b.Verify(got.Secret, req(t, "screen:read")); err != nil {
		t.Fatalf("second store cannot verify: %v", err)
	}
	if _, err := a.Revoke(got.Token.ID); err != nil {
		t.Fatal(err)
	}
	// No reopen: the running store reloads the file on every check.
	if _, err := b.Verify(got.Secret, req(t, "screen:read")); !errors.Is(err, ErrRevoked) {
		t.Fatalf("second store did not see the revoke: %v", err)
	}
}

func TestPersistenceAndJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	c := newClock()
	s := openTestStore(t, path, c)
	got := issue(t, s, []string{"screen:read"}, "1h", 3)

	reopened := openTestStore(t, path, c)
	tok, err := reopened.Check(got.Secret, req(t, "screen:read"))
	if err != nil {
		t.Fatalf("Check after reopen: %v", err)
	}
	if tok.ID != got.Token.ID || tok.MaxCalls != 3 || tok.ExpiresAt == nil {
		t.Fatalf("reopened token = %+v", tok)
	}

	data, err := json.Marshal(tok)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"hash", "secret", got.Secret} {
		if strings.Contains(string(data), forbidden) {
			t.Errorf("token JSON contains %q: %s", forbidden, data)
		}
	}
	issued, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(issued), got.Secret) {
		t.Error("issued JSON should carry the secret once")
	}
}

func TestPrune(t *testing.T) {
	c := newClock()
	s := openTestStore(t, filepath.Join(t.TempDir(), FileName), c)
	live := issue(t, s, []string{"screen:read"}, "10m", 0)
	gone := issue(t, s, []string{"screen:read"}, "1m", 0)
	revoked := issue(t, s, []string{"input:tap"}, "session", 0)
	if _, err := s.Revoke(revoked.Token.ID); err != nil {
		t.Fatal(err)
	}
	c.Advance(5 * time.Minute)

	removed, err := s.Prune()
	if err != nil {
		t.Fatal(err)
	}
	if removed != 2 {
		t.Fatalf("Prune removed %d, want 2", removed)
	}
	all, err := s.List(true)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].ID != live.Token.ID {
		t.Fatalf("after prune = %+v, want only %s", all, live.Token.ID)
	}
	// A pruned secret is unknown, which is still a denial.
	if _, err := s.Check(gone.Secret, req(t, "screen:read")); !errors.Is(err, ErrUnknownToken) {
		t.Fatalf("pruned secret error = %v, want ErrUnknownToken", err)
	}
}

func TestUnknownSecret(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), FileName), newClock())
	for _, secret := range []string{"", "  ", "pk_nope"} {
		if _, err := s.Check(secret, req(t, "screen:read")); !errors.Is(err, ErrUnknownToken) {
			t.Errorf("Check(%q) error = %v, want ErrUnknownToken", secret, err)
		}
	}
}

func TestMalformedFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); err == nil {
		t.Fatal("Open accepted malformed JSON")
	}

	dup := `{"version":1,"tokens":[{"id":"ct_1","hash":"aa"},{"id":"ct_1","hash":"bb"}]}`
	if err := os.WriteFile(path, []byte(dup), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); err == nil {
		t.Fatal("Open accepted duplicate ids")
	}

	future := `{"version":99,"tokens":[]}`
	if err := os.WriteFile(path, []byte(future), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); err == nil {
		t.Fatal("Open accepted an unknown version")
	}
}

func TestConcurrentCallLimit(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), FileName), newClock())
	got := issue(t, s, []string{"screen:read"}, "10m", 5)

	const workers = 25
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok, limited := 0, 0
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.Verify(got.Secret, req(t, "screen:read"))
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				ok++
			case errors.Is(err, ErrLimit):
				limited++
			default:
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	wg.Wait()
	if ok != 5 || limited != workers-5 {
		t.Fatalf("ok = %d, limited = %d; want 5 and %d", ok, limited, workers-5)
	}
	tok, _ := s.Get(got.Token.ID)
	if tok.Calls != 5 {
		t.Fatalf("calls = %d, want 5", tok.Calls)
	}
}

func TestIssueManyKeepsEveryToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	s := openTestStore(t, path, newClock())
	for i := 0; i < 10; i++ {
		issueNamed(t, s, fmt.Sprintf("agent-%d", i))
	}
	list, err := s.List(true)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 10 {
		t.Fatalf("list has %d tokens, want 10", len(list))
	}
}
