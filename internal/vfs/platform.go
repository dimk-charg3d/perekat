package vfs

import "github.com/charg3d/perekat/internal/desktop"

// roots lists the drive roots on a system that has more than one tree.
func roots() []string {
	return desktop.Roots()
}
