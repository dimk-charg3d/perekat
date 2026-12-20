//go:build !unix

package doctor

import "errors"

// diskFree is not implemented on this platform: the check reports that it
// could not measure instead of guessing.
func diskFree(string) (uint64, error) {
	return 0, errors.New("free space is not measured on this platform")
}
