package capability

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/charg3d/perekat/internal/agentpolicy"
)

type fakePolicy struct {
	decision Decision
	err      error
	calls    int
	last     PolicyRequest
}

func (p *fakePolicy) Authorize(_ context.Context, req PolicyRequest) (Decision, error) {
	p.calls++
	p.last = req
	return p.decision, p.err
}

func newGuard(t *testing.T) (*Guard, *Store) {
	t.Helper()
	s := openTestStore(t, filepath.Join(t.TempDir(), FileName), newClock())
	return &Guard{Tokens: s}, s
}

func TestGuardWithoutPolicy(t *testing.T) {
	g, s := newGuard(t)
	got := issue(t, s, []string{"screen:read"}, "10m", 2)

	res, err := g.Authorize(context.Background(), got.Secret, req(t, "screen:read"))
	if err != nil {
		t.Fatalf("Authorize: %v", err)
	}
	if res.Decision != Allow || res.Token.Calls != 1 {
		t.Fatalf("result = %+v, want allow with one call", res)
	}
}

func TestGuardTokenStillNarrowsWithoutPolicy(t *testing.T) {
	g, s := newGuard(t)
	got := issue(t, s, []string{"screen:read"}, "10m", 0)

	if _, err := g.Authorize(context.Background(), got.Secret, req(t, "input:tap")); !errors.Is(err, ErrScope) {
		t.Fatalf("error = %v, want ErrScope", err)
	}
}

func TestGuardPolicyAllowSpends(t *testing.T) {
	g, s := newGuard(t)
	policy := &fakePolicy{decision: Allow}
	g.Policy = policy
	got := issue(t, s, []string{"screen:read"}, "10m", 1)

	res, err := g.Authorize(context.Background(), got.Secret, req(t, "screen:read"))
	if err != nil {
		t.Fatalf("Authorize: %v", err)
	}
	if res.Decision != Allow || res.Token.Calls != 1 {
		t.Fatalf("result = %+v", res)
	}
	if policy.calls != 1 || policy.last.Token.ID != got.Token.ID {
		t.Fatalf("policy was not asked about the token: %+v", policy.last)
	}
}

func TestGuardPolicyDenyDoesNotSpend(t *testing.T) {
	g, s := newGuard(t)
	g.Policy = &fakePolicy{decision: Deny}
	got := issue(t, s, []string{"screen:read"}, "10m", 5)

	res, err := g.Authorize(context.Background(), got.Secret, req(t, "screen:read"))
	if err != nil {
		t.Fatalf("Authorize: %v", err)
	}
	if res.Decision != Deny {
		t.Fatalf("decision = %q, want deny", res.Decision)
	}
	tok, _ := s.Get(got.Token.ID)
	if tok.Calls != 0 {
		t.Fatalf("a denied call was counted: %d", tok.Calls)
	}
}

func TestGuardPolicyAskIsNotUpgraded(t *testing.T) {
	g, s := newGuard(t)
	g.Policy = &fakePolicy{decision: Ask}
	got := issue(t, s, []string{"screen:read"}, "10m", 5)

	res, err := g.Authorize(context.Background(), got.Secret, req(t, "screen:read"))
	if err != nil {
		t.Fatalf("Authorize: %v", err)
	}
	if res.Decision != Ask {
		t.Fatalf("decision = %q, want ask: a token never upgrades a policy", res.Decision)
	}
	tok, _ := s.Get(got.Token.ID)
	if tok.Calls != 0 {
		t.Fatalf("an asked call was counted: %d", tok.Calls)
	}
}

func TestGuardPolicyErrorDoesNotSpend(t *testing.T) {
	g, s := newGuard(t)
	g.Policy = &fakePolicy{decision: Allow, err: errors.New("boom")}
	got := issue(t, s, []string{"screen:read"}, "10m", 5)

	res, err := g.Authorize(context.Background(), got.Secret, req(t, "screen:read"))
	if err == nil || res.Decision != Deny {
		t.Fatalf("result = %+v, err = %v; want deny and an error", res, err)
	}
	tok, _ := s.Get(got.Token.ID)
	if tok.Calls != 0 {
		t.Fatalf("a call was counted after a policy error: %d", tok.Calls)
	}
}

func TestGuardCheckDoesNotSpend(t *testing.T) {
	g, s := newGuard(t)
	policy := &fakePolicy{decision: Allow}
	g.Policy = policy
	got := issue(t, s, []string{"screen:read"}, "10m", 5)

	if _, err := g.Check(got.Secret, req(t, "screen:read")); err != nil {
		t.Fatal(err)
	}
	tok, _ := s.Get(got.Token.ID)
	if tok.Calls != 0 {
		t.Fatalf("Check spent a call: %d", tok.Calls)
	}
	if policy.calls != 0 {
		t.Fatalf("Check asked the policy %d times", policy.calls)
	}
}

func TestGuardWithoutStore(t *testing.T) {
	g := &Guard{}
	if _, err := g.Authorize(context.Background(), "x", Request{}); err == nil {
		t.Fatal("Authorize without a store succeeded")
	}
}

func TestPolicyRequestMapsToBroker(t *testing.T) {
	cases := []struct {
		scope  string
		action agentpolicy.Action
		path   string
	}{
		{"screen:read", agentpolicy.ActionRead, ""},
		{"fs:read:/data/x", agentpolicy.ActionRead, "/data/x"},
		{"fs:write:/data/x", agentpolicy.ActionWrite, "/data/x"},
		{"input:tap", agentpolicy.ActionExecute, ""},
		{"compute:exec", agentpolicy.ActionExecute, ""},
		{"compute:exec:recipe", agentpolicy.ActionExecute, ""},
		{"odd:thing", agentpolicy.ActionExecute, ""},
	}
	for _, tc := range cases {
		got := PolicyRequest{Request: Request{Scope: mustScope(t, tc.scope), DeviceID: "dev", Tool: "tool", Client: "cli"}}.AgentRequest()
		if got.Action != tc.action || got.Path != tc.path {
			t.Errorf("%s -> action %q path %q, want %q %q", tc.scope, got.Action, got.Path, tc.action, tc.path)
		}
		if got.DeviceID != "dev" || got.Tool != "tool" || got.Client != "cli" {
			t.Errorf("%s lost the request fields: %+v", tc.scope, got)
		}
	}
}

func TestGuardWithRealBroker(t *testing.T) {
	root := t.TempDir()
	broker := agentpolicy.New(agentpolicy.Config{Profile: agentpolicy.ProfileReadOnly, Roots: []string{root}})
	g, s := newGuard(t)
	g.Policy = BrokerPolicy{Broker: broker}

	inside := filepath.Join(root, "a.txt")
	read := issue(t, s, []string{"fs:read:" + inside}, "10m", 0)
	res, err := g.Authorize(context.Background(), read.Secret, Request{Scope: mustScope(t, "fs:read:"+inside), Tool: "read_file"})
	if err != nil {
		t.Fatalf("read through the broker: %v", err)
	}
	if res.Decision != Allow {
		t.Fatalf("read decision = %q, want allow", res.Decision)
	}

	// The token allows a tap, but the read-only broker refuses execute.
	tap := issue(t, s, []string{"input:tap"}, "10m", 5)
	res, err = g.Authorize(context.Background(), tap.Secret, Request{Scope: mustScope(t, "input:tap"), Tool: "gesture"})
	if err != nil {
		t.Fatalf("tap through the broker: %v", err)
	}
	if res.Decision != Deny {
		t.Fatalf("tap decision = %q, want deny from the broker", res.Decision)
	}
	tok, _ := s.Get(tap.Token.ID)
	if tok.Calls != 0 {
		t.Fatalf("the broker denied the tap but %d call(s) were counted", tok.Calls)
	}

	// A write token is refused by a read-only broker even though the token
	// itself would allow the scope.
	write := issue(t, s, []string{"fs:write:" + inside}, "10m", 0)
	res, err = g.Authorize(context.Background(), write.Secret, Request{Scope: mustScope(t, "fs:write:"+inside), Tool: "write_file"})
	if err != nil {
		t.Fatalf("write through the broker: %v", err)
	}
	if res.Decision != Deny {
		t.Fatalf("write decision = %q, want deny", res.Decision)
	}
}

func TestBrokerPolicyWithoutBroker(t *testing.T) {
	if _, err := (BrokerPolicy{}).Authorize(context.Background(), PolicyRequest{}); err == nil {
		t.Fatal("BrokerPolicy without a broker succeeded")
	}
}
