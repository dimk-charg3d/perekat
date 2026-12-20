package doctor

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/charg3d/perekat/internal/discovery"
	"github.com/charg3d/perekat/internal/identity"
	"github.com/charg3d/perekat/internal/llm"
	"github.com/charg3d/perekat/internal/mcp"
	"github.com/charg3d/perekat/internal/version"
)

// Env is everything a check may touch. The zero value is unusable; DefaultEnv
// fills it from the real machine, and a test fills it with fakes. Every field
// that is nil falls back to the real thing through the helper below, so a test
// overrides only what it cares about.
type Env struct {
	// ConfigDir is the per-user configuration directory (identity, keys,
	// settings, token).
	ConfigDir string
	// HomeDir is where network folders live.
	HomeDir string
	// RuntimeDir is XDG_RUNTIME_DIR, where the daemon socket is when set.
	RuntimeDir string
	// Version is the build version of this binary.
	Version string

	Getenv       func(string) string
	LookPath     func(string) (string, error)
	Run          func(ctx context.Context, name string, args ...string) ([]byte, error)
	Stat         func(string) (os.FileInfo, error)
	ReadFile     func(string) ([]byte, error)
	Chmod        func(string, os.FileMode) error
	MkdirAll     func(string, os.FileMode) error
	Remove       func(string) error
	FreeSpace    func(string) (uint64, error)
	Dial         func(ctx context.Context, network, address string) (net.Conn, error)
	CheckUDPPort func(port int) error
	LocalIPs     func() []net.IP
	Now          func() time.Time
	Executable   func() (string, error)

	DiscoverLLM   func(context.Context) []llm.Endpoint
	InstallMCP    func(client, executable string, dryRun bool) (mcp.InstallResult, error)
	MCPConfigPath func(client string) (string, error)
}

// DefaultEnv reads the real machine.
func DefaultEnv() *Env {
	dir, _ := identity.Dir()
	home, _ := os.UserHomeDir()
	return &Env{
		ConfigDir:  dir,
		HomeDir:    home,
		RuntimeDir: os.Getenv("XDG_RUNTIME_DIR"),
		Version:    version.Version,
		DiscoverLLM: func(ctx context.Context) []llm.Endpoint {
			return llm.Discover(ctx, llm.DiscoverOptions{})
		},
		InstallMCP:    mcp.Install,
		MCPConfigPath: mcp.ConfigPath,
	}
}

// SocketPath is where the daemon listens for local clients: the runtime
// directory when it is set, otherwise the configuration directory.
func (e *Env) SocketPath() string {
	if e.RuntimeDir != "" {
		return filepath.Join(e.RuntimeDir, "perekat.sock")
	}
	return filepath.Join(e.ConfigDir, "perekat.sock")
}

func (e *Env) getenv(key string) string {
	if e.Getenv != nil {
		return e.Getenv(key)
	}
	return os.Getenv(key)
}

func (e *Env) lookPath(name string) (string, error) {
	if e.LookPath != nil {
		return e.LookPath(name)
	}
	return exec.LookPath(name)
}

func (e *Env) run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if e.Run != nil {
		return e.Run(ctx, name, args...)
	}
	cmd := exec.CommandContext(ctx, name, args...)
	// A killed adb or firewall command may leave a child holding the pipe.
	cmd.WaitDelay = time.Second
	return cmd.CombinedOutput()
}

func (e *Env) stat(path string) (os.FileInfo, error) {
	if e.Stat != nil {
		return e.Stat(path)
	}
	return os.Stat(path)
}

func (e *Env) readFile(path string) ([]byte, error) {
	if e.ReadFile != nil {
		return e.ReadFile(path)
	}
	return os.ReadFile(path)
}

func (e *Env) chmod(path string, mode os.FileMode) error {
	if e.Chmod != nil {
		return e.Chmod(path, mode)
	}
	return os.Chmod(path, mode)
}

func (e *Env) mkdirAll(path string, mode os.FileMode) error {
	if e.MkdirAll != nil {
		return e.MkdirAll(path, mode)
	}
	return os.MkdirAll(path, mode)
}

func (e *Env) remove(path string) error {
	if e.Remove != nil {
		return e.Remove(path)
	}
	return os.Remove(path)
}

func (e *Env) freeSpace(path string) (uint64, error) {
	if e.FreeSpace != nil {
		return e.FreeSpace(path)
	}
	return diskFree(path)
}

func (e *Env) dial(ctx context.Context, network, address string) (net.Conn, error) {
	if e.Dial != nil {
		return e.Dial(ctx, network, address)
	}
	d := net.Dialer{Timeout: time.Second}
	return d.DialContext(ctx, network, address)
}

func (e *Env) checkUDPPort(port int) error {
	if e.CheckUDPPort != nil {
		return e.CheckUDPPort(port)
	}
	pc, err := net.ListenPacket("udp4", fmt.Sprintf(":%d", port))
	if err != nil {
		return err
	}
	return pc.Close()
}

func (e *Env) localIPs() []net.IP {
	if e.LocalIPs != nil {
		return e.LocalIPs()
	}
	return discovery.LocalIPs()
}

func (e *Env) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e *Env) executable() (string, error) {
	if e.Executable != nil {
		return e.Executable()
	}
	return os.Executable()
}

func (e *Env) discoverLLM(ctx context.Context) []llm.Endpoint {
	if e.DiscoverLLM != nil {
		return e.DiscoverLLM(ctx)
	}
	return llm.Discover(ctx, llm.DiscoverOptions{})
}

func (e *Env) installMCP(client, executable string, dryRun bool) (mcp.InstallResult, error) {
	if e.InstallMCP != nil {
		return e.InstallMCP(client, executable, dryRun)
	}
	return mcp.Install(client, executable, dryRun)
}

func (e *Env) mcpConfigPath(client string) (string, error) {
	if e.MCPConfigPath != nil {
		return e.MCPConfigPath(client)
	}
	return mcp.ConfigPath(client)
}
