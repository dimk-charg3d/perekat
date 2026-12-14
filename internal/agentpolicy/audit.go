package agentpolicy

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// AuditEntry is one line of the audit log. Field names follow the platform
// spec: who did what, on which device, with which decision and outcome.
type AuditEntry struct {
	Time     time.Time `json:"ts"`
	Client   string    `json:"client,omitempty"`
	Tool     string    `json:"tool"`
	Device   string    `json:"device,omitempty"`
	Path     string    `json:"path,omitempty"`
	Decision string    `json:"decision"`
	Outcome  string    `json:"outcome,omitempty"`
	Bytes    int64     `json:"bytes,omitempty"`
	MS       int64     `json:"ms,omitempty"`
	Error    string    `json:"error,omitempty"`
}

// Audit is an append-only JSONL log with 0600 permissions.
type Audit struct {
	mu   sync.Mutex
	path string
	f    *os.File
}

// OpenAudit opens (or creates) the audit log at path. The parent directory is
// created with 0700 and the file with 0600; an existing file keeps its mode.
func OpenAudit(path string) (*Audit, error) {
	if path == "" {
		return nil, errors.New("audit: empty path")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	// A file created by an older version or by hand must not stay readable by
	// others: the log holds tool arguments and paths.
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return nil, err
	}
	return &Audit{path: path, f: f}, nil
}

// Path returns the log's location.
func (a *Audit) Path() string { return a.path }

// Append writes one entry. Entries are never rewritten or removed.
func (a *Audit) Append(e AuditEntry) error {
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	line = append(line, '\n')

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.f == nil {
		return errors.New("audit: closed")
	}
	_, err = a.f.Write(line)
	return err
}

// Read returns up to limit entries, skipping the newest-free prefix of
// offset entries from the start of the file. A limit of zero or less reads
// everything from offset.
func (a *Audit) Read(offset, limit int) ([]AuditEntry, error) {
	if offset < 0 {
		offset = 0
	}
	f, err := os.Open(a.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []AuditEntry{}, nil
		}
		return nil, err
	}
	defer f.Close()

	out := []AuditEntry{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	n := 0
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		if n < offset {
			n++
			continue
		}
		if limit > 0 && len(out) >= limit {
			break
		}
		var e AuditEntry
		if err := json.Unmarshal(line, &e); err != nil {
			// A torn last line after a crash is not a reason to lose the
			// readable ones before it.
			continue
		}
		out = append(out, e)
		n++
	}
	if err := sc.Err(); err != nil {
		return out, fmt.Errorf("audit: read: %w", err)
	}
	return out, nil
}

// Close closes the log.
func (a *Audit) Close() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.f == nil {
		return nil
	}
	err := a.f.Close()
	a.f = nil
	return err
}

// sensitiveKeys are argument names whose values never reach the log.
var sensitiveKeys = map[string]bool{
	"token": true, "password": true, "passwd": true, "secret": true,
	"key": true, "apikey": true, "api_key": true, "authorization": true,
	"cookie": true, "credential": true, "private": true, "text": true,
	"content": true, "data": true,
}

// RedactArgs copies args with secret-looking values replaced. It is applied
// before anything is written to the audit log.
func RedactArgs(args map[string]string) map[string]string {
	if args == nil {
		return nil
	}
	out := make(map[string]string, len(args))
	for k, v := range args {
		lk := lower(k)
		if sensitiveKeys[lk] {
			out[k] = "[redacted]"
			continue
		}
		if len(v) > 200 {
			v = v[:200] + "…"
		}
		out[k] = v
	}
	return out
}

func lower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}
