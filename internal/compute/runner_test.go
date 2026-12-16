package compute

import (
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

	"github.com/charg3d/perekat/internal/stream"
)

func testJob(t *testing.T, argv ...string) *Job {
	t.Helper()
	dir := t.TempDir()
	return &Job{Recipe: "test", Argv: argv, Dir: dir, Workspace: dir, Limits: Limits{Timeout: "10s"}}
}

func TestRunnerCapturesOutput(t *testing.T) {
	// One buffer per stream: os/exec copies stdout and stderr at the same
	// time, so sharing one bytes.Buffer would be a data race.
	var out, errOut bytes.Buffer
	job := testJob(t, "sh", "-c", "printf hello; printf err >&2")
	res, err := (&Runner{}).Run(context.Background(), job, IO{Stdout: &out, Stderr: &errOut})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 || out.String() != "hello" || errOut.String() != "err" {
		t.Fatalf("res = %+v, out = %q, err = %q", res, out.String(), errOut.String())
	}
}

func TestRunnerNonZeroExit(t *testing.T) {
	job := testJob(t, "sh", "-c", "exit 3")
	res, err := (&Runner{}).Run(context.Background(), job, IO{Stdout: io.Discard, Stderr: io.Discard})
	if err == nil {
		t.Fatal("expected an error")
	}
	if res.ExitCode != 3 {
		t.Fatalf("exit = %d, want 3", res.ExitCode)
	}
}

func TestRunnerOutputLimit(t *testing.T) {
	job := testJob(t, "sh", "-c", "while true; do printf '0123456789'; done")
	job.Limits = Limits{Timeout: "10s", MaxOutputBytes: 1000}
	var out bytes.Buffer
	res, err := (&Runner{}).Run(context.Background(), job, IO{Stdout: io.MultiWriter(&out), Stderr: io.Discard})
	if !errors.Is(err, ErrOutputLimit) {
		t.Fatalf("err = %v, want ErrOutputLimit", err)
	}
	if !res.Truncated || out.Len() > 1000 {
		t.Fatalf("res = %+v, wrote %d", res, out.Len())
	}
}

func TestRunnerTimeoutKills(t *testing.T) {
	job := testJob(t, "sh", "-c", "sleep 10")
	job.Limits = Limits{Timeout: "150ms"}
	start := time.Now()
	res, err := (&Runner{}).Run(context.Background(), job, IO{})
	if err == nil {
		t.Fatal("expected a timeout error")
	}
	if !res.Canceled {
		t.Fatalf("res = %+v, want canceled", res)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("took %s", elapsed)
	}
}

func TestRunnerContextCancelKills(t *testing.T) {
	job := testJob(t, "sh", "-c", "sleep 10")
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(100 * time.Millisecond); cancel() }()
	start := time.Now()
	_, err := (&Runner{}).Run(ctx, job, IO{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("the process was not killed")
	}
}

func TestRunnerArtifacts(t *testing.T) {
	ws := t.TempDir()
	out := filepath.Join(ws, "result.txt")
	job := &Job{
		Argv:      []string{"sh", "-c", "printf data > " + out},
		Dir:       t.TempDir(),
		Workspace: ws,
		Artifacts: []string{out},
		Limits:    Limits{Timeout: "10s"},
	}
	var gotName, gotData string
	_, err := (&Runner{}).Run(context.Background(), job, IO{
		Stdout: io.Discard, Stderr: io.Discard,
		Artifact: func(name string, r io.Reader) error {
			data, _ := io.ReadAll(r)
			gotName, gotData = name, string(data)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if gotName != "result.txt" || gotData != "data" {
		t.Fatalf("artifact = %q %q", gotName, gotData)
	}
}

func TestRunnerArtifactOutsideWorkspace(t *testing.T) {
	ws := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	job := &Job{
		Argv:      []string{"true"},
		Dir:       t.TempDir(),
		Workspace: ws,
		Artifacts: []string{outside},
	}
	if _, err := (&Runner{}).Run(context.Background(), job, IO{}); err == nil {
		t.Fatal("an artifact outside the workspace was delivered")
	}
}

// fakeStream is a stream.Stream backed by buffers.
type fakeStream struct {
	r, w   *bytes.Buffer
	ctx    context.Context
	closed bool
}

func (f *fakeStream) Read(p []byte) (int, error)  { return f.r.Read(p) }
func (f *fakeStream) Write(p []byte) (int, error) { return f.w.Write(p) }
func (f *fakeStream) Close() error                { f.closed = true; return nil }
func (f *fakeStream) Context() context.Context    { return f.ctx }
func (f *fakeStream) ID() uint64                  { return 1 }
func (f *fakeStream) Service() string             { return "" }
func (f *fakeStream) Reset(error) error           { return nil }
func (f *fakeStream) CloseWrite() error           { return nil }

// fakeMux hands out prepared streams in order.
type fakeMux struct {
	mu      sync.Mutex
	streams []*fakeStream
	opened  []stream.OpenOptions
}

func (m *fakeMux) Open(_ context.Context, opts stream.OpenOptions) (stream.Stream, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.opened = append(m.opened, opts)
	if len(m.streams) == 0 {
		return nil, errors.New("no more streams")
	}
	s := m.streams[0]
	m.streams = m.streams[1:]
	return s, nil
}

func TestOpenStreamsUsesMux(t *testing.T) {
	mux := &fakeMux{streams: []*fakeStream{
		{r: bytes.NewBufferString("in"), w: &bytes.Buffer{}, ctx: context.Background()},
		{r: bytes.NewBuffer(nil), w: &bytes.Buffer{}, ctx: context.Background()},
		{r: bytes.NewBuffer(nil), w: &bytes.Buffer{}, ctx: context.Background()},
		{r: bytes.NewBuffer(nil), w: &bytes.Buffer{}, ctx: context.Background()},
	}}
	inout, closeAll, err := OpenStreams(context.Background(), mux)
	if err != nil {
		t.Fatal(err)
	}
	if inout.Stdin == nil || inout.Stdout == nil || inout.Stderr == nil || inout.Artifact == nil {
		t.Fatalf("incomplete IO: %+v", inout)
	}
	if err := inout.Artifact("a.bin", strings.NewReader("data")); err != nil {
		t.Fatal(err)
	}
	if err := closeAll(); err != nil {
		t.Fatal(err)
	}
	if len(mux.opened) != 4 {
		t.Fatalf("opened = %+v", mux.opened)
	}
	if mux.opened[3].Service != "task.artifact" || string(mux.opened[3].Header) != "a.bin" {
		t.Fatalf("artifact open = %+v", mux.opened[3])
	}
}
