//go:build phone

package desktop

import "errors"

// Capture is not available on a phone.
func Capture() ([]byte, error) {
	return nil, errors.New("screen capture is not available on a phone")
}
