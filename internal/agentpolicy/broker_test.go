package agentpolicy

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/event"
)

func testBroker(t *testing.T, cfg Config) *Broker {
	t.Helper()
	if cfg.Roots == nil {
		cfg.Roots = []string{t.TempDir()}
	}
	if cfg.Audit == nil {
		a, err := OpenAudit(filepath.Join(t.TempDir(), "agent_audit.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { a.Close() })
		cfg.Audit = a
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 50 * time.Millisecond
	}
	return New(cfg)
}

func TestReadOnlyProfile(t *testing.T) {
	b := testBroker(t, Config{Profile: ProfileReadOnly})
	root := b.Roots()[0]

	if d, err := b.Authorize(context.Background(), Request{Tool: "fs_read", Action: ActionRead, Path: filepath.Join(root, "a.txt")}); err != nil || d != Allow {
		t.Fatalf("read: %v %v", d, err)
	}
	if d, _ := b.Authorize(context.Background(), Request{Tool: "fs_write", Action: ActionWrite, Path: filepath.Join(root, "a.txt")}); d != Deny {
		t.Fatalf("write = %v, want deny", d)
	}
	if d, _ := b.Authorize(context.Background(), Request{Tool: "command_run", Action: ActionExecute}); d != Deny {
		t.Fatalf("execute = %v, want deny", d)
	}
}

func TestPathOutsideRootsIsDenied(t *testing.T) {
	b := testBroker(t, Config{Profile: ProfileWorkspace})
	if d, _ := b.Authorize(context.Background(), Request{Tool: "fs_read", Action: ActionRead, Path: "/etc/passwd"}); d != Deny {
		t.Fatalf("outside root = %v, want deny", d)
	}
	if d, _ := b.Authorize(context.Background(), Request{Tool: "fs_read", Action: ActionRead, Path: "relative"}); d != Deny {
		t.Fatalf("relative = %v, want deny", d)
	}
}

func TestWorkspaceWriteAndAsk(t *testing.T) {
	b := testBroker(t, Config{Profile: ProfileWorkspace, AllowedTools: []string{"compute_submit"}})
	root := b.Roots()[0]

	if d, _ := b.Authorize(context.Background(), Request{Tool: "fs_write", Action: ActionWrite, Path: filepath.Join(root, "a.txt")}); d != Allow {
		t.Fatalf("write = %v, want allow", d)
	}
	if d, _ := b.Authorize(context.Background(), Request{Tool: "compute_submit", Action: ActionExecute}); d != Allow {
		t.Fatalf("allowlisted execute = %v, want allow", d)
	}
}

func TestAskIsApproved(t *testing.T) {
	bus := event.New()
	b := testBroker(t, Config{Profile: ProfileInteractive, Bus: bus, Timeout: 2 * time.Second})
	ch, cancel := bus.SubscribeTopics(event.TopicApprovalRequested, event.TopicApprovalDecided)
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		d, err := b.Authorize(context.Background(), Request{Tool: "fs_write", Action: ActionWrite, Path: filepath.Join(b.Roots()[0], "x")})
		if err == nil && d != Allow {
			t.Errorf("decision = %v, want allow", d)
		}
		errCh <- err
	}()

	var pending Approval
	select {
	case env := <-ch:
		if env.Topic != event.TopicApprovalRequested {
			t.Fatalf("topic = %v", env.Topic)
		}
		pending = env.Payload.(Approval)
	case <-time.After(time.Second):
		t.Fatal("no approval event")
	}
	if pending.Decision != "" {
		t.Fatalf("pending already decided: %+v", pending)
	}
	if err := b.Decide(pending.ID, AllowOnce); err != nil {
		t.Fatal(err)
	}
	if err := <-errCh; err != nil {
		t.Fatal(err)
	}

	select {
	case env := <-ch:
		if env.Topic != event.TopicApprovalDecided {
			t.Fatalf("topic = %v", env.Topic)
		}
		decided := env.Payload.(Approval)
		if decided.Decision != Allow || decided.Choice != AllowOnce {
			t.Fatalf("decided = %+v", decided)
		}
	case <-time.After(time.Second):
		t.Fatal("no decided event")
	}
}

func TestAskTimesOutToDeny(t *testing.T) {
	b := testBroker(t, Config{Profile: ProfileInteractive, Timeout: 20 * time.Millisecond})
	start := time.Now()
	d, err := b.Authorize(context.Background(), Request{Tool: "fs_write", Action: ActionWrite, Path: filepath.Join(b.Roots()[0], "x")})
	if d != Deny {
		t.Fatalf("decision = %v, want deny", d)
	}
	if err == nil {
		t.Fatal("expected a timeout error")
	}
	if time.Since(start) > time.Second {
		t.Fatal("waited too long")
	}
	if len(b.Pending()) != 0 {
		t.Fatalf("pending = %+v", b.Pending())
	}
}

func TestAskCancelledByContext(t *testing.T) {
	b := testBroker(t, Config{Profile: ProfileInteractive, Timeout: time.Hour})
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(20 * time.Millisecond); cancel() }()
	d, err := b.Authorize(ctx, Request{Tool: "fs_write", Action: ActionWrite, Path: filepath.Join(b.Roots()[0], "x")})
	if d != Deny || err == nil {
		t.Fatalf("got %v, %v", d, err)
	}
}

func TestAllow15mIsCached(t *testing.T) {
	now := time.Now()
	b := testBroker(t, Config{
		Profile: ProfileInteractive,
		Timeout: time.Second,
		Now:     func() time.Time { return now },
	})
	req := Request{Tool: "fs_write", Action: ActionWrite, Path: filepath.Join(b.Roots()[0], "x")}

	done := make(chan struct{})
	go func() {
		if id := waitApproval(t, b); id != "" {
			if err := b.Decide(id, Allow15m); err != nil {
				t.Error(err)
			}
		}
		close(done)
	}()
	if d, err := b.Authorize(context.Background(), req); err != nil || d != Allow {
		t.Fatalf("first = %v, %v", d, err)
	}
	<-done

	// Second call is answered from the cache without asking.
	if d, err := b.Authorize(context.Background(), req); err != nil || d != Allow {
		t.Fatalf("second = %v, %v", d, err)
	}

	// After the TTL it asks again and this time times out.
	now = now.Add(DefaultGrantTTL + time.Second)
	b.timeout = 20 * time.Millisecond
	if d, _ := b.Authorize(context.Background(), req); d != Deny {
		t.Fatalf("after expiry = %v, want deny", d)
	}
}

// waitApproval waits for an approval to appear and returns its id, or "".
func waitApproval(t *testing.T, b *Broker) string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if list := b.Pending(); len(list) > 0 {
			return list[0].ID
		}
		time.Sleep(time.Millisecond)
	}
	t.Error("no pending approval")
	return ""
}

func TestUnknownDeviceIsDenied(t *testing.T) {
	b := testBroker(t, Config{
		Profile: ProfileWorkspace,
		Paired:  func(id string) bool { return id == "known" },
	})
	root := b.Roots()[0]
	if d, _ := b.Authorize(context.Background(), Request{DeviceID: "stranger", Tool: "fs_read", Action: ActionRead, Path: filepath.Join(root, "a")}); d != Deny {
		t.Fatalf("stranger = %v, want deny", d)
	}
	if d, _ := b.Authorize(context.Background(), Request{DeviceID: "known", Tool: "fs_read", Action: ActionRead, Path: filepath.Join(root, "a")}); d != Allow {
		t.Fatalf("known = %v, want allow", d)
	}
}

func TestAuditRecordsDecisions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent_audit.jsonl")
	a, err := OpenAudit(path)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b := testBroker(t, Config{Profile: ProfileReadOnly, Audit: a})
	root := b.Roots()[0]
	b.Authorize(context.Background(), Request{Tool: "fs_read", Action: ActionRead, Path: filepath.Join(root, "a")})
	b.Authorize(context.Background(), Request{Tool: "fs_write", Action: ActionWrite, Path: filepath.Join(root, "a")})

	entries, err := a.Read(0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries = %+v", entries)
	}
	if entries[0].Decision != "allow" || entries[1].Decision != "deny" {
		t.Fatalf("decisions = %+v", entries)
	}
}

func TestDecideUnknownOrTwice(t *testing.T) {
	b := testBroker(t, Config{Profile: ProfileInteractive, Timeout: time.Hour})
	if err := b.Decide("nope", AllowOnce); err == nil {
		t.Fatal("deciding an unknown approval succeeded")
	}
	done := make(chan struct{})
	go func() {
		id := waitApproval(t, b)
		if id == "" {
			close(done)
			return
		}
		if err := b.Decide(id, AllowOnce); err != nil {
			t.Error(err)
		}
		if err := b.Decide(id, DenyOnce); err == nil {
			t.Error("deciding twice succeeded")
		}
		close(done)
	}()
	b.Authorize(context.Background(), Request{Tool: "fs_write", Action: ActionWrite, Path: filepath.Join(b.Roots()[0], "x")})
	<-done
	if err := b.Decide("anything", Choice("nope")); err == nil {
		t.Fatal("unknown choice accepted")
	}
}
