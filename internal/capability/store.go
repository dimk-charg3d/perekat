package capability

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// FileName is the token store inside the perekat configuration directory.
const FileName = "capability_tokens.json"

// fileVersion is the layout of the token file.
const fileVersion = 1

// fileData is the whole token file.
type fileData struct {
	Version int      `json:"version"`
	Tokens  []record `json:"tokens"`
}

// Request is one action to check against a token.
type Request struct {
	Scope    Scope  `json:"scope"`
	DeviceID string `json:"device,omitempty"`
	Tool     string `json:"tool,omitempty"`
	Client   string `json:"client,omitempty"`
}

// Store keeps capability tokens in one JSON file. It is safe for concurrent
// use, and a short-lived lock file makes read-modify-write safe across
// processes too, so a CLI revoke is seen by a running daemon on its next
// check.
type Store struct {
	mu   sync.Mutex
	path string
	now  func() time.Time
}

// Open reads (or starts) the token store at path.
func Open(path string) (*Store, error) {
	return OpenWithClock(path, nil)
}

// OpenWithClock is Open with a clock, for tests.
func OpenWithClock(path string, now func() time.Time) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("capability: token file path is empty")
	}
	if now == nil {
		now = time.Now
	}
	s := &Store{path: path, now: now}
	if err := s.read(func(*fileData) error { return nil }); err != nil {
		return nil, err
	}
	return s, nil
}

// Path returns the file the store uses.
func (s *Store) Path() string { return s.path }

// Issue creates a token and returns its secret once.
func (s *Store) Issue(spec IssueSpec) (Issued, error) {
	scopes := make([]Scope, 0, len(spec.Scopes))
	for _, raw := range spec.Scopes {
		sc, err := ParseScope(raw)
		if err != nil {
			return Issued{}, err
		}
		scopes = append(scopes, sc)
	}
	if len(scopes) == 0 {
		return Issued{}, errors.New("a capability token needs at least one scope")
	}
	if spec.MaxCalls < 0 {
		return Issued{}, errors.New("the call limit cannot be negative")
	}
	now := s.now()
	expires, err := ParseTTL(spec.TTL, now)
	if err != nil {
		return Issued{}, err
	}
	name := strings.TrimSpace(spec.Name)
	secret := newSecret()
	tok := Token{
		ID:        newID(),
		Name:      name,
		Owner:     strings.TrimSpace(spec.Owner),
		Scopes:    scopes,
		CreatedAt: now,
		ExpiresAt: expires,
		MaxCalls:  spec.MaxCalls,
	}
	rec := record{Token: tok, Hash: hashSecret(secret)}

	err = s.update(func(fd *fileData) (bool, error) {
		fd.Tokens = append(fd.Tokens, rec)
		return true, nil
	})
	if err != nil {
		return Issued{}, err
	}
	return Issued{Token: tok, Secret: secret}, nil
}

// Check validates a secret against req without spending a call. It is what a
// preflight or a dry run uses.
func (s *Store) Check(secret string, req Request) (Token, error) {
	var out Token
	err := s.read(func(fd *fileData) error {
		i, err := s.find(fd, secret)
		if err != nil {
			return err
		}
		tok, err := s.validate(&fd.Tokens[i], req)
		if err != nil {
			return err
		}
		out = tok
		return nil
	})
	return out, err
}

// Use validates the token with id against req and spends one call. It is the
// second half of Verify and is exported so Guard can spend a call only after
// the permission broker also agreed.
func (s *Store) Use(id string, req Request) (Token, error) {
	var out Token
	err := s.update(func(fd *fileData) (bool, error) {
		i := indexByID(fd, id)
		if i < 0 {
			return false, fmt.Errorf("%w: %s", ErrUnknownToken, id)
		}
		if _, err := s.validate(&fd.Tokens[i], req); err != nil {
			return false, err
		}
		fd.Tokens[i].Calls++
		out = fd.Tokens[i].Token
		return true, nil
	})
	return out, err
}

// Verify checks the secret and spends one call in a single step.
func (s *Store) Verify(secret string, req Request) (Token, error) {
	tok, err := s.Check(secret, req)
	if err != nil {
		return Token{}, err
	}
	return s.Use(tok.ID, req)
}

// validate applies expiry, scope and call-limit rules to one record.
func (s *Store) validate(r *record, req Request) (Token, error) {
	now := s.now()
	switch {
	case r.Revoked:
		return Token{}, fmt.Errorf("%w: %s", ErrRevoked, r.ID)
	case r.Expired(now):
		return Token{}, fmt.Errorf("%w: %s ended at %s", ErrExpired, r.ID, r.ExpiresAt.Format(time.RFC3339))
	case !r.Allows(req.Scope):
		return Token{}, fmt.Errorf("%w: %s does not cover %s", ErrScope, r.ScopeList(), req.Scope)
	case r.MaxCalls > 0 && r.Calls >= r.MaxCalls:
		return Token{}, fmt.Errorf("%w: %s used %d of %d", ErrLimit, r.ID, r.Calls, r.MaxCalls)
	}
	return r.Token, nil
}

// find returns the index of the record with the secret's hash.
func (s *Store) find(fd *fileData, secret string) (int, error) {
	if strings.TrimSpace(secret) == "" {
		return -1, fmt.Errorf("%w: empty secret", ErrUnknownToken)
	}
	sum := hashSecret(secret)
	for i := range fd.Tokens {
		if fd.Tokens[i].Hash == sum {
			return i, nil
		}
	}
	return -1, ErrUnknownToken
}

func indexByID(fd *fileData, id string) int {
	for i := range fd.Tokens {
		if fd.Tokens[i].ID == id {
			return i
		}
	}
	return -1
}

// List returns tokens, active ones only unless all is set, oldest first.
func (s *Store) List(all bool) ([]Token, error) {
	out := []Token{}
	err := s.read(func(fd *fileData) error {
		now := s.now()
		for _, r := range fd.Tokens {
			if all || r.Active(now) {
				out = append(out, r.Token)
			}
		}
		return nil
	})
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, err
}

// Get finds a token by id, or by name when the name is unambiguous.
func (s *Store) Get(ref string) (Token, error) {
	var out Token
	err := s.read(func(fd *fileData) error {
		i, err := findByRef(fd, ref, s.now())
		if err != nil {
			return err
		}
		out = fd.Tokens[i].Token
		return nil
	})
	return out, err
}

// Revoke marks a token revoked, by id or unambiguous name. Revoking an
// already revoked token is not an error.
func (s *Store) Revoke(ref string) (Token, error) {
	var out Token
	err := s.update(func(fd *fileData) (bool, error) {
		i, err := findByRef(fd, ref, s.now())
		if err != nil {
			return false, err
		}
		if fd.Tokens[i].Revoked {
			out = fd.Tokens[i].Token
			return false, nil
		}
		now := s.now()
		fd.Tokens[i].Revoked = true
		fd.Tokens[i].RevokedAt = &now
		out = fd.Tokens[i].Token
		return true, nil
	})
	return out, err
}

// Prune deletes revoked and expired tokens and returns how many went.
func (s *Store) Prune() (int, error) {
	removed := 0
	err := s.update(func(fd *fileData) (bool, error) {
		now := s.now()
		kept := fd.Tokens[:0]
		for _, r := range fd.Tokens {
			if r.Revoked || r.Expired(now) {
				removed++
				continue
			}
			kept = append(kept, r)
		}
		fd.Tokens = kept
		return removed > 0, nil
	})
	return removed, err
}

// findByRef matches an id first, then a name. When several tokens share a
// name, the one still active wins; otherwise the reference is ambiguous.
func findByRef(fd *fileData, ref string, now time.Time) (int, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return -1, errors.New("no token id or name given")
	}
	if i := indexByID(fd, ref); i >= 0 {
		return i, nil
	}
	matches := make([]int, 0, 2)
	for i := range fd.Tokens {
		if fd.Tokens[i].Name == ref {
			matches = append(matches, i)
		}
	}
	switch len(matches) {
	case 0:
		return -1, fmt.Errorf("%w: %s", ErrUnknownToken, ref)
	case 1:
		return matches[0], nil
	}
	active := -1
	for _, i := range matches {
		if fd.Tokens[i].Active(now) {
			if active >= 0 {
				return -1, fmt.Errorf("%w: %q names several active tokens, use an id", ErrAmbiguous, ref)
			}
			active = i
		}
	}
	if active >= 0 {
		return active, nil
	}
	return -1, fmt.Errorf("%w: %q names %d tokens, use an id", ErrAmbiguous, ref, len(matches))
}

// read runs fn on the current file content under the process and file locks.
func (s *Store) read(fn func(*fileData) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.withLock(func() error {
		fd, err := s.load()
		if err != nil {
			return err
		}
		return fn(fd)
	})
}

// update runs fn on the current file content and saves it when fn says it
// changed something.
func (s *Store) update(fn func(*fileData) (bool, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.withLock(func() error {
		fd, err := s.load()
		if err != nil {
			return err
		}
		changed, err := fn(fd)
		if err != nil || !changed {
			return err
		}
		return s.save(fd)
	})
}

// load reads the file; a missing file is an empty store.
func (s *Store) load() (*fileData, error) {
	data, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return &fileData{Version: fileVersion}, nil
	}
	if err != nil {
		return nil, err
	}
	var fd fileData
	if err := json.Unmarshal(data, &fd); err != nil {
		return nil, fmt.Errorf("%s: %w", s.path, err)
	}
	if fd.Version == 0 {
		fd.Version = fileVersion
	}
	if fd.Version != fileVersion {
		return nil, fmt.Errorf("%s: unsupported token file version %d", s.path, fd.Version)
	}
	ids := make(map[string]bool, len(fd.Tokens))
	hashes := make(map[string]bool, len(fd.Tokens))
	for _, r := range fd.Tokens {
		if r.ID == "" || r.Hash == "" {
			return nil, fmt.Errorf("%s: a token has no id or hash", s.path)
		}
		if ids[r.ID] {
			return nil, fmt.Errorf("%s: duplicate token id %s", s.path, r.ID)
		}
		if hashes[r.Hash] {
			return nil, fmt.Errorf("%s: duplicate token hash", s.path)
		}
		ids[r.ID], hashes[r.Hash] = true, true
	}
	return &fd, nil
}

// save writes the file atomically: temp, fsync, rename, mode 0600.
func (s *Store) save(fd *fileData) error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(fd, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".capability-*.json")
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
	return os.Rename(tmp.Name(), s.path)
}

// withLock serializes access between processes with an exclusive lock file.
// A lock older than lockStale is assumed to be left by a crash.
func (s *Store) withLock(fn func() error) error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	lock := s.path + ".lock"
	deadline := time.Now().Add(2 * time.Second)
	for {
		f, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			fmt.Fprintf(f, "%d\n", os.Getpid())
			f.Close()
			defer os.Remove(lock)
			return fn()
		}
		if !errors.Is(err, fs.ErrExist) {
			return err
		}
		if info, statErr := os.Stat(lock); statErr == nil && time.Since(info.ModTime()) > 30*time.Second {
			os.Remove(lock)
			continue
		}
		if time.Now().After(deadline) {
			return errors.New("capability: the token file is busy")
		}
		time.Sleep(2 * time.Millisecond)
	}
}
