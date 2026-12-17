// Package settings is the namespaced key/value store modules keep their
// configuration in.
//
// The file is JSON: {"version":2,"modules":{"<namespace>":{"<key>":value}}}.
// A file written by an older build has its keys at the top level; opening it
// moves them into the "core" namespace, keeps the old file as
// settings.v1.json and writes the new one atomically.
package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sync"
)

// Version is the file format this package reads and writes.
const Version = 2

// namespaceRE keeps namespaces suitable for a JSON key and a settings path.
var namespaceRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

type document struct {
	Version int                       `json:"version"`
	Modules map[string]map[string]any `json:"modules"`
}

// Store is a namespaced settings file. It is safe for concurrent use.
type Store struct {
	path string

	mu     sync.Mutex
	doc    document
	schema map[string]map[string]any
}

// Open reads the settings at path, migrating an old flat file. A missing file
// is an empty store.
func Open(path string) (*Store, error) {
	s := &Store{
		path:   path,
		doc:    document{Version: Version, Modules: map[string]map[string]any{}},
		schema: map[string]map[string]any{},
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("settings: %s: %w", path, err)
	}
	if _, ok := raw["version"]; ok {
		var doc document
		if err := json.Unmarshal(data, &doc); err != nil {
			return nil, fmt.Errorf("settings: %s: %w", path, err)
		}
		if doc.Version > Version {
			return nil, fmt.Errorf("settings: %s: version %d is newer than %d", path, doc.Version, Version)
		}
		if doc.Modules != nil {
			s.doc.Modules = doc.Modules
		}
		return s, nil
	}

	// Old flat file: keep a copy, then move every key into "core".
	legacy := make(map[string]any, len(raw))
	for key, value := range raw {
		var v any
		if err := json.Unmarshal(value, &v); err != nil {
			return nil, fmt.Errorf("settings: %s: %w", path, err)
		}
		legacy[key] = v
	}
	backup := filepath.Join(filepath.Dir(path), "settings.v1.json")
	if _, err := os.Stat(backup); errors.Is(err, os.ErrNotExist) {
		if err := writeAtomic(backup, data); err != nil {
			return nil, err
		}
	}
	s.doc.Modules["core"] = legacy
	if err := s.save(); err != nil {
		return nil, err
	}
	return s, nil
}

// Register declares a namespace and the defaults and types of its keys. A
// namespace may be registered once.
func (s *Store) Register(ns string, defaults map[string]any) error {
	if !namespaceRE.MatchString(ns) {
		return fmt.Errorf("settings: namespace %q is not allowed", ns)
	}
	for key, value := range defaults {
		if key == "" {
			return errors.New("settings: empty key")
		}
		if _, err := json.Marshal(value); err != nil {
			return fmt.Errorf("settings: %s.%s: %w", ns, key, err)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, dup := s.schema[ns]; dup {
		return fmt.Errorf("settings: namespace %q is registered twice", ns)
	}
	keys := make(map[string]any, len(defaults))
	for key, value := range defaults {
		keys[key] = value
	}
	s.schema[ns] = keys
	if s.doc.Modules[ns] == nil {
		s.doc.Modules[ns] = map[string]any{}
	}
	return nil
}

// Get reads one key into out, which must be a pointer. It reports whether the
// key was known; a key that was never set yields its default.
func (s *Store) Get(ns, key string, out any) (bool, error) {
	s.mu.Lock()
	defaults, ok := s.schema[ns]
	if !ok {
		s.mu.Unlock()
		return false, fmt.Errorf("settings: namespace %q is not registered", ns)
	}
	def, known := defaults[key]
	value, set := s.doc.Modules[ns][key]
	s.mu.Unlock()
	if !known {
		return false, fmt.Errorf("settings: key %s.%s is not registered", ns, key)
	}
	if !set {
		value = def
	}
	data, err := json.Marshal(value)
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal(data, out); err != nil {
		return false, fmt.Errorf("settings: %s.%s: %w", ns, key, err)
	}
	return true, nil
}

// Set stores one key. Only registered namespaces and keys are accepted.
func (s *Store) Set(ns, key string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("settings: %s.%s: %w", ns, key, err)
	}
	// Store a private copy, so a caller's later change to the value cannot
	// alter what is in the file.
	var stored any
	if err := json.Unmarshal(data, &stored); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	defaults, ok := s.schema[ns]
	if !ok {
		return fmt.Errorf("settings: namespace %q is not registered", ns)
	}
	if _, known := defaults[key]; !known {
		return fmt.Errorf("settings: key %s.%s is not registered", ns, key)
	}
	if s.doc.Modules[ns] == nil {
		s.doc.Modules[ns] = map[string]any{}
	}
	s.doc.Modules[ns][key] = stored
	return s.save()
}

// Snapshot returns every registered key of a namespace with its current value.
func (s *Store) Snapshot(ns string) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	defaults, ok := s.schema[ns]
	if !ok {
		return nil
	}
	out := make(map[string]any, len(defaults))
	values := s.doc.Modules[ns]
	for key, def := range defaults {
		if value, set := values[key]; set {
			out[key] = value
			continue
		}
		out[key] = def
	}
	return out
}

// save writes the document. The caller holds s.mu.
func (s *Store) save() error {
	data, err := json.MarshalIndent(s.doc, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(s.path, data)
}

// writeAtomic replaces path in one step: a temporary file in the same folder
// is synced and renamed over the target, so a crash leaves either the old file
// or the new one.
func writeAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
