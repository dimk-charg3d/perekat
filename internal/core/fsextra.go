package core

import (
	"errors"
	"os"
	"path/filepath"
)

// UIState is what the window remembers between runs: bookmarks, recent
// files, the chosen view. The daemon keeps it and does not look inside.
func (c *Core) UIState() []byte {
	data, err := os.ReadFile(filepath.Join(c.dir, "ui.json"))
	if err != nil || len(data) == 0 {
		return []byte("{}")
	}
	return data
}

// SaveUIState replaces what the window remembers.
func (c *Core) SaveUIState(data []byte) error {
	if len(data) > 256*1024 {
		return errors.New("too much to remember")
	}
	return os.WriteFile(filepath.Join(c.dir, "ui.json"), data, 0o600)
}
