//go:build linux && !phone

package desktop

import (
	"errors"
	"fmt"
	"os/exec"
)

// Capture takes a screenshot and returns it as PNG. It uses the first tool it
// finds: grim (Wayland), spectacle, scrot or ImageMagick's import (X11).
func Capture() ([]byte, error) {
	tools := []struct {
		name string
		args []string
	}{
		{"grim", []string{"-"}},
		{"spectacle", []string{"-b", "-n", "-o", "/dev/stdout"}},
		{"scrot", []string{"-o", "-"}},
		{"import", []string{"-window", "root", "png:-"}},
	}
	var lastErr error
	for _, tool := range tools {
		path, err := exec.LookPath(tool.name)
		if err != nil {
			continue
		}
		out, err := exec.Command(path, tool.args...).Output()
		if err == nil && len(out) > 0 {
			return out, nil
		}
		lastErr = fmt.Errorf("%s: %w", tool.name, err)
	}
	if lastErr == nil {
		lastErr = errors.New("no screenshot tool found (grim, spectacle, scrot or import)")
	}
	return nil, lastErr
}
