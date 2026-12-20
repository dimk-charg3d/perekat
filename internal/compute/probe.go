package compute

import (
	"bufio"
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Prober gathers the telemetry of one node.
type Prober interface {
	Probe(ctx context.Context) (Telemetry, error)
}

// LocalProber reads the telemetry of this device from the operating system:
// /proc on Linux, the runtime elsewhere. It never fails a job: missing files
// simply leave that field zero.
type LocalProber struct {
	// OllamaAddr is checked with a TCP connect; empty means 127.0.0.1:11434.
	OllamaAddr string
	// GPUPaths are extra device files that mean a GPU; /dev/nvidia0 is
	// always checked and nvidia-smi on PATH counts too.
	GPUPaths []string
	// Timeout bounds the Ollama probe; zero means 200ms.
	Timeout time.Duration
	// Now is the clock, for tests.
	Now func() time.Time
}

// Probe returns the current telemetry.
func (p *LocalProber) Probe(ctx context.Context) (Telemetry, error) {
	now := time.Now
	if p.Now != nil {
		now = p.Now
	}
	t := Telemetry{CPUCount: runtime.NumCPU(), At: now()}
	if data, err := os.ReadFile("/proc/loadavg"); err == nil {
		if fields := strings.Fields(string(data)); len(fields) > 0 {
			if v, err := strconv.ParseFloat(fields[0], 64); err == nil {
				t.Load1 = v
			}
		}
	}
	if data, err := os.ReadFile("/proc/meminfo"); err == nil {
		t.MemTotal, t.MemFree = parseMeminfo(data)
	}
	t.GPU = p.hasGPU()
	t.Ollama = p.hasOllama(ctx)
	return t, nil
}

// parseMeminfo reads the total memory and the available memory (free when the
// kernel does not report available). Values are in kB in the file.
func parseMeminfo(data []byte) (total, free int64) {
	var memFree int64
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		v, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			total = v * 1024
		case "MemFree:":
			memFree = v * 1024
		case "MemAvailable:":
			free = v * 1024
		}
	}
	if free == 0 {
		free = memFree
	}
	return total, free
}

func (p *LocalProber) hasGPU() bool {
	if _, err := exec.LookPath("nvidia-smi"); err == nil {
		return true
	}
	paths := append([]string{"/dev/nvidia0"}, p.GPUPaths...)
	for _, path := range paths {
		if path == "" {
			continue
		}
		if _, err := os.Stat(path); err == nil {
			return true
		}
	}
	return false
}

func (p *LocalProber) hasOllama(ctx context.Context) bool {
	addr := p.OllamaAddr
	if addr == "" {
		addr = "127.0.0.1:11434"
	}
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = 200 * time.Millisecond
	}
	d := net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// DialFunc opens a connection; *net.Dialer.DialContext has this shape.
type DialFunc func(ctx context.Context, network, address string) (net.Conn, error)

// MeasureRTT times a TCP connect to addr: a cheap reachability and latency
// probe for a peer. A nil dial uses the default dialer.
func MeasureRTT(ctx context.Context, dial DialFunc, addr string) (time.Duration, error) {
	if addr == "" {
		return 0, errors.New("compute: empty address")
	}
	if dial == nil {
		var d net.Dialer
		dial = d.DialContext
	}
	start := time.Now()
	conn, err := dial(ctx, "tcp", addr)
	if err != nil {
		return 0, err
	}
	conn.Close()
	return time.Since(start), nil
}
