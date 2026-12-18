// The desktop bindings the rest of the page uses: the remote pad and the
// upload form. Both go through the daemon's local API like the web interface
// does, never through a second implementation.

package main

import (
	"fmt"
	"path"
	"strings"

	"github.com/charg3d/perekat/internal/core"
	"github.com/charg3d/perekat/internal/input"
)

// Input replays a batch of pointer, wheel, key and text events on a device:
// what the pad sends while it is used as a touchpad.
func (a *App) Input(id string, events []input.Event) error {
	if len(events) == 0 {
		return nil
	}
	return a.client.SendInput(id, events)
}

// UploadFile is one file of an upload form: its name and its bytes, which
// travel as base64 in the binding's JSON.
type UploadFile struct {
	Name string `json:"name"`
	Data []byte `json:"data"`
}

// uploadPath is where one uploaded file goes: the folder plus the base name,
// never a path that climbs out of it.
func uploadPath(dir, name string) (string, error) {
	base := path.Base(strings.TrimSpace(name))
	if base == "" || base == "." || base == ".." || base == "/" {
		return "", fmt.Errorf("upload: bad file name %q", name)
	}
	return path.Join(dir, base), nil
}

// FSUploadForm puts files into a folder of a device. The web API receives a
// multipart FormData, which a Wails binding cannot carry: the page sends the
// name and the bytes of each file instead, and each goes through the same file
// service, created first and then written. It returns how many were put
// there.
func (a *App) FSUploadForm(id, dir string, files []UploadFile) (int, error) {
	sent := 0
	for _, f := range files {
		target, err := uploadPath(dir, f.Name)
		if err != nil {
			return sent, err
		}
		made, err := a.client.FS(id, core.FSRequest{Op: "create", Path: target, Unique: true})
		if err != nil {
			return sent, err
		}
		if _, err := a.client.FS(id, core.FSRequest{Op: "write", Path: made.Path, Data: f.Data}); err != nil {
			return sent, err
		}
		sent++
	}
	return sent, nil
}
