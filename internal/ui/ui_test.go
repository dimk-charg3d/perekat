package ui

import (
	"io/fs"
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
