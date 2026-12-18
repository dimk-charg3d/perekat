package task

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/stream"
)

// fakeStream is an in-memory stream. Reads come from a fixed request, writes
// accumulate in a buffer.
type fakeStream struct {
	r      io.Reader
	ctx    context.Context
	cancel context.CancelFunc

	wmu  sync.Mutex
	buf  bytes.Buffer
	once sync.Once
}

func newFakeStream(req Request) *fakeStream {
	data, _ := json.Marshal(req)
	ctx, cancel := context.WithCancel(context.Background())
	return &fakeStream{r: bytes.NewReader(data), ctx: ctx, cancel: cancel}
}

func (f *fakeStream) Read(p []byte) (int, error) { return f.r.Read(p) }
func (f *fakeStream) Context() context.Context   { return f.ctx }
func (f *fakeStream) ID() uint64                 { return 1 }
func (f *fakeStream) Service() string            { return "test" }
func (f *fakeStream) Close() error               { f.cancel(); return nil }
func (f *fakeStream) CloseWrite() error          { return nil }
func (f *fakeStream) Reset(err error) error      { f.cancel(); return nil }
func (f *fakeStream) Write(p []byte) (int, error) {
	f.wmu.Lock()
	defer f.wmu.Unlock()
	return f.buf.Write(p)
}

func (f *fakeStream) updates(t *testing.T) []Update {
	t.Helper()
	ups, err := f.decodeUpdates()
	if err != nil {
		t.Fatal(err)
	}
	return ups
}

func (f *fakeStream) decodeUpdates() ([]Update, error) {
	f.wmu.Lock()
	defer f.wmu.Unlock()
	var out []Update
	dec := json.NewDecoder(bytes.NewReader(f.buf.Bytes()))
	for {
		var u Update
		if err := dec.Decode(&u); err == io.EOF {
			break
		} else if err != nil {
			return nil, fmt.Errorf("decode update: %w", err)
		}
		out = append(out, u)
	}
	return out, nil
}

func mustRegistry(t *testing.T, service string, h Handler) *Registry {
	t.Helper()
	r := NewRegistry()
	if err := r.Register(service, h); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestDispatchProgress(t *testing.T) {
	r := mustRegistry(t, "compute.exec", func(ctx context.Context, req Request, emit func(Update)) (json.RawMessage, error) {
		emit(Update{State: StateRunning, Progress: 0.5, Message: "half"})
		return json.RawMessage(`{"ok":true}`), nil
	})
	s := newFakeStream(Request{ID: "r1", Service: "compute.exec"})
	if err := r.Dispatch(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	ups := s.updates(t)
	if len(ups) != 3 {
		t.Fatalf("got %d updates: %+v", len(ups), ups)
	}
	if ups[0].State != StateRunning {
		t.Errorf("first = %+v", ups[0])
	}
	if ups[1].State != StateRunning || ups[1].Progress != 0.5 || ups[1].Message != "half" {
		t.Errorf("progress = %+v", ups[1])
	}
	if ups[2].State != StateDone || string(ups[2].Result) != `{"ok":true}` {
		t.Errorf("final = %+v", ups[2])
	}
	for _, u := range ups {
		if u.ID != "r1" {
			t.Errorf("update id = %q", u.ID)
		}
	}
}

func TestDispatchHandlerError(t *testing.T) {
	r := mustRegistry(t, "compute.exec", func(ctx context.Context, req Request, emit func(Update)) (json.RawMessage, error) {
		return nil, errors.New("boom")
	})
	s := newFakeStream(Request{ID: "r2", Service: "compute.exec"})
	err := r.Dispatch(context.Background(), s)
	if err == nil || err.Error() != "boom" {
		t.Fatalf("Dispatch = %v", err)
	}
	ups := s.updates(t)
	last := ups[len(ups)-1]
	if last.State != StateFailed || last.Err != "boom" {
		t.Fatalf("final = %+v", last)
	}
}

func TestDispatchCancel(t *testing.T) {
	started := make(chan struct{})
	r := mustRegistry(t, "compute.exec", func(ctx context.Context, req Request, emit func(Update)) (json.RawMessage, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	s := newFakeStream(Request{ID: "r3", Service: "compute.exec"})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Dispatch(ctx, s) }()
	<-started
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Dispatch did not return after cancel")
	}
	ups := s.updates(t)
	last := ups[len(ups)-1]
	if last.State != StateCanceled {
		t.Fatalf("final = %+v", last)
	}
}

func TestDispatchUnknownService(t *testing.T) {
	r := NewRegistry()
	s := newFakeStream(Request{ID: "r4", Service: "nope"})
	if err := r.Dispatch(context.Background(), s); !errors.Is(err, ErrUnknownService) {
		t.Fatalf("Dispatch = %v", err)
	}
	ups := s.updates(t)
	if len(ups) != 1 || ups[0].State != StateFailed {
		t.Fatalf("updates = %+v", ups)
	}
}

func TestRegisterDuplicate(t *testing.T) {
	r := mustRegistry(t, "compute.exec", func(ctx context.Context, req Request, emit func(Update)) (json.RawMessage, error) {
		return nil, nil
	})
	h := func(ctx context.Context, req Request, emit func(Update)) (json.RawMessage, error) { return nil, nil }
	if err := r.Register("compute.exec", h); err == nil {
		t.Fatal("duplicate registration accepted")
	}
	if err := r.Register("compute.exec", nil); err == nil {
		t.Fatal("nil handler accepted")
	}
}

func TestConcurrentTasks(t *testing.T) {
	r := mustRegistry(t, "compute.exec", func(ctx context.Context, req Request, emit func(Update)) (json.RawMessage, error) {
		emit(Update{State: StateRunning, Progress: 0.5})
		return json.RawMessage(fmt.Sprintf(`{"id":%q}`, req.ID)), nil
	})
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := fmt.Sprintf("t%d", i)
			s := newFakeStream(Request{ID: id, Service: "compute.exec"})
			if err := r.Dispatch(context.Background(), s); err != nil {
				errs <- err
				return
			}
			ups, err := s.decodeUpdates()
			if err != nil {
				errs <- err
				return
			}
			last := ups[len(ups)-1]
			if last.State != StateDone || string(last.Result) != fmt.Sprintf(`{"id":%q}`, id) {
				errs <- fmt.Errorf("%s: final = %+v", id, last)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

var _ stream.Stream = (*fakeStream)(nil)

func TestDispatchObserved(t *testing.T) {
	h := func(ctx context.Context, req Request, emit func(Update)) (json.RawMessage, error) {
		emit(Update{State: StateRunning, Progress: 0.5, Message: "half"})
		return json.RawMessage(`{"ok":true}`), nil
	}
	r := mustRegistry(t, "echo", h)
	s := newFakeStream(Request{ID: "t1", Service: "echo"})

	var seen []Update
	if err := r.DispatchObserved(context.Background(), s, func(u Update) { seen = append(seen, u) }); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	written := s.updates(t)
	if len(seen) != len(written) {
		t.Fatalf("observer saw %d updates, stream got %d", len(seen), len(written))
	}
	for i := range seen {
		if seen[i].ID != "t1" || seen[i].State != written[i].State || seen[i].Progress != written[i].Progress {
			t.Errorf("update %d observed as %+v, written as %+v", i, seen[i], written[i])
		}
	}
	if last := seen[len(seen)-1]; last.State != StateDone || string(last.Result) != `{"ok":true}` {
		t.Errorf("final update = %+v, want done with the result", last)
	}
}

// repeatReader yields n copies of one byte without allocating them.
type repeatReader struct {
	n int64
	b byte
}

func (r *repeatReader) Read(p []byte) (int, error) {
	if r.n <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > r.n {
		p = p[:r.n]
	}
	for i := range p {
		p[i] = r.b
	}
	r.n -= int64(len(p))
	return len(p), nil
}

// hugeRequest is a valid Request whose meta field is bigger than any request
// should be: the decoder would buffer all of it.
func hugeRequest(n int64) io.Reader {
	return io.MultiReader(
		strings.NewReader(`{"id":"big","service":"compute.exec","meta":{"a":"`),
		&repeatReader{n: n, b: 'x'},
		strings.NewReader(`"}}`),
	)
}

func TestDispatchRejectsOversizedRequest(t *testing.T) {
	r := mustRegistry(t, "compute.exec", func(context.Context, Request, func(Update)) (json.RawMessage, error) {
		t.Error("the handler of an oversized request ran")
		return nil, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &fakeStream{r: hugeRequest(MaxRequestBytes), ctx: ctx, cancel: cancel}
	if err := r.Dispatch(context.Background(), s); !errors.Is(err, ErrRequestTooLarge) {
		t.Fatalf("Dispatch = %v, want ErrRequestTooLarge", err)
	}
}

// At exactly MaxRequestBytes the request still fits: only a byte beyond the
// limit is an error.
func TestLimitedReaderBoundary(t *testing.T) {
	buf := make([]byte, 8)
	l := &limitedReader{r: strings.NewReader("abc"), left: 3}
	if n, err := l.Read(buf); n != 3 || err != nil {
		t.Fatalf("Read = %d, %v", n, err)
	}
	if n, err := l.Read(buf); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("Read at the limit = %d, %v; want EOF, not too large", n, err)
	}

	l = &limitedReader{r: strings.NewReader("abcd"), left: 3}
	if n, _ := l.Read(buf); n != 3 {
		t.Fatalf("Read = %d, want 3", n)
	}
	if _, err := l.Read(buf); !errors.Is(err, ErrRequestTooLarge) {
		t.Fatalf("Read past the limit = %v, want ErrRequestTooLarge", err)
	}
}
