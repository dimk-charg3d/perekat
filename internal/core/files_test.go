package core

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charg3d/perekat/internal/protocol"
)

// mustFS runs a file operation on this device and fails the test on error.
func mustFS(t *testing.T, c *Core, req FSRequest) FSResult {
	t.Helper()
	res, err := c.FS(SelfDevice, req)
	if err != nil {
		t.Fatalf("%s %s: %v", req.Op, req.Path, err)
	}
	return res
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFSListAndStat(t *testing.T) {
	c := newTestCore(t)
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "bdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "afile.txt"), "abc")
	writeFile(t, filepath.Join(dir, "Zfile"), "z")

	res := mustFS(t, c, FSRequest{Op: "list", Path: dir})
	if res.Path != dir || res.Parent != filepath.Dir(dir) {
		t.Fatalf("list path/parent = %q/%q", res.Path, res.Parent)
	}
	if len(res.Entries) != 3 {
		t.Fatalf("got %d entries, want 3: %+v", len(res.Entries), res.Entries)
	}
	// Folders first, then names case-insensitively.
	want := []string{"bdir", "afile.txt", "Zfile"}
	for i, name := range want {
		if res.Entries[i].Name != name {
			t.Fatalf("entry %d = %q, want %q", i, res.Entries[i].Name, name)
		}
	}
	if !res.Entries[0].Dir {
		t.Fatal("bdir should be a folder")
	}
	if res.Entries[1].Size != 3 {
		t.Fatalf("afile.txt size = %d", res.Entries[1].Size)
	}

	stat := mustFS(t, c, FSRequest{Op: "stat", Path: filepath.Join(dir, "afile.txt")})
	if stat.Entry == nil || stat.Entry.Name != "afile.txt" || stat.Entry.Size != 3 || stat.Entry.Dir {
		t.Fatalf("stat = %+v", stat.Entry)
	}
	if _, err := c.FS(SelfDevice, FSRequest{Op: "stat", Path: filepath.Join(dir, "missing")}); err == nil {
		t.Fatal("stat of a missing file should fail")
	}
	if _, err := c.FS(SelfDevice, FSRequest{Op: "list", Path: filepath.Join(dir, "missing")}); err == nil {
		t.Fatal("list of a missing folder should fail")
	}
	if _, err := c.FS(SelfDevice, FSRequest{Op: "list", Path: "relative"}); err == nil {
		t.Fatal("list of a relative path should fail")
	}
}

func TestFSReadWriteTruncate(t *testing.T) {
	c := newTestCore(t)
	path := filepath.Join(t.TempDir(), "note.txt")
	mustFS(t, c, FSRequest{Op: "create", Path: path})
	mustFS(t, c, FSRequest{Op: "write", Path: path, Offset: 0, Data: []byte("hello world")})

	res := mustFS(t, c, FSRequest{Op: "read", Path: path, Offset: 6, Length: 5})
	if string(res.Data) != "world" {
		t.Fatalf("read = %q", res.Data)
	}
	// A zero length means "as much as fits in one packet".
	res = mustFS(t, c, FSRequest{Op: "read", Path: path})
	if string(res.Data) != "hello world" {
		t.Fatalf("full read = %q", res.Data)
	}
	res = mustFS(t, c, FSRequest{Op: "read", Path: path, Offset: 1000})
	if len(res.Data) != 0 {
		t.Fatalf("read past the end = %q", res.Data)
	}

	mustFS(t, c, FSRequest{Op: "truncate", Path: path, Size: 5})
	res = mustFS(t, c, FSRequest{Op: "read", Path: path})
	if string(res.Data) != "hello" {
		t.Fatalf("after truncate = %q", res.Data)
	}

	mustFS(t, c, FSRequest{Op: "write", Path: path, Offset: 0, Data: []byte("HELLO")})
	res = mustFS(t, c, FSRequest{Op: "read", Path: path})
	if string(res.Data) != "HELLO" {
		t.Fatalf("after overwrite = %q", res.Data)
	}

	if _, err := c.FS(SelfDevice, FSRequest{Op: "write", Path: filepath.Join(t.TempDir(), "missing"), Data: []byte("x")}); err == nil {
		t.Fatal("writing to a missing file should fail")
	}
	if _, err := c.FS(SelfDevice, FSRequest{Op: "truncate", Path: filepath.Join(t.TempDir(), "missing"), Size: 1}); err == nil {
		t.Fatal("truncating a missing file should fail")
	}
	if _, err := c.FS(SelfDevice, FSRequest{Op: "read", Path: filepath.Join(t.TempDir(), "missing")}); err == nil {
		t.Fatal("reading a missing file should fail")
	}
}

func TestFSMkdirCreateUnique(t *testing.T) {
	c := newTestCore(t)
	dir := t.TempDir()
	made := mustFS(t, c, FSRequest{Op: "mkdir", Path: filepath.Join(dir, "new")})
	if made.Path != filepath.Join(dir, "new") {
		t.Fatalf("mkdir path = %q", made.Path)
	}
	if _, err := c.FS(SelfDevice, FSRequest{Op: "mkdir", Path: made.Path}); err == nil {
		t.Fatal("making an existing folder should fail")
	}
	unique := mustFS(t, c, FSRequest{Op: "mkdir", Path: made.Path, Unique: true})
	if unique.Path == made.Path {
		t.Fatalf("unique mkdir reused %q", unique.Path)
	}
	if info, err := os.Stat(unique.Path); err != nil || !info.IsDir() {
		t.Fatalf("unique folder missing: %v", err)
	}

	file := filepath.Join(dir, "file.txt")
	mustFS(t, c, FSRequest{Op: "create", Path: file})
	second := mustFS(t, c, FSRequest{Op: "create", Path: file, Unique: true})
	if second.Path == file {
		t.Fatalf("unique create reused %q", second.Path)
	}
	if _, err := os.Stat(second.Path); err != nil {
		t.Fatal(err)
	}
}

func TestFSRenameMoveCopyRemovePurge(t *testing.T) {
	c := newTestCore(t)
	dir := t.TempDir()
	original := filepath.Join(dir, "a.txt")
	writeFile(t, original, "content")

	renamed := filepath.Join(dir, "b.txt")
	mustFS(t, c, FSRequest{Op: "rename", Path: original, To: "b.txt"})
	if _, err := os.Stat(original); !os.IsNotExist(err) {
		t.Fatal("the old name should be gone after rename")
	}
	if data, err := os.ReadFile(renamed); err != nil || string(data) != "content" {
		t.Fatalf("renamed file = %q, %v", data, err)
	}
	if _, err := c.FS(SelfDevice, FSRequest{Op: "rename", Path: renamed, To: "../escape"}); err == nil {
		t.Fatal("renaming to a path should fail")
	}

	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	moved := mustFS(t, c, FSRequest{Op: "move", Path: renamed, To: sub})
	if moved.Path != filepath.Join(sub, "b.txt") {
		t.Fatalf("move path = %q", moved.Path)
	}
	if _, err := os.Stat(moved.Path); err != nil {
		t.Fatal(err)
	}

	copied := mustFS(t, c, FSRequest{Op: "copy", Path: moved.Path, To: dir})
	if copied.Path != filepath.Join(dir, "b.txt") {
		t.Fatalf("copy path = %q", copied.Path)
	}
	if data, err := os.ReadFile(copied.Path); err != nil || string(data) != "content" {
		t.Fatalf("copied file = %q, %v", data, err)
	}
	if _, err := c.FS(SelfDevice, FSRequest{Op: "copy", Path: sub, To: sub}); err == nil {
		t.Fatal("copying a folder into itself should fail")
	}
	if _, err := c.FS(SelfDevice, FSRequest{Op: "copy", Path: copied.Path, To: "relative"}); err == nil {
		t.Fatal("copying to a relative folder should fail")
	}

	mustFS(t, c, FSRequest{Op: "remove", Path: copied.Path})
	if _, err := os.Stat(copied.Path); !os.IsNotExist(err) {
		t.Fatal("the removed file should be gone")
	}
	if _, err := c.FS(SelfDevice, FSRequest{Op: "remove", Path: sub}); err == nil {
		t.Fatal("removing a non-empty folder should fail")
	}

	// replace swaps a file in a single step, like a program saving over it.
	target := filepath.Join(dir, "target.txt")
	writeFile(t, target, "old")
	replacement := filepath.Join(dir, "replacement.txt")
	writeFile(t, replacement, "new")
	mustFS(t, c, FSRequest{Op: "replace", Path: replacement, To: target})
	if data, _ := os.ReadFile(target); string(data) != "new" {
		t.Fatalf("replace left %q", data)
	}
	if _, err := c.FS(SelfDevice, FSRequest{Op: "replace", Path: target, To: "relative"}); err == nil {
		t.Fatal("replacing to a relative path should fail")
	}

	mustFS(t, c, FSRequest{Op: "purge", Path: sub})
	if _, err := os.Stat(sub); !os.IsNotExist(err) {
		t.Fatal("the purged folder should be gone")
	}
}

func TestFSUnknownAndSideOps(t *testing.T) {
	c := newTestCore(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "f.txt")
	writeFile(t, file, "x")

	if _, err := c.FS(SelfDevice, FSRequest{Op: "nonsense", Path: file}); err == nil {
		t.Fatal("an unknown operation should fail")
	}
	if _, err := c.FS(SelfDevice, FSRequest{Op: "send", Path: file}); err == nil {
		t.Fatal("send without a link should fail")
	}
	if _, err := c.FS(SelfDevice, FSRequest{Op: "recv", Path: file}); err == nil {
		t.Fatal("recv without a link should fail")
	}
	if _, err := c.FS(SelfDevice, FSRequest{Op: "share.create", To: ""}); err == nil {
		t.Fatal("creating a network folder without a name should fail")
	}
	if _, err := c.FS(SelfDevice, FSRequest{Op: "share.remove", Path: filepath.Join(dir, "none")}); err == nil {
		t.Fatal("removing a folder that is not shared should fail")
	}

	places := mustFS(t, c, FSRequest{Op: "places"})
	if len(places.Entries) == 0 {
		t.Fatal("places should list at least the home folder")
	}
	if places.Entries[0].Kind != "home" {
		t.Fatalf("first place = %+v", places.Entries[0])
	}
}

func TestFSSearch(t *testing.T) {
	c := newTestCore(t)
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "needle.txt"), "1")
	writeFile(t, filepath.Join(dir, "other.txt"), "2")
	writeFile(t, filepath.Join(dir, "sub", "haystack-needle.md"), "3")
	if err := os.Mkdir(filepath.Join(dir, ".hidden"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, ".hidden", "needle-secret"), "4")

	res := mustFS(t, c, FSRequest{Op: "search", Path: dir, To: "NEEDLE"})
	if res.Path != dir {
		t.Fatalf("search path = %q", res.Path)
	}
	var names []string
	for _, e := range res.Entries {
		names = append(names, e.Name)
	}
	if len(names) != 2 {
		t.Fatalf("search found %v, want two entries outside hidden folders", names)
	}
	if _, err := c.FS(SelfDevice, FSRequest{Op: "search", Path: dir, To: "  "}); err == nil {
		t.Fatal("searching for nothing should fail")
	}
}

// makeDocx writes a minimal Word document.
func makeDocx(t *testing.T, path string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, err := zw.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(w, `<?xml version="1.0"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>Hello</w:t></w:r></w:p><w:p><w:r><w:t>World</w:t></w:r></w:p></w:body></w:document>`)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestFSZipUnzipArchiveExtract(t *testing.T) {
	c := newTestCore(t)
	dir := t.TempDir()
	one := filepath.Join(dir, "one.txt")
	two := filepath.Join(dir, "two.txt")
	writeFile(t, one, "one")
	writeFile(t, two, "two")

	if _, err := c.FS(SelfDevice, FSRequest{Op: "zip", Path: dir}); err == nil {
		t.Fatal("packing nothing should fail")
	}
	packed := mustFS(t, c, FSRequest{Op: "zip", Path: dir, Paths: []string{one, two}})
	if !strings.HasSuffix(packed.Path, ".zip") {
		t.Fatalf("packed path = %q", packed.Path)
	}
	if _, err := os.Stat(packed.Path); err != nil {
		t.Fatal(err)
	}

	entries := mustFS(t, c, FSRequest{Op: "archive", Path: packed.Path})
	if len(entries.Entries) < 2 {
		t.Fatalf("archive entries = %+v", entries.Entries)
	}

	out := t.TempDir()
	unpacked := mustFS(t, c, FSRequest{Op: "unzip", Path: packed.Path, To: out})
	if info, err := os.Stat(unpacked.Path); err != nil || !info.IsDir() {
		t.Fatalf("unpacked folder: %v", err)
	}
	for _, name := range []string{"one.txt", "two.txt"} {
		if data, err := os.ReadFile(filepath.Join(unpacked.Path, name)); err != nil || string(data) != strings.TrimSuffix(name, ".txt") {
			t.Fatalf("%s = %q, %v", name, data, err)
		}
	}
	// Unpacking next to the archive picks a fresh name.
	again := mustFS(t, c, FSRequest{Op: "unzip", Path: packed.Path, To: out})
	if again.Path == unpacked.Path {
		t.Fatalf("second unpack reused %q", again.Path)
	}
	if _, err := c.FS(SelfDevice, FSRequest{Op: "unzip", Path: packed.Path, To: "relative"}); err == nil {
		t.Fatal("unpacking to a relative folder should fail")
	}

	docx := filepath.Join(dir, "note.docx")
	makeDocx(t, docx)
	extracted := mustFS(t, c, FSRequest{Op: "extract", Path: docx})
	if !strings.Contains(string(extracted.Data), "Hello") {
		t.Fatalf("extracted = %q", extracted.Data)
	}
	if _, err := c.FS(SelfDevice, FSRequest{Op: "extract", Path: one}); err == nil {
		t.Fatal("extracting a text file should fail")
	}
	if _, err := c.FS(SelfDevice, FSRequest{Op: "archive", Path: filepath.Join(dir, "missing.zip")}); err == nil {
		t.Fatal("listing a missing archive should fail")
	}
}

func TestFSArchiveTar(t *testing.T) {
	c := newTestCore(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "things.tar.gz")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	body := []byte("tar content")
	if err := tw.WriteHeader(&tar.Header{Name: "inner/file.txt", Mode: 0o644, Size: int64(len(body))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	res := mustFS(t, c, FSRequest{Op: "archive", Path: path})
	if len(res.Entries) != 1 || res.Entries[0].Name != "inner/file.txt" {
		t.Fatalf("tar entries = %+v", res.Entries)
	}

	out := t.TempDir()
	unpacked := mustFS(t, c, FSRequest{Op: "unzip", Path: path, To: out})
	if data, err := os.ReadFile(filepath.Join(unpacked.Path, "inner", "file.txt")); err != nil || string(data) != "tar content" {
		t.Fatalf("unpacked tar = %q, %v", data, err)
	}
}

func TestFSUIState(t *testing.T) {
	c := newTestCore(t)
	if got := string(c.UIState()); got != "{}" {
		t.Fatalf("default UI state = %q", got)
	}
	want := []byte(`{"tab":"files"}`)
	if err := c.SaveUIState(want); err != nil {
		t.Fatal(err)
	}
	if got := c.UIState(); !bytes.Equal(got, want) {
		t.Fatalf("UI state = %q", got)
	}
	if err := c.SaveUIState(make([]byte, 256*1024+1)); err == nil {
		t.Fatal("too much UI state should be refused")
	}
	if err := c.SaveUIState(nil); err != nil {
		t.Fatal(err)
	}
	if got := string(c.UIState()); got != "{}" {
		t.Fatalf("empty UI state = %q", got)
	}
}

func TestFSUploadAndReader(t *testing.T) {
	c := newTestCore(t)
	dir := t.TempDir()
	data := bytes.Repeat([]byte("abcdefgh"), 1000)
	if err := c.FSUpload(SelfDevice, dir, "up.bin", int64(len(data)), bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "up.bin"))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("uploaded file = %d bytes, %v", len(got), err)
	}
	if err := c.FSUpload(SelfDevice, filepath.Join(dir, "missing"), "x", 1, strings.NewReader("x")); err == nil {
		t.Fatal("uploading into a missing folder should fail")
	}

	r, entry, err := c.FSReader(SelfDevice, filepath.Join(dir, "up.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if entry.Size != int64(len(data)) {
		t.Fatalf("entry size = %d", entry.Size)
	}
	buf := make([]byte, 5)
	if n, err := r.Read(buf); err != nil || n != 5 || string(buf) != "abcde" {
		t.Fatalf("read = %q, %v", buf[:n], err)
	}
	if off, err := r.Seek(0, io.SeekStart); err != nil || off != 0 {
		t.Fatalf("seek start = %d, %v", off, err)
	}
	rest, err := io.ReadAll(r)
	if err != nil || !bytes.Equal(rest, data) {
		t.Fatalf("read all = %d bytes, %v", len(rest), err)
	}
	if _, err := r.Read(buf); err != io.EOF {
		t.Fatalf("read at end = %v", err)
	}
	if off, err := r.Seek(0, io.SeekEnd); err != nil || off != int64(len(data)) {
		t.Fatalf("seek end = %d, %v", off, err)
	}
	if _, err := r.Seek(-1, io.SeekStart); err == nil {
		t.Fatal("seeking before the start should fail")
	}
	if _, _, err := c.FSReader(SelfDevice, filepath.Join(dir, "missing")); err == nil {
		t.Fatal("opening a missing file should fail")
	}
	if _, _, err := c.FSReader(SelfDevice, dir); err == nil {
		t.Fatal("opening a folder should fail")
	}
}

func TestFSPasteLocal(t *testing.T) {
	c := newTestCore(t)
	src := t.TempDir()
	dst := t.TempDir()
	file := filepath.Join(src, "doc.txt")
	writeFile(t, file, "copied")

	// pasteOne is the part FSPaste runs in the background; calling it
	// directly keeps the test deterministic.
	c.pasteOne(SelfDevice, file, SelfDevice, dst, false, testDeviceID, "test-device")
	if data, err := os.ReadFile(filepath.Join(dst, "doc.txt")); err != nil || string(data) != "copied" {
		t.Fatalf("pasted file = %q, %v", data, err)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatal("copying must leave the source in place")
	}

	moved := filepath.Join(src, "moved.txt")
	writeFile(t, moved, "moved")
	c.pasteOne(SelfDevice, moved, SelfDevice, dst, true, testDeviceID, "test-device")
	if data, err := os.ReadFile(filepath.Join(dst, "moved.txt")); err != nil || string(data) != "moved" {
		t.Fatalf("moved file = %q, %v", data, err)
	}
	if _, err := os.Stat(moved); !os.IsNotExist(err) {
		t.Fatal("moving must remove the source")
	}

	if err := c.FSPaste(SelfDevice, nil, SelfDevice, dst, false); err == nil {
		t.Fatal("pasting nothing should fail")
	}
	if err := c.FSPaste(SelfDevice, []string{file}, "other", "", false); err == nil {
		t.Fatal("pasting without a folder should fail")
	}
	if err := c.FSPaste(SelfDevice, []string{file}, SelfDevice, filepath.Join(dst, "missing"), false); err == nil {
		t.Fatal("pasting into a missing folder should fail")
	}
}

func TestFSThumbnail(t *testing.T) {
	c := newTestCore(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "pic.png")
	img := image.NewRGBA(image.Rect(0, 0, 64, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 64; x++ {
			img.Set(x, y, color.RGBA{uint8(x * 4), uint8(y * 8), 128, 255})
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	f.Close()

	res := mustFS(t, c, FSRequest{Op: "thumb", Path: path, Length: 64})
	if len(res.Data) == 0 {
		t.Fatal("thumbnail is empty")
	}
	// The cache answers the second request without decoding again.
	again := mustFS(t, c, FSRequest{Op: "thumb", Path: path, Length: 64})
	if !bytes.Equal(again.Data, res.Data) {
		t.Fatal("thumbnail is not stable")
	}

	bad := filepath.Join(dir, "bad.png")
	writeFile(t, bad, "not an image")
	if _, err := c.FS(SelfDevice, FSRequest{Op: "thumb", Path: bad}); err == nil {
		t.Fatal("a broken picture should have no preview")
	}
	if _, err := c.FS(SelfDevice, FSRequest{Op: "thumb", Path: filepath.Join(dir, "missing")}); err == nil {
		t.Fatal("a missing picture should have no preview")
	}
}

func TestFSProperties(t *testing.T) {
	c := newTestCore(t)
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.txt"), "12345")
	writeFile(t, filepath.Join(dir, "b.txt"), "123")

	res := mustFS(t, c, FSRequest{Op: "props", Path: dir})
	if res.Entry == nil || !res.Entry.Dir {
		t.Fatalf("props entry = %+v", res.Entry)
	}
	if res.Count != 2 || res.Entry.Size != 8 {
		t.Fatalf("props count/size = %d/%d", res.Count, res.Entry.Size)
	}
	if res.Total == 0 && res.Free == 0 {
		t.Log("the disk space is unavailable on this file system")
	}

	file := mustFS(t, c, FSRequest{Op: "props", Path: filepath.Join(dir, "a.txt")})
	if file.Entry == nil || file.Entry.Size != 5 {
		t.Fatalf("file props = %+v", file.Entry)
	}
	if _, err := c.FS(SelfDevice, FSRequest{Op: "props", Path: filepath.Join(dir, "missing")}); err == nil {
		t.Fatal("props of a missing path should fail")
	}
}

func TestFSResponseRouting(t *testing.T) {
	c := newTestCore(t)
	answer := make(chan FSResult, 1)
	c.fsPending = map[string]chan FSResult{"req": answer}

	c.handleFSResponse(protocol.Packet{Body: []byte(`{"id":"req","path":"/tmp/x"}`)})
	select {
	case res := <-answer:
		if res.ID != "req" || res.Path != "/tmp/x" {
			t.Fatalf("routed result = %+v", res)
		}
	default:
		t.Fatal("the answer was not routed to its request")
	}

	// A malformed or unknown answer is dropped without blocking.
	c.handleFSResponse(protocol.Packet{Body: []byte(`not json`)})
	c.handleFSResponse(protocol.Packet{Body: []byte(`{"id":"unknown"}`)})
}

// A paste across devices goes through the fs.v1 batch client: reading from a
// peer and writing to one both keep a file larger than a batch intact.
func TestFSPasteAcrossDevices(t *testing.T) {
	a := newTestCoreID(t, "aaaaaaaa_aaaa_4aaa_aaaa_aaaaaaaaaaaa")
	b := newTestCoreID(t, "bbbbbbbb_bbbb_4bbb_bbbb_bbbbbbbbbbbb")
	pairCores(t, a, b)
	connectCores(t, a, b)

	content := bytes.Repeat([]byte("0123456789abcdef"), (3*fsChunk+123)/16+1)[:3*fsChunk+123]
	src := filepath.Join(t.TempDir(), "big.bin")
	if err := os.WriteFile(src, content, 0o600); err != nil {
		t.Fatal(err)
	}

	// Local to peer: the write side is batched.
	toPeer := t.TempDir()
	a.pasteOne(SelfDevice, src, b.Self().DeviceID, toPeer, false, testDeviceID, "test-device")
	got, err := os.ReadFile(filepath.Join(toPeer, "big.bin"))
	if err != nil || !bytes.Equal(got, content) {
		t.Fatalf("paste to peer = %d bytes, %v", len(got), err)
	}

	// Peer to local: the read side is batched.
	toSelf := t.TempDir()
	a.pasteOne(b.Self().DeviceID, src, SelfDevice, toSelf, false, testDeviceID, "test-device")
	got, err = os.ReadFile(filepath.Join(toSelf, "big.bin"))
	if err != nil || !bytes.Equal(got, content) {
		t.Fatalf("paste from peer = %d bytes, %v", len(got), err)
	}
}
