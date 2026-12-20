//go:build !race

package core

// raceDetector is false in a normal build.
const raceDetector = false
