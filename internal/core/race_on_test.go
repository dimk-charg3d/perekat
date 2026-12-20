//go:build race

package core

// raceDetector is true in a -race build, where the race runtime's own
// allocations make a byte-count budget meaningless.
const raceDetector = true
