package trust

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestOpenMissingIsEmpty(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "trust.json"))
	if err != nil {
		t.Fatal(err)
	}
	if got := s.List(); len(got) != 0 {
		t.Fatalf("List() = %v, want empty", got)
	}
	if _, ok := s.Get("nope"); ok {
		t.Fatal("Get on an empty store returned an entry")
	}
}

func TestOpenMalformed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trust.json")
	if err := os.WriteFile(path, []byte("{not a list"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); err == nil {
		t.Fatal("expected an error for malformed JSON")
	}
}

func TestOpenPathIsDirectory(t *testing.T) {
	if _, err := Open(t.TempDir()); err == nil {
		t.Fatal("expected an error when the path is a directory")
	}
}

func TestAddGetListRemovePersist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trust.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	e := Entry{ID: "dev1", Name: "Phone", Type: "phone", Cert: []byte{1, 2, 3}}
	if err := s.Add(e); err != nil {
		t.Fatal(err)
	}

	got, ok := s.Get("dev1")
	if !ok {
		t.Fatal("Get did not find the added entry")
	}
	if got.ID != e.ID || got.Name != e.Name || string(got.Cert) != string(e.Cert) {
		t.Fatalf("Get = %+v, want %+v", got, e)
	}
	if list := s.List(); len(list) != 1 || list[0].ID != "dev1" {
		t.Fatalf("List() = %+v", list)
	}
	if !s.Matches("dev1", []byte{1, 2, 3}) {
		t.Fatal("Matches did not accept the paired certificate")
	}
	if s.Matches("dev1", []byte{1, 2, 4}) {
		t.Fatal("Matches accepted a different certificate")
	}
	if s.Matches("other", []byte{1, 2, 3}) {
		t.Fatal("Matches accepted an unknown device")
	}

	// Reopen from disk: the entry must survive, certificate bytes included.
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	got, ok = s2.Get("dev1")
	if !ok || string(got.Cert) != string(e.Cert) {
		t.Fatalf("after reopen Get = %+v, %v", got, ok)
	}

	if err := s2.Remove("dev1"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s2.Get("dev1"); ok {
		t.Fatal("entry still present after Remove")
	}
	s3, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s3.Get("dev1"); ok {
		t.Fatal("removed entry reappeared after reopening")
	}

	// Removing a missing entry is not an error.
	if err := s3.Remove("absent"); err != nil {
		t.Fatal(err)
	}
}

func TestAddRefusesDifferentCertificate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trust.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Add(Entry{ID: "dev1", Name: "old", Cert: []byte{1}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(Entry{ID: "dev1", Name: "new", Cert: []byte{2}}); !errors.Is(err, ErrCertMismatch) {
		t.Fatalf("Add with a different certificate = %v, want ErrCertMismatch", err)
	}
	got, _ := s.Get("dev1")
	if got.Name != "old" || string(got.Cert) != string([]byte{1}) {
		t.Fatalf("Get = %+v, want the original entry untouched", got)
	}
	// A deliberate re-pair removes the old entry first.
	if err := s.Remove("dev1"); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(Entry{ID: "dev1", Name: "new", Cert: []byte{2}}); err != nil {
		t.Fatalf("Add after Remove: %v", err)
	}
	got, _ = s.Get("dev1")
	if got.Name != "new" || string(got.Cert) != string([]byte{2}) {
		t.Fatalf("Get = %+v, want the replacement", got)
	}
}

func TestAddUpdatesMetadataOfTheSameCertificate(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "trust.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Add(Entry{ID: "dev1", Name: "old", Cert: []byte{1}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(Entry{ID: "dev1", Name: "new", Cert: []byte{1}}); err != nil {
		t.Fatalf("Add with the same certificate: %v", err)
	}
	got, _ := s.Get("dev1")
	if got.Name != "new" {
		t.Fatalf("Get = %+v, want the updated name", got)
	}
}

func TestAddSaveError(t *testing.T) {
	// The parent directory does not exist, so writing the temporary file fails.
	s, err := Open(filepath.Join(t.TempDir(), "missing", "trust.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Add(Entry{ID: "dev1"}); err == nil {
		t.Fatal("expected an error when the store cannot be written")
	}
}

func TestSaveLeavesNoTempFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "trust.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Add(Entry{ID: "dev1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("temporary file left behind: %v", err)
	}
}

func TestConcurrentAdd(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trust.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	const n = 20
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := string(rune('a' + i%26))
			if err := s.Add(Entry{ID: id, Cert: []byte{byte(i)}}); err != nil {
				t.Errorf("Add: %v", err)
			}
		}(i)
	}
	wg.Wait()
	if got := len(s.List()); got != n {
		t.Fatalf("List() has %d entries, want %d", got, n)
	}
	// The file must still be valid JSON.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var list []Entry
	if err := json.Unmarshal(data, &list); err != nil {
		t.Fatalf("store file is not valid JSON: %v", err)
	}
	if len(list) != n {
		t.Fatalf("store file has %d entries, want %d", len(list), n)
	}
}
