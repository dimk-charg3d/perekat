package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/charg3d/perekat/internal/desktop"
	"github.com/charg3d/perekat/internal/link"
	"github.com/charg3d/perekat/internal/protocol"
	"github.com/charg3d/perekat/internal/vfs"
)

// File browsing: a paired perekat device may list, read and change files
// here. The whole file system the user can reach is open to it, unless file
// access is switched off in the settings; network folders stay open always.
// Every path goes through internal/vfs, which is the only place that decides
// what may be touched.

const (
	fsTimeout = 20 * time.Second
	// fsLongTimeout is for operations that work through whole folders.
	fsLongTimeout = 30 * time.Minute
	// fsDrives is the path that stands for the list of drives on Windows.
	fsDrives = vfs.Drives
	// fsChunk is the most file content one packet carries.
	fsChunk = vfs.DefaultChunk

	// SelfDevice names this device where a device is expected, so the same
	// calls work on local files.
	SelfDevice = "self"
)

// FSEntry is one file or folder in a listing.
type FSEntry = vfs.Entry

// FSRequest asks a device to do something with its files.
type FSRequest struct {
	ID string `json:"id"`
	// Op is one of: list, stat, places, mkdir, create, read, write, truncate,
	// send and recv (a whole file over a side connection),
	// rename, move, copy, replace (rename over), extract, archive, convert, preview.dir, search, props, zip, unzip, delete (to the trash), remove (one file or empty
	// folder, for good), purge (a whole tree, for good), thumb,
	// share.create, share.remove.
	Op   string `json:"op"`
	Path string `json:"path"`
	// To is the new name for rename, the destination folder for move and
	// copy, and the name of a new network folder.
	To     string `json:"to,omitempty"`
	Offset int64  `json:"offset,omitempty"`
	// Length is how many bytes to read, or the size of a thumbnail in pixels.
	Length int    `json:"length,omitempty"`
	Size   int64  `json:"size,omitempty"`
	Data   []byte `json:"data,omitempty"`
	// Port names the side connection that carries a whole file, for recv.
	Port int `json:"port,omitempty"`
	// Paths names several files at once, for packing.
	Paths []string `json:"paths,omitempty"`
	// Unique makes mkdir and create pick a free name instead of failing or
	// replacing what is there.
	Unique bool `json:"unique,omitempty"`
}

// FSResult is the answer to an FSRequest.
type FSResult struct {
	ID    string `json:"id"`
	Error string `json:"error,omitempty"`
	// Path is the folder that was listed, or the file or folder that was
	// made, and Parent the folder above a listed one, empty at the top.
	Path      string    `json:"path,omitempty"`
	Parent    string    `json:"parent,omitempty"`
	Entries   []FSEntry `json:"entries"`
	Truncated bool      `json:"truncated,omitempty"`
	Entry     *FSEntry  `json:"entry,omitempty"`
	Data      []byte    `json:"data,omitempty"`
	Shares    []Share   `json:"shares,omitempty"`
	// Port and Size describe the side connection a file is offered on.
	Port int   `json:"port,omitempty"`
	Size int64 `json:"size,omitempty"`
	// Count is how many files a folder holds; Free and Total describe the
	// disk it is on.
	Count int64 `json:"count,omitempty"`
	Free  int64 `json:"free,omitempty"`
	Total int64 `json:"total,omitempty"`
}

// FS performs a file operation on a device, or on this one when query is
// SelfDevice, and waits for the answer.
func (c *Core) FS(query string, req FSRequest) (FSResult, error) {
	if query == SelfDevice {
		res, err := c.serveFS(context.Background(), nil, req, true)
		if res.Entries == nil {
			res.Entries = []FSEntry{}
		}
		return res, err
	}
	l, err := c.pairedLink(query)
	if err != nil {
		return FSResult{}, err
	}
	if !accepts(l.Peer, protocol.TypeFSRequest) {
		return FSResult{}, errors.New("device does not support file browsing (it is not running perekat)")
	}
	var raw [8]byte
	rand.Read(raw[:])
	req.ID = hex.EncodeToString(raw[:])

	answer := make(chan FSResult, 1)
	c.fsMu.Lock()
	if c.fsPending == nil {
		c.fsPending = map[string]chan FSResult{}
	}
	c.fsPending[req.ID] = answer
	c.fsMu.Unlock()
	defer func() {
		c.fsMu.Lock()
		delete(c.fsPending, req.ID)
		c.fsMu.Unlock()
	}()

	if err := send(l, protocol.TypeFSRequest, req); err != nil {
		return FSResult{}, err
	}
	timeout := fsTimeout
	switch req.Op {
	case "copy", "move", "delete", "purge", "zip", "unzip", "recv":
		timeout = fsLongTimeout
	case "convert":
		timeout = 2 * time.Minute
	}
	select {
	case res := <-answer:
		if res.Error != "" {
			return FSResult{}, errors.New(res.Error)
		}
		return res, nil
	case <-l.Done():
		return FSResult{}, errors.New("device is not connected")
	case <-time.After(timeout):
		return FSResult{}, errors.New("the device did not answer")
	}
}

func (c *Core) handleFSResponse(p protocol.Packet) {
	var res FSResult
	if err := json.Unmarshal(p.Body, &res); err != nil {
		return
	}
	c.fsMu.Lock()
	answer := c.fsPending[res.ID]
	c.fsMu.Unlock()
	if answer != nil {
		select {
		case answer <- res:
		default:
		}
	}
}

func (c *Core) handleFSRequest(l *link.Link, p protocol.Packet) {
	var req FSRequest
	if err := json.Unmarshal(p.Body, &req); err != nil {
		return
	}
	// Listing a slow disk must not hold up the other packets of this link.
	go func() {
		// A request of a device that goes away is of no use to anybody:
		// long work on a tree stops when the link closes.
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			select {
			case <-l.Done():
				cancel()
			case <-ctx.Done():
			}
		}()
		res, err := c.serveFS(ctx, l, req, false)
		res.ID = req.ID
		if err != nil {
			res = FSResult{ID: req.ID, Error: err.Error()}
		}
		if res.Entries == nil {
			res.Entries = []FSEntry{}
		}
		send(l, protocol.TypeFSResponse, res)
	}()
}

// serveFS carries out a request. trusted marks the requests of this device's
// own user, which no setting restricts.
func (c *Core) serveFS(ctx context.Context, l *link.Link, req FSRequest, trusted bool) (FSResult, error) {
	from := ""
	if l != nil {
		from = l.Peer.DeviceName
	}
	// File access can be switched off for everybody or for one device.
	open := trusted || (c.fileAccess() && (l == nil || !c.peerSync(l.Peer.DeviceID).FileAccessOff))
	svc := &vfs.Service{
		Allow: func(path string) bool {
			return open || c.inShare(path) || vfs.Contained(path, previewDir())
		},
		Protected: c.protected,
		Skip:      func(path string) bool { return path == NetDir() },
		Log:       c.log,
	}
	denied := vfs.ErrDenied

	switch req.Op {
	case "places":
		res := FSResult{Shares: c.Shares()}
		if open {
			res.Entries = vfs.Places()
		}
		return res, nil
	case "preview.dir":
		if office() == "" {
			return FSResult{}, errors.New("no LibreOffice on this device")
		}
		return FSResult{Path: previewDir()}, os.MkdirAll(previewDir(), 0o700)
	case "share.create":
		if !open {
			return FSResult{}, denied
		}
		share, err := c.CreateShare(req.To)
		return FSResult{Path: share.Path}, err
	case "share.remove":
		if !open {
			return FSResult{}, denied
		}
		return FSResult{}, c.RemoveShare(req.Path)
	case "list":
		if req.Path == "" || req.Path == fsDrives {
			if !open {
				return FSResult{}, denied
			}
			res, err := svc.ListAny(ctx, req.Path)
			return fsResult(res), err
		}
	}

	path, err := svc.Resolve(req.Path)
	if err != nil {
		return FSResult{}, err
	}
	// resolveAllowed validates a second path of the same request (a
	// destination, a packed file) against the same policy.
	resolveAllowed := svc.Resolve

	// What only looks at files.
	switch req.Op {
	case "list":
		res, err := svc.List(ctx, req.Path)
		return fsResult(res), err
	case "stat":
		entry, err := svc.Stat(ctx, path)
		return FSResult{Entry: entry}, err
	case "read":
		data, err := svc.Read(ctx, path, req.Offset, req.Length)
		return FSResult{Data: data}, err
	case "send":
		return c.offerFile(l, path)
	case "thumb":
		data, err := c.thumbnail(path, req.Length)
		return FSResult{Data: data}, err
	case "search":
		res, err := svc.Search(ctx, path, req.To)
		return fsResult(res), err
	case "props":
		res, err := svc.Props(ctx, path)
		return fsResult(res), err
	case "zip":
		paths := make([]string, 0, len(req.Paths))
		for _, p := range req.Paths {
			resolved, err := resolveAllowed(p)
			if err != nil {
				return FSResult{}, denied
			}
			paths = append(paths, resolved)
		}
		made, err := svc.Zip(ctx, paths, path)
		return FSResult{Path: made}, err
	case "unzip":
		to, err := resolveAllowed(req.To)
		if err != nil {
			return FSResult{}, denied
		}
		made, err := svc.Unzip(ctx, path, to)
		return FSResult{Path: made}, err
	case "extract":
		data, err := extractHTML(path)
		return FSResult{Data: data}, err
	case "archive":
		entries, truncated, err := archiveEntries(path)
		return FSResult{Entries: entries, Truncated: truncated}, err
	case "convert":
		pdf, err := convertToPDF(path)
		return FSResult{Path: pdf}, err
	}

	// What makes something new.
	switch req.Op {
	case "mkdir":
		made, err := svc.Mkdir(ctx, req.Path, req.Unique)
		return FSResult{Path: made}, err
	case "create":
		made, err := svc.Create(ctx, req.Path, req.Unique)
		return FSResult{Path: made}, err
	}

	// The rest changes something that must be there.
	if _, err := os.Lstat(path); err != nil {
		return FSResult{}, vfs.Plain(err)
	}
	switch req.Op {
	case "write":
		return FSResult{}, svc.Write(ctx, path, req.Data, req.Offset)
	case "truncate":
		return FSResult{}, svc.Truncate(ctx, path, req.Size)
	case "recv":
		return FSResult{}, c.acceptFile(l, path, req.Port, req.Size)
	case "copy":
		dst, err := svc.Copy(ctx, path, req.To)
		return FSResult{Path: dst}, err
	}

	if err := svc.MayChange(path); err != nil {
		return FSResult{}, err
	}
	switch req.Op {
	case "delete":
		c.log.Info("moving to trash", "asked by", from, "path", path)
		return FSResult{}, desktop.Trash(path)
	case "remove":
		return FSResult{}, svc.Remove(ctx, path)
	case "purge":
		c.log.Info("deleting", "asked by", from, "path", path)
		return FSResult{}, svc.Purge(ctx, path)
	case "replace":
		// What a program does when it saves: the new file takes the place
		// of the old one in a single step.
		return FSResult{}, svc.Replace(ctx, path, req.To)
	case "rename":
		return FSResult{}, svc.Rename(ctx, path, req.To)
	case "move":
		dst, err := svc.Move(ctx, path, req.To)
		return FSResult{Path: dst}, err
	}
	return FSResult{}, errors.New("unknown file operation")
}

// fsResult converts an operation's answer into a packet's.
func fsResult(res vfs.Result) FSResult {
	return FSResult{
		Path: res.Path, Parent: res.Parent, Entries: res.Entries,
		Truncated: res.Truncated, Entry: res.Entry,
		Count: res.Count, Free: res.Free, Total: res.Total,
	}
}

// protected reports whether path is a folder perekat itself relies on.
// Paths are compared after resolving symlinks, so a link to a protected
// folder does not slip past.
func (c *Core) protected(path string) bool {
	if path == filepath.Dir(path) {
		return true
	}
	home, _ := os.UserHomeDir()
	for _, root := range []string{home, sharesRoot(), NetDir()} {
		if vfs.SamePath(path, root) {
			return true
		}
	}
	for _, share := range c.Shares() {
		if vfs.SamePath(path, share.Path) {
			return true
		}
	}
	return false
}
