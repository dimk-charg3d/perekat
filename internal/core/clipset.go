package core

import (
	"errors"
	"time"

	"github.com/charg3d/perekat/internal/clipboard"
)

// SetClip puts text into the local clipboard and its history.
//
// Unlike UseClip it does not send the text to anyone: it is what an agent (or
// the local API) uses to leave something on the clipboard of this device.
func (c *Core) SetClip(text string) error {
	if text == "" {
		return errors.New("empty text")
	}
	if len(text) > maxClipboard {
		return errors.New("text is too long for the clipboard")
	}
	c.clipMu.Lock()
	if text != c.clip {
		c.clip, c.clipTime = text, time.Now().UnixMilli()
	}
	c.clipMu.Unlock()
	if err := clipboard.Set(text); err != nil {
		return err
	}
	c.rememberClip(text, c.links.Self.DeviceName)
	return nil
}
