package agentpolicy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/charg3d/perekat/internal/event"
)

// Defaults for a broker that is not configured otherwise.
const (
	DefaultTimeout  = 120 * time.Second
	DefaultGrantTTL = 15 * time.Minute
)

// Approval is one question to a person, or its answer.
type Approval struct {
	ID        string     `json:"id"`
	Request   Request    `json:"request"`
	CreatedAt time.Time  `json:"createdAt"`
	ExpiresAt time.Time  `json:"expiresAt"`
	DecidedAt *time.Time `json:"decidedAt,omitempty"`
	Choice    Choice     `json:"choice,omitempty"`
	Decision  Decision   `json:"decision,omitempty"`
}

// Config configures a Broker.
type Config struct {
	Profile Profile
	Roots   []string
	Bus     *event.Bus
	Audit   *Audit
	// Timeout bounds how long an approval waits; zero uses DefaultTimeout.
	Timeout time.Duration
	// GrantTTL is how long "allow for 15 minutes" lasts; zero uses
	// DefaultGrantTTL.
	GrantTTL time.Duration
	// Now is the clock, for tests; nil means time.Now.
	Now func() time.Time
	// Paired reports whether a device is paired. With nil every device is
	// accepted (tests); the daemon passes its trust store.
	Paired func(deviceID string) bool
	// AllowedTools are tools the workspace profile may execute without an
	// approval, such as allowlisted compute recipes.
	AllowedTools []string
}

// Broker applies the access profile, asks for approvals and writes the audit
// log. It is safe for concurrent use.
type Broker struct {
	mu sync.Mutex

	profile      Profile
	roots        []string
	bus          *event.Bus
	audit        *Audit
	dir          string
	timeout      time.Duration
	grantTTL     time.Duration
	now          func() time.Time
	paired       func(string) bool
	allowedTools map[string]bool

	pending map[string]*approvalState
	grants  map[string]time.Time
}

type approvalState struct {
	approval Approval
	answer   chan Choice
}

// New returns a broker for cfg.
func New(cfg Config) *Broker {
	b := &Broker{
		profile:      cfg.Profile,
		roots:        slices.Clone(cfg.Roots),
		bus:          cfg.Bus,
		audit:        cfg.Audit,
		timeout:      cfg.Timeout,
		grantTTL:     cfg.GrantTTL,
		now:          cfg.Now,
		paired:       cfg.Paired,
		allowedTools: make(map[string]bool, len(cfg.AllowedTools)),
		pending:      make(map[string]*approvalState),
		grants:       make(map[string]time.Time),
	}
	if b.profile == "" {
		b.profile = ProfileReadOnly
	}
	if b.timeout <= 0 {
		b.timeout = DefaultTimeout
	}
	if b.grantTTL <= 0 {
		b.grantTTL = DefaultGrantTTL
	}
	if b.now == nil {
		b.now = time.Now
	}
	for _, t := range cfg.AllowedTools {
		b.allowedTools[t] = true
	}
	return b
}

// Profile returns the access profile in force.
func (b *Broker) Profile() Profile {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.profile
}

// Policy returns the profile, roots and pre-approved tools in force.
func (b *Broker) Policy() Policy {
	b.mu.Lock()
	defer b.mu.Unlock()
	return Policy{Profile: b.profile, Roots: slices.Clone(b.roots), AllowedTools: b.allowedToolNames()}
}

// allowedToolNames lists the allowlisted tools; the caller holds b.mu.
func (b *Broker) allowedToolNames() []string {
	names := make([]string, 0, len(b.allowedTools))
	for name := range b.allowedTools {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// SetPolicy validates and applies p. A broker opened from a directory also
// writes it back to agent_policy.json, so the choice survives a restart.
func (b *Broker) SetPolicy(p Policy) error {
	profile, err := ParseProfile(string(p.Profile))
	if err != nil {
		return err
	}
	roots := make([]string, 0, len(p.Roots))
	for _, root := range p.Roots {
		if root == "" {
			continue
		}
		if !filepath.IsAbs(root) {
			return fmt.Errorf("root %q is not an absolute path", root)
		}
		roots = append(roots, filepath.Clean(root))
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.savePolicy(policyFile{Profile: string(profile), Roots: roots, AllowedTools: p.AllowedTools}); err != nil {
		return err
	}
	b.profile = profile
	b.roots = roots
	b.allowedTools = make(map[string]bool, len(p.AllowedTools))
	for _, tool := range p.AllowedTools {
		b.allowedTools[tool] = true
	}
	return nil
}

// Roots returns a copy of the allowed roots.
func (b *Broker) Roots() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.roots)
}

// Result is the outcome of an authorization. Approval is set when a person
// was asked.
type Result struct {
	Decision Decision `json:"decision"`
	// Reason explains the decision in one short line; it goes to the audit
	// journal.
	Reason   string    `json:"reason,omitempty"`
	Approval *Approval `json:"approval,omitempty"`
}

// Authorize decides one request. For an action that needs a person it blocks
// until the approval is decided, the request times out or ctx ends; a timeout
// is a deny.
func (b *Broker) Authorize(ctx context.Context, req Request) (Decision, error) {
	res, err := b.AuthorizeResult(ctx, req)
	return res.Decision, err
}

// AuthorizeResult is Authorize with the approval that was asked, if any.
func (b *Broker) AuthorizeResult(ctx context.Context, req Request) (Result, error) {
	start := b.now()
	res, err := b.decide(ctx, req)
	b.record(req, res, start, err)
	return res, err
}

func (b *Broker) decide(ctx context.Context, req Request) (Result, error) {
	base := b.base(req)
	if base == Deny {
		return Result{Decision: Deny, Reason: b.denyReason(req)}, nil
	}
	if req.Path != "" {
		if _, err := Resolve(b.Roots(), req.Path); err != nil {
			return Result{Decision: Deny, Reason: "path is outside the allowed roots"}, nil
		}
	}
	if base == Allow {
		return Result{Decision: Allow, Reason: "allowed by the access profile"}, nil
	}
	if b.granted(req) {
		return Result{Decision: Allow, Reason: "covered by a 15-minute grant"}, nil
	}

	a, err := b.Request(ctx, req)
	if err != nil {
		return Result{Decision: Deny, Reason: err.Error(), Approval: &a}, err
	}
	reason := "denied by a person"
	if a.Decision == Allow {
		reason = "approved by a person"
	}
	return Result{Decision: a.Decision, Reason: reason, Approval: &a}, nil
}

// denyReason says which rule of the profile denied a request, for the audit
// line. It never widens a decision; it only explains one.
func (b *Broker) denyReason(req Request) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.paired != nil && req.DeviceID != "" && !b.paired(req.DeviceID) {
		return "device is not paired"
	}
	switch b.profile {
	case ProfileReadOnly:
		return "the read-only profile allows reads only"
	case ProfileWorkspace:
		return "the workspace profile does not allow " + string(req.Action)
	}
	return "denied by the access profile"
}

// base is the profile-only decision, before paths and grants.
func (b *Broker) base(req Request) Decision {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.paired != nil && req.DeviceID != "" && !b.paired(req.DeviceID) {
		return Deny
	}
	switch b.profile {
	case ProfileReadOnly:
		if req.Action == ActionRead {
			return Allow
		}
		return Deny
	case ProfileWorkspace:
		switch req.Action {
		case ActionRead:
			return Allow
		case ActionWrite:
			if req.Path == "" {
				return Ask
			}
			return Allow
		case ActionExecute:
			if b.allowedTools[req.Tool] {
				return Allow
			}
			return Ask
		}
		return Deny
	case ProfileInteractive:
		if req.Action == ActionRead {
			return Allow
		}
		return Ask
	default:
		return Deny
	}
}

// granted reports whether a 15-minute grant covers req. The key uses the
// requested path; every call still resolves it and checks the roots, so a
// grant never widens what a path may reach.
func (b *Broker) granted(req Request) bool {
	key := grantKey(req)
	now := b.now()
	b.mu.Lock()
	defer b.mu.Unlock()
	until, ok := b.grants[key]
	if !ok {
		return false
	}
	if !now.Before(until) {
		delete(b.grants, key)
		return false
	}
	return true
}

func grantKey(req Request) string {
	return string(req.Action) + "\x00" + req.DeviceID + "\x00" + req.Tool + "\x00" + req.Path
}

// Request creates an approval and waits for its answer. The returned approval
// carries the decision; a timeout or a cancelled context denies it.
func (b *Broker) Request(ctx context.Context, req Request) (Approval, error) {
	now := b.now()
	a := Approval{
		ID:        newID(),
		Request:   req,
		CreatedAt: now,
		ExpiresAt: now.Add(b.timeout),
	}
	st := &approvalState{approval: a, answer: make(chan Choice, 1)}

	b.mu.Lock()
	b.pending[a.ID] = st
	b.mu.Unlock()
	defer b.drop(a.ID)
	b.publish(event.TopicApprovalRequested, a)

	timer := time.NewTimer(b.timeout)
	defer timer.Stop()
	select {
	case <-st.answer:
		decided, _ := b.Approval(a.ID)
		return decided, nil
	case <-timer.C:
		b.finish(a.ID, DenyOnce, true)
		decided, _ := b.Approval(a.ID)
		return decided, fmt.Errorf("approval timed out after %s", b.timeout)
	case <-ctx.Done():
		b.finish(a.ID, DenyOnce, true)
		decided, _ := b.Approval(a.ID)
		return decided, ctx.Err()
	}
}

// drop forgets a finished approval.
func (b *Broker) drop(id string) {
	b.mu.Lock()
	delete(b.pending, id)
	b.mu.Unlock()
}

// Pending lists the approvals that are still waiting, oldest first.
func (b *Broker) Pending() []Approval {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]Approval, 0, len(b.pending))
	for _, st := range b.pending {
		if st.approval.DecidedAt == nil {
			out = append(out, st.approval)
		}
	}
	slices.SortFunc(out, func(x, y Approval) int { return x.CreatedAt.Compare(y.CreatedAt) })
	return out
}

// Approval returns one approval by id.
func (b *Broker) Approval(id string) (Approval, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	st, ok := b.pending[id]
	if !ok {
		return Approval{}, false
	}
	return st.approval, true
}

// Decide answers an approval. allow_15m also remembers a grant for the same
// device, tool and path until it expires.
func (b *Broker) Decide(id string, choice Choice) error {
	if choice != AllowOnce && choice != Allow15m && choice != DenyOnce {
		return fmt.Errorf("unknown approval choice %q", choice)
	}
	return b.finish(id, choice, false)
}

func (b *Broker) finish(id string, choice Choice, timedOut bool) error {
	now := b.now()
	b.mu.Lock()
	st, ok := b.pending[id]
	if !ok {
		b.mu.Unlock()
		return errors.New("no such approval")
	}
	if st.approval.DecidedAt != nil {
		b.mu.Unlock()
		return errors.New("the approval is already decided")
	}
	decision := Deny
	switch choice {
	case AllowOnce:
		decision = Allow
	case Allow15m:
		decision = Allow
		b.grants[grantKey(st.approval.Request)] = now.Add(b.grantTTL)
	}
	st.approval.DecidedAt = &now
	st.approval.Choice = choice
	st.approval.Decision = decision
	decided := st.approval
	select {
	case st.answer <- choice:
	default:
	}
	b.mu.Unlock()

	b.publish(event.TopicApprovalDecided, decided)
	if timedOut {
		return nil
	}
	return nil
}

// ClearGrants forgets every cached permission.
func (b *Broker) ClearGrants() {
	b.mu.Lock()
	defer b.mu.Unlock()
	clear(b.grants)
}

// AuditEntries reads the audit log from offset, at most limit lines.
func (b *Broker) AuditEntries(offset, limit int) ([]AuditEntry, error) {
	if b.audit == nil {
		return []AuditEntry{}, nil
	}
	return b.audit.Read(offset, limit)
}

// record writes the audit line.
func (b *Broker) record(req Request, res Result, start time.Time, err error) {
	if b.audit == nil {
		return
	}
	now := b.now()
	e := AuditEntry{
		Time:     now,
		Client:   req.Client,
		Tool:     req.Tool,
		Device:   req.DeviceID,
		Path:     req.Path,
		Frame:    req.Frame,
		Decision: string(res.Decision),
		Reason:   res.Reason,
		MS:       now.Sub(start).Milliseconds(),
	}
	if err != nil {
		e.Error = err.Error()
		if e.Reason == "" {
			e.Reason = err.Error()
		}
	}
	_ = b.audit.Append(e)
}

// publish sends an approval to the event bus when one is configured.
func (b *Broker) publish(topic event.Topic, a Approval) {
	if b.bus != nil {
		b.bus.PublishTopic(topic, a)
	}
}

// newID returns a random approval id.
func newID() string {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("a_%d", time.Now().UnixNano())
	}
	return "a_" + hex.EncodeToString(raw[:])
}
