package swarm

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// ErrUnsafeCommand says that the batch refuses to run a command: only
// read-only commands that cannot change a device are allowed.
var ErrUnsafeCommand = errors.New("swarm: not a safe read-only command")

// propPattern is a valid Android property name.
var propPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// pathPattern is a plain device path argument, with no shell syntax in it.
var pathPattern = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)

// safeDumpsys is the sections batch may read. Anything that could change a
// setting, start an activity or clear data is not here.
var safeDumpsys = map[string]bool{
	"battery": true,
	"cpuinfo": true,
	"display": true,
	"input":   true,
	"meminfo": true,
	"power":   true,
	"wifi":    true,
}

// SafeShell checks that argv is one of the read-only commands batch runs.
// The command is still passed to adb as argv, never to a shell; the whitelist
// keeps "perekat batch run" from becoming a remote-control hole.
func SafeShell(argv []string) error {
	if len(argv) == 0 {
		return fmt.Errorf("%w: empty command", ErrUnsafeCommand)
	}
	for _, arg := range argv {
		if arg == "" {
			return fmt.Errorf("%w: empty argument", ErrUnsafeCommand)
		}
		if len(arg) > 256 {
			return fmt.Errorf("%w: argument is too long", ErrUnsafeCommand)
		}
		if strings.ContainsAny(arg, "\x00\n\r") {
			return fmt.Errorf("%w: argument contains a control character", ErrUnsafeCommand)
		}
	}
	switch argv[0] {
	case "getprop":
		if len(argv) == 1 {
			return nil
		}
		if len(argv) == 2 && propPattern.MatchString(argv[1]) {
			return nil
		}
	case "dumpsys":
		if len(argv) == 2 && safeDumpsys[argv[1]] {
			return nil
		}
	case "wm":
		if len(argv) == 2 && (argv[1] == "size" || argv[1] == "density") {
			return nil
		}
	case "df":
		if len(argv) == 1 {
			return nil
		}
		if len(argv) == 2 && pathPattern.MatchString(argv[1]) {
			return nil
		}
	case "uptime":
		if len(argv) == 1 {
			return nil
		}
	}
	return fmt.Errorf("%w: %s", ErrUnsafeCommand, strings.Join(argv, " "))
}
