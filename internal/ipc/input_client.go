package ipc

import (
	"net/http"
	"net/url"

	"github.com/charg3d/perekat/internal/input"
)

// SendInput replays input events on a device: the pad's pointer, wheel, keys
// and text. It is the client side of the /input route.
func (c *Client) SendInput(device string, events []input.Event) error {
	return c.callBody(http.MethodPost, "/input?device="+url.QueryEscape(device), events, nil)
}
