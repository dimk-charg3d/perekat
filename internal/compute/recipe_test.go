package compute

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testCatalog builds a catalog with one recipe per input kind.
func testCatalog(t *testing.T, workspace string) *Catalog {
	t.Helper()
	return &Catalog{
		workspace: workspace,
		recipes: map[string]Recipe{
			"echo": {
				Description: "echo a value",
				Argv:        []string{"printf", "%s", "{value}"},
				Inputs:      map[string]Input{"value": {Kind: InputText}},
			},
			"cut": {
				Argv:   []string{"ffmpeg", "-ss", "{start}", "-i", "{input}", "{output}"},
				Inputs: map[string]Input{"input": {Kind: InputFile}, "start": {Kind: InputDuration}, "output": {Kind: InputPath}},
			},
			"enum": {
				Argv:   []string{"tool", "--mode", "{mode}"},
				Inputs: map[string]Input{"mode": {Kind: InputEnum, Values: []string{"fast", "slow"}}},
			},
			"count": {
				Argv:   []string{"tool", "-n", "{n}"},
				Inputs: map[string]Input{"n": {Kind: InputInt}},
			},
			"shell": {
				Argv:  []string{"printf", "hi"},
				Shell: []string{"sh", "-c"},
			},
			"optional": {
				Argv:   []string{"tool", "{maybe}"},
				Inputs: map[string]Input{"maybe": {Kind: InputText, Optional: true}},
			},
		},
	}
}

func TestResolveSubstitutes(t *testing.T) {
	ws := t.TempDir()
	input := filepath.Join(ws, "in.mp4")
	if err := os.WriteFile(input, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(ws, "out.mp4")
	c := testCatalog(t, ws)
	job, err := c.Resolve("cut", map[string]string{"input": input, "start": "10s", "output": output})
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(job.Dir)
	want := []string{"ffmpeg", "-ss", "10s", "-i", input, output}
	if strings.Join(job.Argv, "|") != strings.Join(want, "|") {
		t.Fatalf("argv = %v, want %v", job.Argv, want)
	}
	if job.Workspace != ws {
		t.Fatalf("workspace = %q", job.Workspace)
	}
	if _, err := os.Stat(job.Dir); err != nil {
		t.Fatalf("job dir: %v", err)
	}
}

func TestResolveRejects(t *testing.T) {
	ws := t.TempDir()
	c := testCatalog(t, ws)
	cases := []struct {
		name string
		args map[string]string
	}{
		{"echo", map[string]string{"unknown": "x"}},
		{"echo", map[string]string{}},
		{"echo", map[string]string{"value": "a\x00b"}},
		{"cut", map[string]string{"input": "/etc/passwd", "start": "10s", "output": filepath.Join(ws, "o")}},
		{"cut", map[string]string{"input": filepath.Join(ws, "missing"), "start": "10x", "output": filepath.Join(ws, "o")}},
		{"cut", map[string]string{"input": "relative", "start": "10s", "output": filepath.Join(ws, "o")}},
		{"enum", map[string]string{"mode": "other"}},
		{"count", map[string]string{"n": "many"}},
		{"nope", nil},
	}
	for _, tc := range cases {
		if job, err := c.Resolve(tc.name, tc.args); err == nil {
			os.RemoveAll(job.Dir)
			t.Errorf("%s(%v) was accepted", tc.name, tc.args)
		}
	}
}

func TestResolveRejectsDotDotEscape(t *testing.T) {
	ws := t.TempDir()
	c := testCatalog(t, ws)
	inside := filepath.Join(ws, "..", "outside")
	if job, err := c.Resolve("cut", map[string]string{"input": inside, "start": "1s", "output": filepath.Join(ws, "o")}); err == nil {
		os.RemoveAll(job.Dir)
		t.Fatal("a path outside the workspace was accepted")
	}
}

func TestResolveRejectsSymlinkEscape(t *testing.T) {
	base := t.TempDir()
	ws := filepath.Join(base, "ws")
	outside := filepath.Join(base, "outside")
	os.MkdirAll(ws, 0o755)
	os.MkdirAll(outside, 0o755)
	if err := os.Symlink(outside, filepath.Join(ws, "link")); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}
	c := testCatalog(t, ws)
	if job, err := c.Resolve("cut", map[string]string{"input": filepath.Join(ws, "link", "secret"), "start": "1s", "output": filepath.Join(ws, "o")}); err == nil {
		os.RemoveAll(job.Dir)
		t.Fatal("a symlink escape was accepted")
	}
}

func TestResolveShellOnlyWhenAllowed(t *testing.T) {
	ws := t.TempDir()
	c := testCatalog(t, ws)
	if job, err := c.Resolve("shell", nil); err == nil {
		os.RemoveAll(job.Dir)
		t.Fatal("shell recipe ran with the shell disabled")
	}
	c.allowShell = true
	job, err := c.Resolve("shell", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(job.Dir)
	if job.Argv[0] != "sh" || job.Argv[1] != "-c" {
		t.Fatalf("argv = %v", job.Argv)
	}
}

func TestResolveOptionalInput(t *testing.T) {
	c := testCatalog(t, t.TempDir())
	job, err := c.Resolve("optional", map[string]string{"maybe": "x"})
	if err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(job.Dir)
}

func TestLoadCatalog(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "recipes.json")
	data := `{"hello":{"description":"say hi","argv":["printf","hi"]}}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := LoadCatalog(path, dir, false)
	if err != nil {
		t.Fatal(err)
	}
	list := c.List()
	if len(list) != 1 || list[0].Name != "hello" {
		t.Fatalf("list = %+v", list)
	}

	// A missing file is an empty catalog, not an error.
	empty, err := LoadCatalog(filepath.Join(dir, "none.json"), dir, false)
	if err != nil || len(empty.List()) != 0 {
		t.Fatalf("empty = %v, %v", empty, err)
	}

	// An undeclared placeholder is a configuration error.
	bad := filepath.Join(dir, "bad.json")
	os.WriteFile(bad, []byte(`{"x":{"argv":["echo","{nope}"]}}`), 0o600)
	if _, err := LoadCatalog(bad, dir, false); err == nil {
		t.Fatal("an undeclared placeholder was accepted")
	}
}
