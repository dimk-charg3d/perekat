package compute

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/charg3d/perekat/internal/stream"
)

// Isolation selects how a job is confined.
type Isolation int

const (
	// IsolationNone runs the argv directly, with limits enforced by the
	// runner itself (timeout, output cap).
	IsolationNone Isolation = iota
	// IsolationAuto adds systemd-run on Linux when it is installed.
	IsolationAuto
)

// ErrOutputLimit is returned when a job wrote more than its limit.
var ErrOutputLimit = errors.New("compute: output limit reached")

// ErrUnsupportedNetwork is returned for "network: none" where it cannot be
// enforced.
var ErrUnsupportedNetwork = errors.New("compute: network isolation is not supported on this platform")

// Runner starts jobs.
type Runner struct {
	Isolation Isolation
	// MaxOutputBytes is the fallback output cap.
	MaxOutputBytes int64
}

// IO is the input and output of a job. The writers are usually multiplexed
// streams; Artifact receives each declared artifact once the job succeeded.
type IO struct {
	Stdin    io.Reader
	Stdout   io.Writer
	Stderr   io.Writer
	Artifact func(name string, r io.Reader) error
}

// Result describes how a job ended.
type Result struct {
	ExitCode    int
	StartedAt   time.Time
	EndedAt     time.Time
	OutputBytes int64
	Truncated   bool
	Canceled    bool
}

// Mux is the part of stream.Mux a job needs. *stream.Mux satisfies it.
type Mux interface {
	Open(ctx context.Context, opts stream.OpenOptions) (stream.Stream, error)
}

// OpenStreams opens stdin, stdout and stderr as multiplexed streams. The
// caller passes the result to Run and closes the streams afterwards; stdin is
// half-closed when the job starts reading EOF.
func OpenStreams(ctx context.Context, mux Mux) (IO, func() error, error) {
	in, err := mux.Open(ctx, stream.OpenOptions{Service: "task.stdin"})
	if err != nil {
		return IO{}, nil, err
	}
	out, err := mux.Open(ctx, stream.OpenOptions{Service: "task.output"})
	if err != nil {
		in.Close()
		return IO{}, nil, err
	}
	errOut, err := mux.Open(ctx, stream.OpenOptions{Service: "task.output"})
	if err != nil {
		in.Close()
		out.Close()
		return IO{}, nil, err
	}
	inout := IO{Stdin: in, Stdout: out, Stderr: errOut, Artifact: func(name string, r io.Reader) error {
		a, err := mux.Open(ctx, stream.OpenOptions{Service: "task.artifact", Header: []byte(name)})
		if err != nil {
			return err
		}
		defer a.Close()
		if _, err := io.Copy(a, r); err != nil {
			return err
		}
		return a.CloseWrite()
	}}
	closeAll := func() error {
		in.Close()
		out.Close()
		return errOut.Close()
	}
	return inout, closeAll, nil
}

// Run starts job and waits for it. A cancelled context kills the whole
// process group.
func (r *Runner) Run(ctx context.Context, job *Job, inout IO) (Result, error) {
	if job == nil || len(job.Argv) == 0 {
		return Result{}, errors.New("compute: empty job")
	}
	res := Result{ExitCode: -1}
	limit := job.Limits.MaxOutputBytes
	if limit <= 0 {
		limit = r.MaxOutputBytes
	}
	if limit <= 0 {
		limit = 8 << 20
	}
	timeout, err := job.Limits.Duration(0)
	if err != nil {
		return res, err
	}

	runCtx := ctx
	var cancelTimeout context.CancelFunc
	if timeout > 0 {
		runCtx, cancelTimeout = context.WithTimeout(ctx, timeout)
		defer cancelTimeout()
	}
	runCtx, cancel := context.WithCancel(runCtx)
	defer cancel()

	argv, err := r.wrap(job)
	if err != nil {
		return res, err
	}

	cmd := exec.CommandContext(runCtx, argv[0], argv[1:]...)
	cmd.Dir = job.Dir
	cmd.Env = minimalEnv(job.Dir)
	cmd.Stdin = inout.Stdin
	if cmd.Stdin == nil {
		cmd.Stdin = strings.NewReader("")
	}

	var remaining atomic.Int64
	remaining.Store(limit)
	var written atomic.Int64
	var truncated atomic.Bool
	if inout.Stdout != nil {
		cmd.Stdout = &limitWriter{w: inout.Stdout, remaining: &remaining, written: &written, truncated: &truncated, cancel: cancel}
	}
	if inout.Stderr != nil {
		cmd.Stderr = &limitWriter{w: inout.Stderr, remaining: &remaining, written: &written, truncated: &truncated, cancel: cancel}
	}
	configureProcess(cmd)
	cmd.Cancel = func() error { return killGroup(cmd) }
	cmd.WaitDelay = 3 * time.Second

	res.StartedAt = time.Now()
	if err := cmd.Start(); err != nil {
		return res, err
	}
	err = cmd.Wait()
	res.EndedAt = time.Now()
	res.OutputBytes = written.Load()
	res.Truncated = truncated.Load()
	if cmd.ProcessState != nil {
		res.ExitCode = cmd.ProcessState.ExitCode()
	}
	switch {
	case ctx.Err() != nil:
		res.Canceled = true
		return res, ctx.Err()
	case res.Truncated:
		return res, ErrOutputLimit
	case runCtx.Err() != nil:
		res.Canceled = true
		return res, fmt.Errorf("compute: job stopped after %s: %w", timeout, runCtx.Err())
	case err != nil:
		return res, err
	}
	if err := r.deliverArtifacts(job, inout); err != nil {
		return res, err
	}
	return res, nil
}

// wrap adds isolation and resource prefixes when they are available.
func (r *Runner) wrap(job *Job) ([]string, error) {
	argv := append([]string{}, job.Argv...)
	if job.Network == "none" {
		if runtime.GOOS == "windows" {
			return nil, ErrUnsupportedNetwork
		}
		switch {
		case exists("unshare"):
			argv = append([]string{"unshare", "-n", "--"}, argv...)
		case exists("bwrap"):
			argv = append([]string{"bwrap", "--unshare-net", "--dev-bind", "/", "/"}, argv...)
		default:
			return nil, errors.New("compute: network isolation needs unshare or bwrap")
		}
	}
	if r.Isolation == IsolationAuto && runtime.GOOS == "linux" && exists("systemd-run") && userSystemd() {
		prefix := []string{"systemd-run", "--user", "--scope", "--collect", "--quiet"}
		if job.Limits.Mem > 0 {
			prefix = append(prefix, "-p", fmt.Sprintf("MemoryMax=%d", job.Limits.Mem))
		}
		if job.Limits.CPU > 0 {
			prefix = append(prefix, "-p", fmt.Sprintf("CPUQuota=%d%%", int(job.Limits.CPU*100)))
		}
		prefix = append(prefix, "--")
		argv = append(prefix, argv...)
	}
	return argv, nil
}

func exists(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

// userSystemd reports whether this user has a running systemd manager, which
// systemd-run --user needs.
func userSystemd() bool {
	_, err := os.Stat(fmt.Sprintf("/run/user/%d/systemd/private", os.Getuid()))
	return err == nil
}

// deliverArtifacts streams every declared artifact of a finished job.
func (r *Runner) deliverArtifacts(job *Job, inout IO) error {
	for _, a := range job.Artifacts {
		path, err := resolveExisting(a)
		if err != nil {
			return err
		}
		if !contained(job.Workspace, path) {
			return fmt.Errorf("compute: artifact %q is outside the workspace", a)
		}
		f, err := os.Open(path)
		if err != nil {
			return fmt.Errorf("compute: artifact %q: %w", a, err)
		}
		name := filepath.Base(path)
		if inout.Artifact != nil {
			err = inout.Artifact(name, f)
		}
		f.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// minimalEnv is a clean environment: PATH, a private HOME and TMPDIR, LANG.
func minimalEnv(dir string) []string {
	path := os.Getenv("PATH")
	if path == "" {
		path = "/usr/local/bin:/usr/bin:/bin"
	}
	env := []string{"PATH=" + path, "HOME=" + dir, "TMPDIR=" + dir, "LANG=C.UTF-8"}
	if runtime.GOOS == "windows" {
		env = append(env, "USERPROFILE="+dir, "TEMP="+dir, "TMP="+dir)
		if root := os.Getenv("SYSTEMROOT"); root != "" {
			env = append(env, "SYSTEMROOT="+root)
		}
	}
	return env
}

// limitWriter caps the bytes handed to one writer and cancels the job when
// the shared budget is exhausted. It always reports the whole slice as
// written so the copying goroutine keeps draining the process.
type limitWriter struct {
	w         io.Writer
	remaining *atomic.Int64
	written   *atomic.Int64
	truncated *atomic.Bool
	cancel    func()
}

func (l *limitWriter) Write(p []byte) (int, error) {
	n := len(p)
	left := l.remaining.Load()
	if left <= 0 {
		l.truncated.Store(true)
		l.cancel()
		return n, nil
	}
	if int64(n) > left {
		p = p[:left]
	}
	written, err := l.w.Write(p)
	l.remaining.Add(-int64(written))
	l.written.Add(int64(written))
	if int64(n) > left {
		l.truncated.Store(true)
		l.cancel()
	}
	if err != nil {
		return written, err
	}
	return n, nil
}
