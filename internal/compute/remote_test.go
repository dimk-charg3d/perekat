package compute

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/agentpolicy"
	"github.com/charg3d/perekat/internal/protocol"
	"github.com/charg3d/perekat/internal/stream"
)

// pipeLink is one end of an in-memory packet pipe between two muxes.
type pipeLink struct {
	in   chan protocol.Packet
	peer *pipeLink
	done chan struct{}
	once *sync.Once
}

func newPipePair() (*pipeLink, *pipeLink) {
	done := make(chan struct{})
	once := &sync.Once{}
	a := &pipeLink{in: make(chan protocol.Packet, 256), done: done, once: once}
	b := &pipeLink{in: make(chan protocol.Packet, 256), done: done, once: once}
	a.peer, b.peer = b, a
	return a, b
}

func (l *pipeLink) Send(p protocol.Packet) error {
	select {
	case <-l.done:
		return errors.New("link closed")
	default:
	}
	select {
	case l.peer.in <- p:
		return nil
	case <-l.done:
		return errors.New("link closed")
	}
}

func (l *pipeLink) Receive() (protocol.Packet, error) {
	select {
	case p := <-l.in:
		return p, nil
	case <-l.done:
		return protocol.Packet{}, errors.New("link closed")
	}
}

func (l *pipeLink) Done() <-chan struct{} { return l.done }

func (l *pipeLink) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

var (
	selfA = protocol.Identity{DeviceID: "aaaaaaaa_aaaa_4aaa_aaaa_aaaaaaaaaaaa", DeviceName: "A", DeviceType: "desktop"}
	selfB = protocol.Identity{DeviceID: "bbbbbbbb_bbbb_4bbb_bbbb_bbbbbbbbbbbb", DeviceName: "B", DeviceType: "desktop"}
)

// muxPair returns two connected muxes, A and B, closed with the test.
func muxPair(t *testing.T) (*stream.Mux, *stream.Mux) {
	t.Helper()
	la, lb := newPipePair()
	ma, err := stream.New(stream.Config{Link: la, Peer: selfB, Self: selfA, IdleTimeout: -1})
	if err != nil {
		t.Fatal(err)
	}
	mb, err := stream.New(stream.Config{Link: lb, Peer: selfA, Self: selfB, IdleTimeout: -1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ma.Close()
		mb.Close()
	})
	return ma, mb
}

// fakeAuthorizer records requests and answers with allow, or waits for
// approve when wait is set.
type fakeAuthorizer struct {
	mu      sync.Mutex
	reqs    []agentpolicy.Request
	allow   bool
	wait    chan struct{}
	decided chan struct{}
}

func (f *fakeAuthorizer) Authorize(ctx context.Context, req agentpolicy.Request) (agentpolicy.Decision, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	wait := f.wait
	f.mu.Unlock()
	if wait != nil {
		if f.decided != nil {
			close(f.decided)
		}
		select {
		case <-wait:
		case <-ctx.Done():
			return agentpolicy.Deny, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.allow {
		return agentpolicy.Allow, nil
	}
	return agentpolicy.Deny, nil
}

func (f *fakeAuthorizer) requests() []agentpolicy.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]agentpolicy.Request{}, f.reqs...)
}

// remotePair starts a manager, its remote server on B and a client on A.
func remotePair(t *testing.T, auth RemoteAuthorizer) (*Manager, *RemoteClient) {
	t.Helper()
	ma, mb := muxPair(t)
	m, _ := managerFor(t)
	srv := &RemoteServer{Manager: m, Policy: auth, Peer: selfA.DeviceID, Poll: 5 * time.Millisecond}
	if err := mb.Handle(ServiceCompute, srv.Handle); err != nil {
		t.Fatal(err)
	}
	return m, &RemoteClient{Mux: ma}
}

func TestRemoteRecipes(t *testing.T) {
	auth := &fakeAuthorizer{allow: true}
	_, cli := remotePair(t, auth)
	recipes, err := cli.Recipes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(recipes) == 0 || recipes[0].Name != "artifact" {
		t.Fatalf("recipes = %+v", recipes)
	}
	found := false
	for _, r := range recipes {
		if r.Name == "echo" {
			found = true
		}
	}
	if !found {
		t.Fatalf("echo is missing from %+v", recipes)
	}
	reqs := auth.requests()
	if len(reqs) != 1 || reqs[0].Action != agentpolicy.ActionRead || reqs[0].DeviceID != selfA.DeviceID {
		t.Fatalf("policy requests = %+v", reqs)
	}
}

func TestRemoteSubmitWaitsForApproval(t *testing.T) {
	auth := &fakeAuthorizer{allow: true, wait: make(chan struct{}), decided: make(chan struct{})}
	m, cli := remotePair(t, auth)

	type answer struct {
		task Task
		err  error
	}
	got := make(chan answer, 1)
	go func() {
		task, err := cli.Submit(context.Background(), SubmitRequest{Recipe: "echo"})
		got <- answer{task, err}
	}()

	// The request must reach the broker before anything runs.
	select {
	case <-auth.decided:
	case <-time.After(5 * time.Second):
		t.Fatal("the submit never reached the authorizer")
	}
	if list := m.List(); len(list) != 0 {
		t.Fatal("the recipe ran before the approval")
	}
	close(auth.wait)

	var res answer
	select {
	case res = <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("submit did not return")
	}
	if res.err != nil {
		t.Fatal(res.err)
	}
	if res.task.State != StateQueued && res.task.State != StateRunning {
		t.Fatalf("task = %+v", res.task)
	}
	waitDone(t, m, res.task.ID)
	reqs := auth.requests()
	if len(reqs) != 1 || reqs[0].Action != agentpolicy.ActionExecute || reqs[0].Tool != "compute_submit" {
		t.Fatalf("policy requests = %+v", reqs)
	}
}

func TestRemoteSubmitDenied(t *testing.T) {
	auth := &fakeAuthorizer{allow: false}
	m, cli := remotePair(t, auth)
	if _, err := cli.Submit(context.Background(), SubmitRequest{Recipe: "echo"}); err == nil {
		t.Fatal("a denied submit was accepted")
	}
	if list := m.List(); len(list) != 0 {
		t.Fatalf("a denied submit started a job: %+v", list)
	}
}

func TestRemoteStatusLogsCancel(t *testing.T) {
	auth := &fakeAuthorizer{allow: true}
	m, cli := remotePair(t, auth)

	task, err := cli.Submit(context.Background(), SubmitRequest{Recipe: "slow"})
	if err != nil {
		t.Fatal(err)
	}
	status, err := cli.Status(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if status.ID != task.ID {
		t.Fatalf("status = %+v", status)
	}
	if err := cli.Cancel(context.Background(), task.ID); err != nil {
		t.Fatal(err)
	}
	waitDone(t, m, task.ID)

	if _, err := cli.Status(context.Background(), "t_missing"); err == nil {
		t.Fatal("status of a missing task succeeded")
	}
}

func TestRemoteLogsWithOffset(t *testing.T) {
	auth := &fakeAuthorizer{allow: true}
	m, cli := remotePair(t, auth)

	task, err := cli.Submit(context.Background(), SubmitRequest{Recipe: "echo"})
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, m, task.ID)

	var got []byte
	var last RemoteEvent
	err = cli.Logs(context.Background(), task.ID, 2, 1024, false, func(ev RemoteEvent) error {
		got = append(got, ev.Data...)
		last = ev
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	full, _, err := m.Logs(task.ID, 0, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(full[2:]) {
		t.Fatalf("logs = %q, want %q", got, full[2:])
	}
	if last.NextOffset != int64(len(full)) || last.More {
		t.Fatalf("last event = %+v, want the whole tail", last)
	}
}

func TestRemoteLogsFollow(t *testing.T) {
	auth := &fakeAuthorizer{allow: true}
	m, cli := remotePair(t, auth)

	task, err := cli.Submit(context.Background(), SubmitRequest{Recipe: "slow"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := make(chan RemoteEvent, 32)
	done := make(chan error, 1)
	go func() {
		done <- cli.Logs(ctx, task.ID, 0, 1024, true, func(ev RemoteEvent) error {
			events <- ev
			return nil
		})
	}()
	// Cancel the job from the side, then the follower must end by itself.
	time.Sleep(20 * time.Millisecond)
	if err := m.Cancel(task.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the follower did not end after the task finished")
	}
	close(events)
	for ev := range events {
		if ev.Done && ev.More {
			t.Fatalf("final event = %+v", ev)
		}
	}
}

func TestRemoteTruncatedStreamIsAnError(t *testing.T) {
	ma, mb := muxPair(t)
	// A server that takes the request and closes without an answer, as a
	// crash or a broken stream would.
	if err := mb.Handle(ServiceCompute, func(_ context.Context, s stream.Stream) error {
		_, err := bufio.NewReader(s).ReadBytes('\n')
		return err
	}); err != nil {
		t.Fatal(err)
	}
	cli := &RemoteClient{Mux: ma}
	if _, err := cli.Submit(context.Background(), SubmitRequest{Recipe: "echo"}); err == nil {
		t.Fatal("a stream closed before the answer was reported as success")
	}
}

func TestRemoteVersionMismatch(t *testing.T) {
	ma, mb := muxPair(t)
	m, _ := managerFor(t)
	srv := &RemoteServer{Manager: m, Policy: &fakeAuthorizer{allow: true}, Peer: selfA.DeviceID}
	if err := mb.Handle(ServiceCompute, srv.Handle); err != nil {
		t.Fatal(err)
	}
	s, err := ma.Open(context.Background(), stream.OpenOptions{Service: ServiceCompute})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Write([]byte(`{"version":99,"op":"recipes"}` + "\n")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4096)
	n, _ := s.Read(buf)
	if n == 0 || !containsString(string(buf[:n]), "version") {
		t.Fatalf("answer = %q", buf[:n])
	}
}

func containsString(haystack, needle string) bool { return strings.Contains(haystack, needle) }

// remoteFakeStream is an in-memory stream for the handler: it reads fixed input and
// keeps whatever the handler writes.
type remoteFakeStream struct {
	r   io.Reader
	out bytes.Buffer
	ctx context.Context
}

func (f *remoteFakeStream) Read(p []byte) (int, error)  { return f.r.Read(p) }
func (f *remoteFakeStream) Write(p []byte) (int, error) { return f.out.Write(p) }
func (f *remoteFakeStream) Close() error                { return nil }
func (f *remoteFakeStream) Context() context.Context    { return f.ctx }
func (f *remoteFakeStream) ID() uint64                  { return 1 }
func (f *remoteFakeStream) Service() string             { return ServiceCompute }
func (f *remoteFakeStream) Reset(error) error           { return nil }
func (f *remoteFakeStream) CloseWrite() error           { return nil }

func TestRemoteRejectsOversizedRequest(t *testing.T) {
	auth := &fakeAuthorizer{allow: true}
	m, _ := managerFor(t)
	srv := &RemoteServer{Manager: m, Policy: auth}
	s := &remoteFakeStream{r: strings.NewReader(strings.Repeat("x", maxRemoteRequest+1)), ctx: context.Background()}
	if err := srv.Handle(context.Background(), s); !errors.Is(err, errRemoteRequestTooLarge) {
		t.Fatalf("Handle = %v, want errRemoteRequestTooLarge", err)
	}
	if len(auth.requests()) != 0 {
		t.Fatal("an oversized request reached the policy")
	}
}

func TestRemoteBrokenRequest(t *testing.T) {
	m, _ := managerFor(t)
	srv := &RemoteServer{Manager: m, Policy: &fakeAuthorizer{allow: true}}
	s := &remoteFakeStream{r: strings.NewReader("{not json}\n"), ctx: context.Background()}
	if err := srv.Handle(context.Background(), s); err == nil {
		t.Fatal("a broken request was accepted")
	}
}

func TestRemoteSubmitCarriesPriorityAndLimits(t *testing.T) {
	m, cli := remotePair(t, &fakeAuthorizer{allow: true})
	task, err := cli.Submit(context.Background(), SubmitRequest{
		Recipe:   "slow",
		Priority: 7,
		Limits:   &Limits{CPU: 1, Mem: 1 << 20, Timeout: "5s"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if task.Priority != 7 {
		t.Fatalf("task = %+v, want priority 7", task)
	}
	if err := m.Cancel(task.ID); err != nil {
		t.Fatal(err)
	}
	waitDone(t, m, task.ID)
}

// waitRemoteData reads events until want appears in their data.
func waitRemoteData(t *testing.T, events <-chan RemoteEvent, want string, timeout time.Duration) string {
	t.Helper()
	deadline := time.After(timeout)
	var b strings.Builder
	for {
		select {
		case ev := <-events:
			if ev.Error != "" {
				t.Fatalf("remote error: %s", ev.Error)
			}
			b.Write(ev.Data)
			if strings.Contains(b.String(), want) {
				return b.String()
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %q; got %q", want, b.String())
		}
	}
}

func TestRemoteLogsStreamIncrementally(t *testing.T) {
	m, cli := remotePair(t, &fakeAuthorizer{allow: true})
	gate := t.TempDir()
	task, err := cli.Submit(context.Background(), SubmitRequest{Recipe: "gated", Args: map[string]string{"path": gate}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := make(chan RemoteEvent, 64)
	done := make(chan error, 1)
	go func() {
		done <- cli.Logs(ctx, task.ID, 0, 4096, true, func(ev RemoteEvent) error {
			events <- ev
			return nil
		})
	}()

	if err := os.WriteFile(filepath.Join(gate, "start"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := waitRemoteData(t, events, "one", 10*time.Second); got != "one" {
		t.Fatalf("first data = %q", got)
	}
	if st, _ := m.Status(task.ID); st.State != StateRunning {
		t.Fatalf("task finished before the second stage: %+v", st)
	}
	if err := os.WriteFile(filepath.Join(gate, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := waitRemoteData(t, events, "two", 10*time.Second); got != "two" {
		t.Fatalf("second data = %q", got)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the follower did not end")
	}
	waitDone(t, m, task.ID)
}

func TestDispatcherPicksFreestPeer(t *testing.T) {
	ma, mb := muxPair(t)
	m, _ := managerFor(t)
	srv := &RemoteServer{Manager: m, Policy: &fakeAuthorizer{allow: true}, Peer: selfA.DeviceID, Poll: 5 * time.Millisecond}
	if err := mb.Handle(ServiceCompute, srv.Handle); err != nil {
		t.Fatal(err)
	}
	reg := NewRegistry()
	reg.Update(Node{ID: "busy", Telemetry: Telemetry{Load1: 16, CPUCount: 2, MemTotal: 100, MemFree: 5}})
	reg.Update(Node{ID: "idle", Telemetry: Telemetry{Load1: 0, CPUCount: 2, MemTotal: 100, MemFree: 90}})
	opened := ""
	d := &Dispatcher{Registry: reg, Open: func(id string) (RemoteMux, bool) {
		opened = id
		return ma, true
	}}
	task, node, err := d.Submit(context.Background(), SubmitRequest{Recipe: "echo"}, Requirements{})
	if err != nil {
		t.Fatal(err)
	}
	if opened != "idle" || node.ID != "idle" || task.Node != "idle" {
		t.Fatalf("opened %q, node %+v, task %+v", opened, node, task)
	}
	waitDone(t, m, task.ID)

	empty := &Dispatcher{Registry: NewRegistry()}
	if _, _, err := empty.Submit(context.Background(), SubmitRequest{Recipe: "echo"}, Requirements{}); !errors.Is(err, ErrNoNode) {
		t.Fatalf("empty dispatcher = %v, want ErrNoNode", err)
	}
}
