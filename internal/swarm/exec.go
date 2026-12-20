package swarm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/charg3d/perekat/internal/adb"
)

// DefaultOutputLimit bounds what one device command may print. A status or a
// shell command prints little; a broken device must not exhaust memory.
const DefaultOutputLimit = 1 << 20

// errOutputTooLarge stops a command that prints more than its limit.
var errOutputTooLarge = errors.New("output too large")

// serialPattern is what adb accepts as a serial: a USB serial or host:port.
// It is repeated here because the adb package keeps its own check private.
var serialPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

// CheckSerial rejects a serial that could be read as an adb option or that a
// device would never have.
func CheckSerial(serial string) error {
	if !serialPattern.MatchString(serial) {
		return fmt.Errorf("swarm: invalid device serial %q", serial)
	}
	return nil
}

// Runner runs adb commands for the batch, one device at a time. The adb
// package's Client covers screenshots and device listing; the shell and file
// transfer it does not expose are run here, as argv, never through a shell.
type Runner struct {
	// Path is the adb program. Empty means adb.Locate at every call.
	Path string
	// Timeout bounds one command; zero uses adb.DefaultTimeout and a
	// negative value leaves the bound to the caller's context.
	Timeout time.Duration
	// OutputLimit bounds one command's output; zero uses DefaultOutputLimit.
	OutputLimit int
}

func (r *Runner) outputLimit() int {
	if r.OutputLimit <= 0 {
		return DefaultOutputLimit
	}
	return r.OutputLimit
}

// Run executes adb -s serial args... and returns its standard output.
func (r *Runner) Run(ctx context.Context, serial string, args ...string) ([]byte, error) {
	if err := CheckSerial(serial); err != nil {
		return nil, err
	}
	if len(args) == 0 {
		return nil, errors.New("swarm: no adb arguments")
	}
	path := r.Path
	if path == "" {
		var err error
		if path, err = adb.Locate(); err != nil {
			return nil, err
		}
	}
	timeout := r.Timeout
	if timeout == 0 {
		timeout = adb.DefaultTimeout
	}
	runCtx := ctx
	if timeout > 0 {
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > timeout {
			var cancel context.CancelFunc
			runCtx, cancel = context.WithTimeout(ctx, timeout)
			defer cancel()
		}
	}

	argv := append([]string{"-s", serial}, args...)
	cmd := exec.CommandContext(runCtx, path, argv...)
	// A killed adb may leave a child holding the pipe; do not wait for it.
	cmd.WaitDelay = time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out := &limitedWriter{max: r.outputLimit()}
	cmd.Stdout = out
	err := cmd.Run()
	if out.overflow {
		return nil, fmt.Errorf("adb %s on %s: the output is larger than %d bytes", args[0], serial, out.max)
	}
	if err != nil {
		if runCtx.Err() != nil {
			return nil, fmt.Errorf("adb %s on %s: %w", args[0], serial, runCtx.Err())
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("adb %s on %s: %s", args[0], serial, msg)
	}
	return out.buf.Bytes(), nil
}

// Shell runs a safe read-only shell command on a device. Anything outside the
// whitelist is refused before adb is started.
func (r *Runner) Shell(ctx context.Context, serial string, argv ...string) ([]byte, error) {
	if err := SafeShell(argv); err != nil {
		return nil, err
	}
	return r.Run(ctx, serial, append([]string{"shell"}, argv...)...)
}

// limitedWriter keeps at most max bytes and remembers that it had to stop.
// Returning an error makes the copying goroutine close the pipe, so the
// command is not left writing into nothing.
type limitedWriter struct {
	buf      bytes.Buffer
	max      int
	overflow bool
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	left := w.max - w.buf.Len()
	if left < len(p) {
		if left > 0 {
			w.buf.Write(p[:left])
		}
		w.overflow = true
		return len(p), errOutputTooLarge
	}
	return w.buf.Write(p)
}
