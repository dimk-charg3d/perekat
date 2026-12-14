//go:build !linux && !windows && !phone

package desktop

import (
	"fmt"
	"runtime"
)

// Capture is not implemented for this platform.
func Capture() ([]byte, error) {
	return nil, fmt.Errorf("screen capture is not supported on %s", runtime.GOOS)
}
