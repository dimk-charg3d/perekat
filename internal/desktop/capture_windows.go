//go:build windows

package desktop

import (
	"errors"
	"fmt"
	"os/exec"
)

// Capture takes a screenshot and returns it as PNG. It uses ffmpeg's gdigrab
// when ffmpeg is installed.
func Capture() ([]byte, error) {
	path, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, errors.New("screen capture needs ffmpeg on Windows")
	}
	out, err := exec.Command(path,
		"-hide_banner", "-loglevel", "error",
		"-f", "gdigrab", "-frames:v", "1",
		"-f", "image2pipe", "-vcodec", "png", "-",
	).Output()
	if err != nil {
		return nil, fmt.Errorf("ffmpeg: %w", err)
	}
	return out, nil
}
