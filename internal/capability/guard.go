package capability

import (
	"context"
	"errors"
)

// Decision is the answer of a permission check. The values match
// agentpolicy.Decision.
type Decision string

const (
	Allow Decision = "allow"
	Ask   Decision = "ask"
	Deny  Decision = "deny"
)

// PolicyRequest is what a capability-aware permission check receives: the
// action, and the token that asks for it.
type PolicyRequest struct {
	Request Request `json:"request"`
	Token   Token   `json:"token"`
}

// Policy is the existing permission check (the Permission Broker) seen from
// the capability layer. It is optional: without one a valid token is enough.
type Policy interface {
	Authorize(ctx context.Context, req PolicyRequest) (Decision, error)
}

// Guard combines a token store with a permission policy. A token is checked
// first, so it can only narrow the policy's answer, never widen it.
type Guard struct {
	Tokens *Store
	Policy Policy
}

// Result is the outcome of a guarded check.
type Result struct {
	Decision Decision `json:"decision"`
	Token    Token    `json:"token"`
	Reason   string   `json:"reason,omitempty"`
}

// Authorize checks the secret against req, asks the policy and spends one
// call only when both allow. A policy error or a deny leaves the call limit
// untouched.
func (g *Guard) Authorize(ctx context.Context, secret string, req Request) (Result, error) {
	if g.Tokens == nil {
		return Result{Decision: Deny}, errors.New("capability: no token store")
	}
	tok, err := g.Tokens.Check(secret, req)
	if err != nil {
		return Result{Decision: Deny}, err
	}
	if g.Policy != nil {
		d, err := g.Policy.Authorize(ctx, PolicyRequest{Request: req, Token: tok})
		if err != nil {
			return Result{Decision: Deny, Token: tok}, err
		}
		if d != Allow {
			return Result{Decision: d, Token: tok, Reason: "the permission policy did not allow it"}, nil
		}
	}
	used, err := g.Tokens.Use(tok.ID, req)
	if err != nil {
		return Result{Decision: Deny, Token: tok}, err
	}
	return Result{Decision: Allow, Token: used}, nil
}

// Check validates a secret without spending a call or asking the policy.
func (g *Guard) Check(secret string, req Request) (Token, error) {
	if g.Tokens == nil {
		return Token{}, errors.New("capability: no token store")
	}
	return g.Tokens.Check(secret, req)
}
