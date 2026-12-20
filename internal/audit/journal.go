package audit

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultMaxBytes is when the active file rotates by size. Rotation by
	// month happens regardless.
	DefaultMaxBytes int64 = 8 << 20
	// maxLine bounds one JSONL line, as the reader always did.
	maxLine = 4 << 20
	// suffix is the active file's extension. Archives insert "-YYYYMM" before
	// it, with "-N" for a second rotation in the same month.
	suffix = ".jsonl"
)

// Options configures a Journal.
type Options struct {
	// MaxBytes rotates the active file once it reaches this size. Zero uses
	// DefaultMaxBytes; a negative value never rotates by size.
	MaxBytes int64
	// Sync fsyncs every appended line. Off by default: the journal survives a
	// process crash either way, and rotation and Close always sync.
	Sync bool
	// Now is the clock, for tests; nil means time.Now.
	Now func() time.Time
}

// Journal is an append-only, rotating JSONL audit log with a hash chain. It is
// safe for concurrent use by goroutines of one process.
type Journal struct {
	mu     sync.Mutex
	opts   Options
	path   string
	dir    string
	base   string
	f      *os.File
	size   int64
	seq    uint64
	hash   string
	month  string
	closed bool
}

// Open opens or creates the journal at path and continues its hash chain. The
// parent directory is created 0700 and the file 0600.
func Open(path string, opts Options) (*Journal, error) {
	j, err := newJournal(path, opts)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(j.dir, 0o700); err != nil {
		return nil, err
	}
	j.seq, j.hash = j.resume()
	if e, ok := lastEntry(j.path); ok {
		j.month = monthOf(e.Time)
	} else if h, err := readHead(j.headPath()); err == nil && !h.At.IsZero() {
		j.month = monthOf(h.At)
	} else {
		j.month = monthOf(j.opts.Now())
	}
	if err := j.openLocked(); err != nil {
		return nil, err
	}
	if err := j.f.Chmod(0o600); err != nil {
		j.f.Close()
		return nil, err
	}
	info, err := j.f.Stat()
	if err != nil {
		j.f.Close()
		return nil, err
	}
	j.size = info.Size()
	return j, nil
}

// OpenReader opens the journal read-only for Query and Verify: it never
// creates the active file or its directory, and Append fails.
func OpenReader(path string, opts Options) (*Journal, error) {
	return newJournal(path, opts)
}

func newJournal(path string, opts Options) (*Journal, error) {
	if path == "" {
		return nil, errors.New("audit: empty path")
	}
	if opts.MaxBytes == 0 {
		opts.MaxBytes = DefaultMaxBytes
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	j := &Journal{
		opts: opts,
		path: path,
		dir:  filepath.Dir(path),
		base: strings.TrimSuffix(filepath.Base(path), suffix),
	}
	if j.base == "" {
		return nil, fmt.Errorf("audit: bad path %q", path)
	}
	return j, nil
}

// Path returns the active file's location.
func (j *Journal) Path() string { return j.path }

func (j *Journal) headPath() string { return filepath.Join(j.dir, j.base+".head.json") }

// openLocked opens the active file for appending.
func (j *Journal) openLocked() error {
	f, err := os.OpenFile(j.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	j.f = f
	j.closed = false
	return nil
}

// resume finds the last hash and sequence in the journal so the chain goes on
// across restarts and rotations. The active file is checked first, then the
// checkpoint, then the archives newest-first.
func (j *Journal) resume() (uint64, string) {
	files := []string{j.path}
	archives, _ := j.archiveFiles()
	for i := len(archives) - 1; i >= 0; i-- {
		files = append(files, archives[i])
	}
	for _, path := range files {
		if e, ok := lastEntry(path); ok && e.Hash != "" {
			return e.Seq, e.Hash
		}
	}
	if h, err := readHead(j.headPath()); err == nil && h.Hash != "" {
		return h.Seq, h.Hash
	}
	return 0, ""
}

// lastEntry reads a file and returns its last valid entry.
func lastEntry(path string) (Entry, bool) {
	f, err := os.Open(path)
	if err != nil {
		return Entry{}, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), maxLine)
	var last Entry
	var ok bool
	for sc.Scan() {
		line := sc.Bytes()
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}
		var e Entry
		if err := json.Unmarshal(line, &e); err != nil {
			continue
		}
		last, ok = e, true
	}
	return last, ok
}

// Append writes one entry, rotating first when the month changed or the file
// is full. Entries are never rewritten or removed.
func (j *Journal) Append(e Entry) error {
	if e.Time.IsZero() {
		e.Time = j.opts.Now()
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed || j.f == nil {
		return errors.New("audit: closed")
	}
	if j.shouldRotate(e.Time) {
		if err := j.rotate(e.Time); err != nil {
			return err
		}
	}
	e.Seq = j.seq + 1
	e.Prev = j.hash
	e.Hash = chainHash(e)
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	n, err := j.f.Write(line)
	if err != nil {
		return err
	}
	j.size += int64(n)
	j.seq = e.Seq
	j.hash = e.Hash
	if j.opts.Sync {
		return j.f.Sync()
	}
	return nil
}

// shouldRotate reports whether the entry at t starts a new segment.
func (j *Journal) shouldRotate(t time.Time) bool {
	if j.size == 0 {
		return false
	}
	if j.opts.MaxBytes > 0 && j.size >= j.opts.MaxBytes {
		return true
	}
	return monthOf(t) > j.month
}

// rotate closes the active file into an archive and opens a fresh one. The
// chain continues: the next entry keeps Prev from the closed segment.
func (j *Journal) rotate(next time.Time) error {
	if err := j.f.Sync(); err != nil {
		return err
	}
	if err := j.f.Close(); err != nil {
		return err
	}
	j.f = nil
	archive, err := j.nextArchiveName(j.month)
	if err != nil {
		return err
	}
	if err := os.Rename(j.path, archive); err != nil {
		// Keep writing to the old file rather than lose entries.
		if reopenErr := j.openLocked(); reopenErr != nil {
			return fmt.Errorf("audit: rotate: %w (reopen: %v)", err, reopenErr)
		}
		return fmt.Errorf("audit: rotate: %w", err)
	}
	if err := j.writeHeadLocked(j.seq, j.hash, j.opts.Now()); err != nil {
		// The archive is safe; a missing checkpoint only weakens tamper
		// detection, so it must not stop the journal.
		_ = err
	}
	if err := j.openLocked(); err != nil {
		return err
	}
	j.size = 0
	j.month = monthOf(next)
	return nil
}

// nextArchiveName picks the first free name for a segment of month, such as
// agent_audit-202612.jsonl or agent_audit-202612-2.jsonl.
func (j *Journal) nextArchiveName(month string) (string, error) {
	if month == "" {
		month = monthOf(j.opts.Now())
	}
	stem := filepath.Join(j.dir, j.base+"-"+month)
	name := stem + suffix
	for i := 2; ; i++ {
		if _, err := os.Lstat(name); errors.Is(err, os.ErrNotExist) {
			return name, nil
		} else if err != nil {
			return "", err
		}
		name = fmt.Sprintf("%s-%d%s", stem, i, suffix)
	}
}

// archiveFiles lists rotated segments in chronological order.
func (j *Journal) archiveFiles() ([]string, error) {
	entries, err := os.ReadDir(j.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	type seg struct {
		path  string
		month string
		index int
	}
	var segs []seg
	for _, de := range entries {
		if de.IsDir() {
			continue
		}
		month, index, ok := j.parseArchive(de.Name())
		if !ok {
			continue
		}
		segs = append(segs, seg{path: filepath.Join(j.dir, de.Name()), month: month, index: index})
	}
	sort.Slice(segs, func(a, b int) bool {
		if segs[a].month != segs[b].month {
			return segs[a].month < segs[b].month
		}
		return segs[a].index < segs[b].index
	})
	out := make([]string, len(segs))
	for i, s := range segs {
		out[i] = s.path
	}
	return out, nil
}

// parseArchive reads "base-YYYYMM.jsonl" and "base-YYYYMM-N.jsonl".
func (j *Journal) parseArchive(name string) (string, int, bool) {
	rest, ok := strings.CutPrefix(name, j.base+"-")
	if !ok {
		return "", 0, false
	}
	rest, ok = strings.CutSuffix(rest, suffix)
	if !ok {
		return "", 0, false
	}
	parts := strings.Split(rest, "-")
	if len(parts) == 0 || len(parts) > 2 || len(parts[0]) != 6 {
		return "", 0, false
	}
	if _, err := strconv.Atoi(parts[0]); err != nil {
		return "", 0, false
	}
	index := 1
	if len(parts) == 2 {
		n, err := strconv.Atoi(parts[1])
		if err != nil || n < 2 {
			return "", 0, false
		}
		index = n
	}
	return parts[0], index, true
}

// filesLocked lists every segment, oldest first, ending with the active file.
func (j *Journal) filesLocked() ([]string, error) {
	archives, err := j.archiveFiles()
	if err != nil {
		return nil, err
	}
	out := archives
	if _, err := os.Stat(j.path); err == nil {
		out = append(out, j.path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return out, nil
}

// Read returns up to limit entries after skipping offset matched entries. A
// limit of zero or less reads everything from offset. It spans rotated
// segments, oldest first.
func (j *Journal) Read(offset, limit int) ([]Entry, error) {
	return j.Query(Query{Offset: offset, Limit: limit})
}

// Query returns the entries matching q, oldest first.
func (j *Journal) Query(q Query) ([]Entry, error) {
	if q.Offset < 0 {
		q.Offset = 0
	}
	q = q.prepare()
	j.mu.Lock()
	defer j.mu.Unlock()
	files, err := j.filesLocked()
	if err != nil {
		return nil, err
	}
	out := []Entry{}
	matched := 0
	for _, path := range files {
		f, err := os.Open(path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return out, err
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64<<10), maxLine)
		for sc.Scan() {
			line := sc.Bytes()
			if len(bytes.TrimSpace(line)) == 0 {
				continue
			}
			var e Entry
			if err := json.Unmarshal(line, &e); err != nil {
				// A torn last line after a crash is not a reason to lose the
				// readable ones before it.
				continue
			}
			if !q.Match(e) {
				continue
			}
			if matched < q.Offset {
				matched++
				continue
			}
			if q.Limit > 0 && len(out) >= q.Limit {
				f.Close()
				return out, nil
			}
			out = append(out, e)
			matched++
		}
		err = sc.Err()
		f.Close()
		if err != nil {
			return out, fmt.Errorf("audit: read %s: %w", filepath.Base(path), err)
		}
	}
	return out, nil
}

// Close syncs, writes the checkpoint and closes the active file.
func (j *Journal) Close() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.f == nil {
		j.closed = true
		return nil
	}
	syncErr := j.f.Sync()
	if j.seq > 0 {
		_ = j.writeHeadLocked(j.seq, j.hash, j.opts.Now())
	}
	err := j.f.Close()
	j.f = nil
	j.closed = true
	if syncErr != nil {
		return syncErr
	}
	return err
}

// writeHeadLocked replaces the checkpoint atomically.
func (j *Journal) writeHeadLocked(seq uint64, hash string, at time.Time) error {
	h := Head{Seq: seq, Hash: hash, At: at, File: filepath.Base(j.path)}
	data, err := json.Marshal(h)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(j.dir, ".audit-head-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return replaceFile(tmp.Name(), j.headPath())
}

// Head is the checkpoint: the last chained entry known at rotation or close.
type Head struct {
	Seq  uint64    `json:"seq"`
	Hash string    `json:"hash"`
	At   time.Time `json:"at"`
	File string    `json:"file,omitempty"`
}

func readHead(path string) (Head, error) {
	var h Head
	data, err := os.ReadFile(path)
	if err != nil {
		return h, err
	}
	err = json.Unmarshal(data, &h)
	return h, err
}

func monthOf(t time.Time) string { return t.Format("200601") }
