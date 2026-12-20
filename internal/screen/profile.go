package screen

import (
	"fmt"
	"strings"
)

// Profile is a named quality preset. The name says what the picture is for,
// not how it is encoded: an agent navigating by labels wants tiny, an agent
// reading small text wants crisp.
type Profile string

const (
	// ProfileTiny is for navigation: enough to see where things are, small
	// enough to be cheap in a model's context.
	ProfileTiny Profile = "tiny"
	// ProfileBalanced is the everyday frame: readable text and a modest size.
	ProfileBalanced Profile = "balanced"
	// ProfileCrisp is for small text: a high resolution and a high quality.
	ProfileCrisp Profile = "crisp"
	// ProfileRaw sends the screen at its own size as PNG, for exact pixels.
	ProfileRaw Profile = "raw"
)

// Spec is what a profile (or an old-style request with no profile) asks of an
// encoder. A zero MaxWidth or MaxHeight means "no limit".
type Spec struct {
	Name      Profile
	MaxWidth  int
	MaxHeight int
	Quality   int
	Format    string
	MaxBytes  int
}

// MaxBytes is the hard ceiling of one screen answer, matching the core's
// MaxScreenBytes: a client that predates profiles still validates it.
const MaxBytes = 4 << 20

// MaxPixels refuses a picture larger than this before decoding it.
const MaxPixels = 40 << 20

// Resolve turns a profile name into its spec. An empty name is not a profile:
// the caller keeps the old defaults then.
func Resolve(name string) (Spec, error) {
	switch Profile(strings.ToLower(strings.TrimSpace(name))) {
	case ProfileTiny:
		return Spec{Name: ProfileTiny, MaxWidth: 720, Quality: 60, Format: "jpeg", MaxBytes: 256 << 10}, nil
	case ProfileBalanced:
		return Spec{Name: ProfileBalanced, MaxWidth: 1280, Quality: 75, Format: "jpeg", MaxBytes: 1 << 20}, nil
	case ProfileCrisp:
		return Spec{Name: ProfileCrisp, MaxWidth: 1920, Quality: 90, Format: "jpeg", MaxBytes: 3 << 20}, nil
	case ProfileRaw:
		return Spec{Name: ProfileRaw, Quality: 0, Format: "png", MaxBytes: MaxBytes}, nil
	}
	return Spec{}, fmt.Errorf("unknown screen profile %q (want tiny, balanced, crisp or raw)", name)
}

// Profiles lists the profile names in the order a client should try them.
func Profiles() []Profile {
	return []Profile{ProfileTiny, ProfileBalanced, ProfileCrisp, ProfileRaw}
}

// Legacy is the spec of a request with no profile: the behaviour before
// profiles existed, kept exactly so an old client sees what it always saw.
func Legacy() Spec {
	return Spec{MaxWidth: 1600, MaxHeight: 1200, Quality: 80, Format: "jpeg", MaxBytes: MaxBytes}
}
