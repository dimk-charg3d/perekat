package doctor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Space thresholds: below the hard one a write will fail soon, below the soft
// one the person should make room.
const (
	minFreeHard = 100 << 20
	minFreeSoft = 1 << 30
)

// checkDiskSpace verifies that the places Perekat writes to have room.
func checkDiskSpace(ctx context.Context, env *Env) result {
	res := newResult("disk-space")
	dirs := []string{
		existingDir(env, env.ConfigDir),
		existingDir(env, env.HomeDir),
		existingDir(env, filepath.Join(env.HomeDir, "Перекат")),
	}
	seen := map[string]bool{}
	var checked, lowHard, lowSoft []string
	for _, dir := range dirs {
		if dir == "" || seen[dir] {
			continue
		}
		seen[dir] = true
		free, err := env.freeSpace(dir)
		if err != nil {
			res.detail(dir, "unknown: "+err.Error())
			continue
		}
		checked = append(checked, dir)
		res.detail(dir, humanBytes(free))
		switch {
		case free < minFreeHard:
			lowHard = append(lowHard, dir)
		case free < minFreeSoft:
			lowSoft = append(lowSoft, dir)
		}
	}
	if len(checked) == 0 {
		return res.finish(StatusSkipped, "free space could not be measured")
	}
	if len(lowHard) > 0 {
		return res.finish(StatusFail, "less than %s free in %s", humanBytes(minFreeHard), strings.Join(lowHard, ", ")).
			withFix("free up space: du -sh ~/Downloads ~/.local/share/Trash")
	}
	if len(lowSoft) > 0 {
		return res.finish(StatusWarn, "less than %s free in %s", humanBytes(minFreeSoft), strings.Join(lowSoft, ", ")).
			withFix("free up space: du -sh ~/Downloads ~/.local/share/Trash")
	}
	return res.finish(StatusOK, "enough free space in %s", strings.Join(checked, ", "))
}

// existingDir returns the nearest existing directory at or above path.
func existingDir(env *Env, path string) string {
	for path != "" {
		if info, err := env.stat(path); err == nil && info.IsDir() {
			return path
		}
		parent := filepath.Dir(path)
		if parent == path {
			break
		}
		path = parent
	}
	return ""
}

// humanBytes renders a byte count for people.
func humanBytes(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := uint64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// checkVersions reports the build version and the adb version, and warns
// about a development build or an old platform-tools.
func checkVersions(ctx context.Context, env *Env) result {
	res := newResult("versions")
	res.detail("perekat", env.Version)
	warnings := 0
	if env.Version == "" || env.Version == "(devel)" || strings.HasPrefix(env.Version, "dev") {
		warnings++
		res.detail("perekatProblem", "development build")
	}
	if path, err := adbPath(env); err == nil {
		if out, err := env.run(ctx, path, "version"); err == nil {
			line := firstLine(string(out))
			res.detail("adb", line)
			if patch, ok := adbPatch(line); ok && patch < 40 {
				warnings++
				res.detail("adbProblem", "platform-tools are old")
			}
		} else {
			res.detail("adb", "unknown")
		}
	}
	if warnings > 0 {
		return res.finish(StatusWarn, "%d version(s) are worth updating", warnings).
			withFix("install a release build of perekat, and update Android platform-tools")
	}
	return res.finish(StatusOK, "perekat %s", env.Version)
}

// firstLine returns the first non-empty line.
func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}

// adbPatch reads the patch number of "Android Debug Bridge version 1.0.41".
func adbPatch(line string) (int, bool) {
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return 0, false
	}
	parts := strings.Split(fields[len(fields)-1], ".")
	if len(parts) < 3 {
		return 0, false
	}
	n, err := strconv.Atoi(parts[len(parts)-1])
	if err != nil {
		return 0, false
	}
	return n, true
}

// checkSocket reports whether the daemon socket is live, absent or stale,
// and removes a stale one under --fix.
func checkSocket(ctx context.Context, env *Env) result {
	res := newResult("socket")
	path := env.SocketPath()
	res.detail("path", path)
	// The kernel's socket path field is short; ipc refuses more than 100.
	if len(path) > 100 {
		return res.finish(StatusFail, "the socket path is too long (%d bytes)", len(path)).
			withFix("set XDG_RUNTIME_DIR to a shorter directory")
	}
	info, err := env.stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return res.finish(StatusOK, "the daemon is not running (no socket)")
	}
	if err != nil {
		return res.finish(StatusFail, "cannot read the socket: %v", err)
	}
	if info.Mode()&os.ModeSocket == 0 {
		return res.finish(StatusWarn, "the socket path exists but is not a socket").
			withFix("move " + path + " away")
	}
	conn, err := env.dial(ctx, "unix", path)
	if err == nil {
		conn.Close()
		return res.finish(StatusOK, "the daemon is running")
	}
	if errors.Is(err, os.ErrPermission) {
		return res.finish(StatusFail, "the daemon socket is not accessible: %v", err).
			withFix("chmod 700 " + filepath.Dir(path))
	}
	res.repair = func(ctx context.Context, env *Env) error {
		return env.remove(path)
	}
	return res.finish(StatusWarn, "the daemon socket is stale: %v", err).
		withFix("rm " + path)
}
