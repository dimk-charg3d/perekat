package vfs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ErrDenied is returned when the policy does not allow a path.
var ErrDenied = errors.New("file access is switched off on that device")

// ErrProtected is returned when a change would touch a folder the daemon
// relies on.
var ErrProtected = errors.New("this folder cannot be changed")

// ErrNotRegular is returned for a path that is not an ordinary file, such as
// a named pipe, a socket or a device.
var ErrNotRegular = errors.New("not a regular file")

const (
	// DefaultMaxEntries keeps the listing of a huge folder to a sane size.
	DefaultMaxEntries = 5000
	// DefaultChunk is the most file content one operation carries.
	DefaultChunk = 512 * 1024
)

// Service performs file operations under one policy.
//
// Allow decides whether a resolved path may be touched at all; a nil Allow
// permits every path. Protected decides whether a path must not be changed;
// a nil Protected protects nothing. Both receive the resolved path, never the
// raw one, so a symlink cannot be judged by its name and used by its target.
type Service struct {
	Allow     func(path string) bool
	Protected func(path string) bool

	// MaxEntries limits one listing; zero means DefaultMaxEntries.
	MaxEntries int
	// Chunk limits one read; zero means DefaultChunk.
	Chunk int
	// Skip, if set, prunes a folder from searches and size counts, such as a
	// mount point that would lead to another machine.
	Skip func(path string) bool
	// Log, if set, records destructive operations.
	Log *slog.Logger
}

// Resolve resolves path and applies the policy.
func (s *Service) Resolve(path string) (string, error) {
	resolved, err := Resolve(path)
	if err != nil {
		return "", err
	}
	if s.Allow != nil && !s.Allow(resolved) {
		return "", ErrDenied
	}
	return resolved, nil
}

// MayChange reports whether path may be changed, applying the protected
// policy. Callers that perform the change outside the service use it.
func (s *Service) MayChange(path string) error {
	if s.Protected != nil && s.Protected(path) {
		return ErrProtected
	}
	return nil
}

func (s *Service) maxEntries() int {
	if s.MaxEntries > 0 {
		return s.MaxEntries
	}
	return DefaultMaxEntries
}

func (s *Service) chunk() int {
	if s.Chunk > 0 {
		return s.Chunk
	}
	return DefaultChunk
}

// List describes a folder.
func (s *Service) List(ctx context.Context, path string) (Result, error) {
	path, err := s.Resolve(path)
	if err != nil {
		return Result{}, err
	}
	return s.list(ctx, path)
}

// list describes a folder that is already resolved and allowed.
func (s *Service) list(ctx context.Context, path string) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	dir, err := os.ReadDir(path)
	if err != nil {
		return Result{}, Plain(err)
	}

	res := Result{Path: path, Parent: filepath.Dir(path)}
	// A listing is usually served whole, so size the slice for it once
	// instead of growing it entry by entry.
	res.Entries = make([]Entry, 0, min(len(dir), s.maxEntries()))
	if res.Parent == path {
		// The top of a drive leads to the list of drives; the top of the
		// only tree leads nowhere.
		res.Parent = ""
		if len(roots()) > 0 {
			res.Parent = Drives
		}
	}
	for _, e := range dir {
		if len(res.Entries) == s.maxEntries() {
			res.Truncated = true
			break
		}
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		full := filepath.Join(path, e.Name())
		// Stat follows links, so a link to a folder opens like a folder.
		info, err := os.Stat(full)
		if err != nil {
			if info, err = e.Info(); err != nil {
				continue
			}
		}
		res.Entries = append(res.Entries, *entryOf(full, info))
	}
	sort.SliceStable(res.Entries, func(i, j int) bool {
		a, b := res.Entries[i], res.Entries[j]
		if a.Dir != b.Dir {
			return a.Dir
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
	return res, nil
}

// Drives is the path that stands for the list of drives on Windows.
const Drives = "/"

// ListAny lists a path that the caller has already decided is open: the
// home folder for an empty path and the drive roots for "/" are entry points
// that exist before there is a real path to resolve.
func (s *Service) ListAny(ctx context.Context, path string) (Result, error) {
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return Result{}, err
		}
		path = home
	}
	if rs := roots(); path == Drives && len(rs) > 0 {
		res := Result{Path: Drives}
		for _, root := range rs {
			res.Entries = append(res.Entries, Entry{Name: root, Path: root, Dir: true})
		}
		return res, nil
	}
	path = filepath.Clean(path)
	if !filepath.IsAbs(path) {
		return Result{}, ErrNotFullPath
	}
	return s.list(ctx, path)
}

// Places lists the folders people look for first, as far as they exist.
func Places() []Entry {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	out := []Entry{{Name: filepath.Base(home), Path: home, Dir: true, Kind: "home"}}
	known := []struct{ kind, names string }{
		{"desktop", "Desktop,Рабочий стол"},
		{"documents", "Documents,Документы"},
		{"downloads", "Downloads,Download,Загрузки"},
		{"pictures", "Pictures,Изображения"},
		{"camera", "DCIM"},
		{"music", "Music,Музыка"},
		{"videos", "Videos,Movies,Видео"},
	}
	for _, k := range known {
		for _, name := range strings.Split(k.names, ",") {
			path := filepath.Join(home, name)
			if info, err := os.Stat(path); err == nil && info.IsDir() {
				out = append(out, Entry{Name: name, Path: path, Dir: true, Kind: k.kind})
				break
			}
		}
	}
	if rs := roots(); len(rs) > 0 {
		for _, root := range rs {
			out = append(out, Entry{Name: root, Path: root, Dir: true, Kind: "root"})
		}
	} else if filepath.Separator == '/' {
		out = append(out, Entry{Name: "/", Path: "/", Dir: true, Kind: "root"})
	}
	return out
}

// Stat describes one file or folder.
func (s *Service) Stat(ctx context.Context, path string) (*Entry, error) {
	path, err := s.Resolve(path)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		if info, err = os.Lstat(path); err != nil {
			return nil, Plain(err)
		}
	}
	return entryOf(path, info), nil
}

// Read returns at most length bytes of a file from offset. A length of zero
// or more than one chunk means one chunk.
func (s *Service) Read(ctx context.Context, path string, offset int64, length int) ([]byte, error) {
	path, err := s.Resolve(path)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if length <= 0 || length > s.chunk() {
		length = s.chunk()
	}
	buf := make([]byte, length)
	n, err := s.readAt(ctx, path, offset, buf)
	if err != nil {
		return nil, err
	}
	return buf[:n], nil
}

// ReadInto reads at most len(dst) bytes (and at most one chunk) of a file from
// offset into dst. It is Read for a caller that already owns a buffer, such as
// a pooled one, so the content does not allocate.
func (s *Service) ReadInto(ctx context.Context, path string, offset int64, dst []byte) (int, error) {
	path, err := s.Resolve(path)
	if err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if len(dst) > s.chunk() {
		dst = dst[:s.chunk()]
	}
	return s.readAt(ctx, path, offset, dst)
}

// readAt reads into dst from a path that is already resolved and allowed.
func (s *Service) readAt(ctx context.Context, path string, offset int64, dst []byte) (int, error) {
	if len(dst) == 0 {
		return 0, nil
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	f, err := OpenRegular(path, os.O_RDONLY, 0)
	if err != nil {
		return 0, Plain(err)
	}
	defer f.Close()
	n, err := f.ReadAt(dst, offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return n, Plain(err)
	}
	return n, nil
}

// Write puts data into an existing file at offset.
func (s *Service) Write(ctx context.Context, path string, data []byte, offset int64) error {
	path, err := s.Resolve(path)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	f, err := OpenRegular(path, os.O_WRONLY, 0)
	if err != nil {
		return Plain(err)
	}
	_, err = f.WriteAt(data, offset)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return Plain(err)
}

// Truncate cuts an existing file to size.
func (s *Service) Truncate(ctx context.Context, path string, size int64) error {
	path, err := s.Resolve(path)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	f, err := OpenRegular(path, os.O_WRONLY, 0)
	if err != nil {
		return Plain(err)
	}
	err = f.Truncate(size)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return Plain(err)
}

// Mkdir makes a folder and returns its path. With unique it picks a free
// name instead of failing.
func (s *Service) Mkdir(ctx context.Context, path string, unique bool) (string, error) {
	path, err := s.Resolve(path)
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if unique {
		path = UniquePath(path)
	}
	return path, Plain(os.Mkdir(path, 0o755))
}

// Create makes a new empty file and returns its path. With unique it picks a
// free name and never replaces what is there.
func (s *Service) Create(ctx context.Context, path string, unique bool) (string, error) {
	path, err := s.Resolve(path)
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	flags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	if unique {
		path = UniquePath(path)
		flags |= os.O_EXCL
	}
	f, err := OpenRegular(path, flags, 0o644)
	if err == nil {
		err = f.Close()
	}
	return path, Plain(err)
}

// Copy copies a file or a folder into a folder and returns the new path.
func (s *Service) Copy(ctx context.Context, from, toDir string) (string, error) {
	from, err := s.Resolve(from)
	if err != nil {
		return "", err
	}
	to, err := s.Resolve(toDir)
	if err != nil {
		return "", errors.New("not a folder that can be copied to")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	dst := UniquePath(filepath.Join(to, filepath.Base(from)))
	if Within(dst, from) {
		return "", errors.New("a folder cannot be copied into itself")
	}
	if err := copyTree(ctx, from, dst); err != nil {
		os.RemoveAll(dst)
		return "", Plain(err)
	}
	return dst, nil
}

// Move moves a file or a folder into a folder and returns the new path.
func (s *Service) Move(ctx context.Context, from, toDir string) (string, error) {
	from, err := s.Resolve(from)
	if err != nil {
		return "", err
	}
	if err := s.MayChange(from); err != nil {
		return "", err
	}
	to, err := s.Resolve(toDir)
	if err != nil {
		return "", errors.New("not a folder that can be moved to")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	dst := filepath.Join(to, filepath.Base(from))
	if Within(dst, from) {
		return "", errors.New("a folder cannot be moved into itself")
	}
	return dst, moveTo(ctx, from, dst)
}

// Rename gives a file or folder a new plain name in the same folder.
func (s *Service) Rename(ctx context.Context, path, name string) error {
	path, err := s.Resolve(path)
	if err != nil {
		return err
	}
	if err := s.MayChange(path); err != nil {
		return err
	}
	if name == "" || name != filepath.Base(name) || strings.ContainsAny(name, `/\`) {
		return errors.New("not a valid name")
	}
	return moveTo(ctx, path, filepath.Join(filepath.Dir(path), name))
}

// Replace renames over an existing file in one step, the way a program saving
// a file does.
func (s *Service) Replace(ctx context.Context, from, to string) error {
	from, err := s.Resolve(from)
	if err != nil {
		return err
	}
	to, err = s.Resolve(to)
	if err != nil {
		return errors.New("not a place that can be written to")
	}
	if err := s.MayChange(from); err != nil {
		return err
	}
	if err := s.MayChange(to); err != nil {
		return errors.New("not a place that can be written to")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return Plain(os.Rename(from, to))
}

// Remove deletes one file or an empty folder.
func (s *Service) Remove(ctx context.Context, path string) error {
	path, err := s.Resolve(path)
	if err != nil {
		return err
	}
	if err := s.MayChange(path); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return Plain(os.Remove(path))
}

// Purge deletes a whole tree.
func (s *Service) Purge(ctx context.Context, path string) error {
	path, err := s.Resolve(path)
	if err != nil {
		return err
	}
	if err := s.MayChange(path); err != nil {
		return err
	}
	if err := purgeTarget(path); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return Plain(os.RemoveAll(path))
}

// purgeTarget refuses a whole-tree delete that would take a file system root
// or a mount point with it. os.RemoveAll on a mount point empties the mounted
// file system before failing to remove the folder itself, so the policy alone
// is not enough: even a Service that protects nothing must never do this.
func purgeTarget(path string) error {
	path = filepath.Clean(path)
	if path == filepath.Dir(path) || isMountPoint(path) {
		return ErrProtected
	}
	return nil
}

// entryOf describes one file.
func entryOf(path string, info os.FileInfo) *Entry {
	entry := &Entry{Name: filepath.Base(path), Path: path, Dir: info.IsDir(), Modified: info.ModTime().Unix()}
	if !entry.Dir {
		entry.Size = info.Size()
	}
	return entry
}

// UniquePath returns path, or path with a number added when it is taken.
func UniquePath(path string) string {
	ext := filepath.Ext(path)
	base := strings.TrimSuffix(path, ext)
	candidate := path
	for i := 1; i < 1000; i++ {
		if _, err := os.Lstat(candidate); err != nil {
			break
		}
		candidate = fmt.Sprintf("%s (%d)%s", base, i, ext)
	}
	return candidate
}

// moveTo renames without ever replacing something that is already there.
func moveTo(ctx context.Context, from, to string) error {
	if from == to {
		return nil
	}
	if _, err := os.Lstat(to); err == nil {
		return errors.New("something with this name is already there")
	}
	err := os.Rename(from, to)
	if err == nil {
		return nil
	}
	// Another disk: rename cannot cross over, so copy and drop the original.
	if cerr := copyTree(ctx, from, to); cerr != nil {
		os.RemoveAll(to)
		return Plain(err)
	}
	return Plain(os.RemoveAll(from))
}

// copyTree copies a file, or a folder with everything in it.
func copyTree(ctx context.Context, from, to string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := os.Lstat(from)
	if err != nil {
		return err
	}
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		target, err := os.Readlink(from)
		if err != nil {
			return err
		}
		return os.Symlink(target, to)
	case info.IsDir():
		if err := os.Mkdir(to, 0o755); err != nil {
			return err
		}
		entries, err := os.ReadDir(from)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := copyTree(ctx, filepath.Join(from, e.Name()), filepath.Join(to, e.Name())); err != nil {
				return err
			}
		}
		return nil
	case !info.Mode().IsRegular():
		return nil
	}
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	_, err = copyBuffered(dst, src)
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		os.Chtimes(to, info.ModTime(), info.ModTime())
	}
	return err
}

// Plain strips the operation and the path from a file error, leaving the
// reason, which is what the person at the other device needs.
func Plain(err error) error {
	var pathErr *os.PathError
	var linkErr *os.LinkError
	switch {
	case errors.As(err, &pathErr):
		return pathErr.Err
	case errors.As(err, &linkErr):
		return linkErr.Err
	}
	return err
}
