package ui

import (
	"io/fs"
	"os"
	"os/exec"
	"path"
	"regexp"
	"sort"
	"strings"
	"testing"
)

func TestAssets(t *testing.T) {
	assets := Assets()

	index, err := fs.ReadFile(assets, "index.html")
	if err != nil {
		t.Fatalf("index.html: %v", err)
	}
	if len(index) == 0 {
		t.Fatal("index.html is empty")
	}

	// Every embedded file must be readable through the returned FS.
	count := 0
	err = fs.WalkDir(assets, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if _, err := fs.ReadFile(assets, path); err != nil {
			return err
		}
		count++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if count == 0 {
		t.Fatal("no files in the assets")
	}

	if _, err := fs.Stat(assets, "style.css"); err != nil {
		t.Fatalf("style.css: %v", err)
	}
}

// TestIndexAssetsExist guards the hand-written script and stylesheet list in
// index.html: a renamed or removed file must break the build, not the window.
func TestIndexAssetsExist(t *testing.T) {
	assets := Assets()
	index, err := fs.ReadFile(assets, "index.html")
	if err != nil {
		t.Fatalf("index.html: %v", err)
	}

	ref := regexp.MustCompile(`<(?:script[^>]*\bsrc|link[^>]*\bhref)="([^"]+)"`)
	seen := 0
	for _, m := range ref.FindAllStringSubmatch(string(index), -1) {
		name := m[1]
		if strings.Contains(name, "://") || strings.HasPrefix(name, "//") {
			continue // external, not an embedded asset
		}
		seen++
		if _, err := fs.Stat(assets, name); err != nil {
			t.Errorf("index.html references %q, but it is not in Assets(): %v", name, err)
		}
	}
	if seen == 0 {
		t.Fatal("index.html references no local assets; the parser or the page changed")
	}
}

// TestScriptsListed guards the reverse direction of TestIndexAssetsExist: a
// script that was added to frontend/ but never to index.html would silently do
// nothing. Vendor files are loaded at runtime by the viewers, not by the page.
func TestScriptsListed(t *testing.T) {
	assets := Assets()
	index, err := fs.ReadFile(assets, "index.html")
	if err != nil {
		t.Fatalf("index.html: %v", err)
	}
	src := regexp.MustCompile(`<script[^>]*\bsrc="([^"]+)"`)

	listed := map[string]bool{}
	for _, m := range src.FindAllStringSubmatch(string(index), -1) {
		listed[m[1]] = true
	}
	err = fs.WalkDir(assets, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(name, ".js") || strings.HasPrefix(name, "vendor/") {
			return nil
		}
		if !listed[name] {
			t.Errorf("%s is embedded but not loaded by index.html", name)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestScriptsParse runs node --check over every embedded script when node is
// available: a syntax error must break the build, not the window.
func TestScriptsParse(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	assets := Assets()
	dir := t.TempDir()
	err = fs.WalkDir(assets, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(name, ".js") {
			return nil
		}
		body, err := fs.ReadFile(assets, name)
		if err != nil {
			return err
		}
		file := path.Join(dir, strings.ReplaceAll(name, "/", "_"))
		if err := os.WriteFile(file, body, 0o600); err != nil {
			return err
		}
		if out, err := exec.Command(node, "--check", file).CombinedOutput(); err != nil {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestI18nKeySetsMatch guards translations: a key added to one language only
// would silently fall back to Russian (or to the raw key) in the other.
func TestI18nKeySetsMatch(t *testing.T) {
	assets := Assets()
	src, err := fs.ReadFile(assets, "i18n.js")
	if err != nil {
		t.Fatalf("i18n.js: %v", err)
	}

	ru := languageKeys(string(src), "ru")
	en := languageKeys(string(src), "en")
	if len(ru) == 0 || len(en) == 0 {
		t.Fatalf("parsed no keys (ru=%d, en=%d); the i18n.js layout changed", len(ru), len(en))
	}

	for _, key := range missing(ru, en) {
		t.Errorf("key %q exists in ru but not in en", key)
	}
	for _, key := range missing(en, ru) {
		t.Errorf("key %q exists in en but not in ru", key)
	}
}

// languageKeys collects the keys of one top-level language object in i18n.js.
// Keys sit at four spaces of indentation and each value is a single-line
// string, so the object ends at the first line indented by two spaces that is
// not part of a key.
func languageKeys(src, lang string) map[string]bool {
	start := regexp.MustCompile(`^\s*` + regexp.QuoteMeta(lang) + `:\s*\{\s*$`)
	key := regexp.MustCompile(`^    ([A-Za-z][A-Za-z0-9_]*):`)
	keys := map[string]bool{}
	inside := false
	for _, line := range strings.Split(src, "\n") {
		if !inside {
			if start.MatchString(line) {
				inside = true
			}
			continue
		}
		if strings.HasPrefix(line, "  }") && !strings.HasPrefix(line, "    ") {
			break
		}
		if m := key.FindStringSubmatch(line); m != nil {
			keys[m[1]] = true
		}
	}
	return keys
}

func missing(a, b map[string]bool) []string {
	var out []string
	for key := range a {
		if !b[key] {
			out = append(out, key)
		}
	}
	sort.Strings(out)
	return out
}
