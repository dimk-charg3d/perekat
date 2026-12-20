package capability

import (
	"context"
	"errors"
	"fmt"

	"github.com/charg3d/perekat/internal/agentpolicy"
)

// BrokerPolicy adapts the Permission Broker to Policy, so a capability check
// can sit in front of the existing approval flow instead of replacing it.
type BrokerPolicy struct {
	Broker *agentpolicy.Broker
}

// Authorize maps a capability request to a broker request and returns the
// broker's decision unchanged.
func (p BrokerPolicy) Authorize(ctx context.Context, req PolicyRequest) (Decision, error) {
	if p.Broker == nil {
		return Deny, errors.New("capability: no permission broker")
	}
	d, err := p.Broker.Authorize(ctx, req.AgentRequest())
	if err != nil {
		return Deny, err
	}
	return Decision(d), nil
}

// AgentRequest is the Permission Broker's view of a capability request.
// Only the scope's path becomes a broker path: the broker still resolves it
// against its roots, so a token never bypasses that check.
func (r PolicyRequest) AgentRequest() agentpolicy.Request {
	kind, action, resource := r.Request.Scope.Parts()
	req := agentpolicy.Request{
		DeviceID: r.Request.DeviceID,
		Tool:     r.Request.Tool,
		Client:   r.Request.Client,
		Action:   agentAction(kind, action),
		Summary:  fmt.Sprintf("capability %s via token %s", r.Request.Scope, r.Token.ID),
	}
	if kind == "fs" {
		req.Path = resource
	}
	return req
}

// agentAction maps a capability action to the broker's coarser action. An
// unknown action is treated as execute, the most restricted choice.
func agentAction(kind, action string) agentpolicy.Action {
	switch action {
	case "read", "list", "get", "capture", "inspect":
		return agentpolicy.ActionRead
	case "write", "create", "delete", "move", "rename":
		return agentpolicy.ActionWrite
	case "exec", "execute", "run", "tap", "swipe", "type", "key", "click", "press":
		return agentpolicy.ActionExecute
	}
	switch kind {
	case "fs":
		return agentpolicy.ActionWrite
	case "screen":
		return agentpolicy.ActionRead
	}
	return agentpolicy.ActionExecute
}
