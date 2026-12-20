package macros

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/charg3d/perekat/internal/identity"
)

// MaxDocument bounds a macro document read from a file or stdin. A macro is a
// short list of steps; anything larger is a mistake or a hostile input.
const MaxDocument = 4 << 20

// Store keeps macros as JSON files in one directory.
type Store struct {
	Dir string
}

// DefaultDir is where macros live: the per-user perekat configuration
// directory, under "macros".
func DefaultDir() (string, error) {
	dir, err := identity.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "macros"), nil
}

// path turns a macro name into its file, refusing anything that could leave
// the store directory.
func (s Store) path(name string) (string, error) {
	if err := ValidateName(name); err != nil {
		return "", err
	}
	if s.Dir == "" {
		return "", errors.New("macros: the store has no directory")
	}
	return filepath.Join(s.Dir, name+".json"), nil
}

// List returns the stored macro names, sorted.
func (s Store) List() ([]string, error) {
	if s.Dir == "" {
		return nil, errors.New("macros: the store has no directory")
	}
	entries, err := os.ReadDir(s.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		name := strings.TrimSuffix(e.Name(), ".json")
		if ValidateName(name) != nil {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

// Load reads one macro.
func (s Store) Load(name string) (Macro, error) {
	path, err := s.path(name)
	if err != nil {
		return Macro{}, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Macro{}, fmt.Errorf("%w: %s", ErrNoMacro, name)
	}
	if err != nil {
		return Macro{}, err
	}
	m, err := ParseFormat(data, FormatJSON)
	if err != nil {
		return Macro{}, fmt.Errorf("%s: %w", path, err)
	}
	return m, nil
}

// Save writes a macro atomically: temp file, fsync, rename, 0600.
func (s Store) Save(m Macro) error {
	if err := m.Validate(); err != nil {
		return err
	}
	path, err := s.path(m.Name)
	if err != nil {
		return err
	}
	data, err := Marshal(m, FormatJSON)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.Dir, ".macro-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		tmp.Close()
		os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}

// Delete removes a macro.
func (s Store) Delete(name string) error {
	path, err := s.path(name)
	if err != nil {
		return err
	}
	if err := os.Remove(path); errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %s", ErrNoMacro, name)
	} else if err != nil {
		return err
	}
	return nil
}

// Export writes a stored macro to w in the named format.
func (s Store) Export(name string, format Format, w io.Writer) error {
	m, err := s.Load(name)
	if err != nil {
		return err
	}
	data, err := Marshal(m, format)
	if err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

// Import reads a macro document from r, detecting its format when the caller
// passes an empty one. It does not save: the caller decides, which lets an
// import be checked before it overwrites anything.
func (s Store) Import(r io.Reader, format Format) (Macro, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxDocument+1))
	if err != nil {
		return Macro{}, err
	}
	if len(data) > MaxDocument {
		return Macro{}, fmt.Errorf("macros: the document is larger than %d bytes", MaxDocument)
	}
	if format == "" {
		format = DetectFormat(data)
	}
	return ParseFormat(data, format)
}
