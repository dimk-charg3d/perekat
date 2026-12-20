package macros

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func storeMacro() Macro {
	return Macro{
		Name:      "demo",
		Device:    "tablet",
		Repeat:    2,
		CreatedAt: time.Date(2026, 12, 21, 10, 30, 0, 0, time.UTC),
		Steps: []Step{
			{Op: OpTap, X: 1, Y: 2},
			{Op: OpWaitForText, Text: "Done", TimeoutMs: 1000},
			{Op: OpShell, Command: "echo hi"},
		},
	}
}

func TestStoreSaveLoadListDelete(t *testing.T) {
	store := Store{Dir: filepath.Join(t.TempDir(), "macros")}
	if names, err := store.List(); err != nil || len(names) != 0 {
		t.Fatalf("empty list = %v, %v", names, err)
	}
	m := storeMacro()
	if err := store.Save(m); err != nil {
		t.Fatal(err)
	}
	other := Macro{Name: "another", Steps: []Step{{Op: OpScreenshot}}}
	if err := store.Save(other); err != nil {
		t.Fatal(err)
	}
	names, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(names, []string{"another", "demo"}) {
		t.Fatalf("list = %v", names)
	}
	back, err := store.Load("demo")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, m) {
		t.Fatalf("got %#v\nwant %#v", back, m)
	}
	info, err := os.Stat(filepath.Join(store.Dir, "demo.json"))
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("file mode = %o, want 600", perm)
	}
	if err := store.Delete("demo"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load("demo"); !errors.Is(err, ErrNoMacro) {
		t.Errorf("load after delete = %v", err)
	}
	if err := store.Delete("demo"); !errors.Is(err, ErrNoMacro) {
		t.Errorf("second delete = %v", err)
	}
}

func TestStoreRefusesUnsafeNames(t *testing.T) {
	store := Store{Dir: t.TempDir()}
	for _, name := range []string{"../escape", "a/b", `a\b`, ".hidden", ""} {
		m := Macro{Name: name, Steps: []Step{{Op: OpTap}}}
		if err := store.Save(m); err == nil {
			t.Errorf("%q: save succeeded", name)
		}
		if _, err := store.Load(name); err == nil {
			t.Errorf("%q: load succeeded", name)
		}
	}
	entries, err := os.ReadDir(store.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("the store wrote %v", entries)
	}
}

func TestExportImportRoundTrip(t *testing.T) {
	store := Store{Dir: t.TempDir()}
	m := storeMacro()
	if err := store.Save(m); err != nil {
		t.Fatal(err)
	}
	for _, format := range []Format{FormatJSON, FormatYAML} {
		var buf bytes.Buffer
		if err := store.Export("demo", format, &buf); err != nil {
			t.Fatalf("%s export: %v", format, err)
		}
		back, err := store.Import(bytes.NewReader(buf.Bytes()), "")
		if err != nil {
			t.Fatalf("%s import: %v\n%s", format, err, buf.Bytes())
		}
		if !reflect.DeepEqual(back, m) {
			t.Fatalf("%s:\ngot  %#v\nwant %#v", format, back, m)
		}
		// An explicit format must agree with the document.
		if _, err := store.Import(bytes.NewReader(buf.Bytes()), format); err != nil {
			t.Fatalf("%s explicit import: %v", format, err)
		}
	}
}

func TestImportLimit(t *testing.T) {
	store := Store{Dir: t.TempDir()}
	huge := strings.NewReader(strings.Repeat("a", MaxDocument+1))
	if _, err := store.Import(huge, FormatYAML); err == nil || !strings.Contains(err.Error(), "larger") {
		t.Fatalf("err = %v", err)
	}
}
