package audit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func openTest(t *testing.T, path string, opts Options) *Journal {
	t.Helper()
	j, err := Open(path, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { j.Close() })
	return j
}

func appendN(t *testing.T, j *Journal, n int) []Entry {
	t.Helper()
	out := make([]Entry, 0, n)
	for i := 1; i <= n; i++ {
		e := Entry{
			Time:     time.Date(2026, 12, 20, 10, i, 0, 0, time.UTC),
			Client:   "claude-code",
			Tool:     "fs_read",
			Device:   "tablet",
			Decision: "allow",
			Reason:   fmt.Sprintf("entry %d", i),
		}
		if err := j.Append(e); err != nil {
			t.Fatal(err)
		}
		all, err := j.Read(0, 0)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, all[len(all)-1])
	}
	return out
}

func TestAppendReadAndChain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit", "agent_audit.jsonl")
	j := openTest(t, path, Options{})

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("mode = %o, want 600", perm)
	}
	if dir, _ := os.Stat(filepath.Dir(path)); dir.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode = %o, want 700", dir.Mode().Perm())
	}

	appended := appendN(t, j, 3)
	if appended[0].Seq != 1 || appended[1].Prev != appended[0].Hash || appended[2].Seq != 3 {
		t.Fatalf("chain = %+v", appended)
	}
	if appended[0].Time.IsZero() || appended[0].Hash == "" {
		t.Fatalf("time or hash missing: %+v", appended[0])
	}

	all, err := j.Read(0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 || all[0].Tool != "fs_read" || all[2].Seq != 3 {
		t.Fatalf("entries = %+v", all)
	}
	page, err := j.Read(1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 1 || page[0].Seq != 2 {
		t.Fatalf("page = %+v", page)
	}

	rep, err := j.Verify()
	if err != nil {
		t.Fatal(err)
	}
	if !rep.OK || rep.Hashed != 3 || rep.LastSeq != 3 {
		t.Fatalf("report = %+v", rep)
	}
}

func TestReopenContinuesChain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.jsonl")
	j := openTest(t, path, Options{})
	appendN(t, j, 2)
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}

	k := openTest(t, path, Options{})
	got := appendN(t, k, 1)
	if got[0].Seq != 3 || got[0].Prev == "" {
		t.Fatalf("after reopen = %+v", got)
	}
	rep, _ := k.Verify()
	if !rep.OK || rep.LastSeq != 3 {
		t.Fatalf("report = %+v", rep)
	}
}

func TestRotationBySize(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agent_audit.jsonl")
	j := openTest(t, path, Options{MaxBytes: 1})

	appendN(t, j, 5)
	archives, err := j.archiveFiles()
	if err != nil {
		t.Fatal(err)
	}
	if len(archives) != 4 {
		t.Fatalf("archives = %v", archives)
	}
	for _, a := range archives {
		if !strings.HasPrefix(filepath.Base(a), "agent_audit-202612") {
			t.Fatalf("archive name = %s", a)
		}
	}
	all, err := j.Read(0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 5 {
		t.Fatalf("entries across segments = %d, want 5", len(all))
	}
	for i, e := range all {
		if e.Seq != uint64(i+1) {
			t.Fatalf("entry %d has seq %d", i, e.Seq)
		}
	}
	rep, _ := j.Verify()
	if !rep.OK || rep.Hashed != 5 || rep.Files != 5 {
		t.Fatalf("report = %+v problems=%v", rep, rep.Problems)
	}
}

func TestRotationByMonth(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agent_audit.jsonl")
	j := openTest(t, path, Options{MaxBytes: -1})

	dec := time.Date(2026, 12, 31, 23, 59, 0, 0, time.UTC)
	jan := dec.Add(2 * time.Minute)
	if err := j.Append(Entry{Time: dec, Tool: "a", Decision: "allow"}); err != nil {
		t.Fatal(err)
	}
	if err := j.Append(Entry{Time: dec.Add(time.Second), Tool: "b", Decision: "allow"}); err != nil {
		t.Fatal(err)
	}
	if err := j.Append(Entry{Time: jan, Tool: "c", Decision: "deny"}); err != nil {
		t.Fatal(err)
	}
	archives, _ := j.archiveFiles()
	if len(archives) != 1 || filepath.Base(archives[0]) != "agent_audit-202612.jsonl" {
		t.Fatalf("archives = %v", archives)
	}
	all, _ := j.Read(0, 0)
	if len(all) != 3 || all[2].Tool != "c" || all[2].Prev != all[1].Hash {
		t.Fatalf("entries = %+v", all)
	}
	rep, _ := j.Verify()
	if !rep.OK {
		t.Fatalf("problems = %v", rep.Problems)
	}
}

func TestQueryFilters(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.jsonl")
	j := openTest(t, path, Options{MaxBytes: -1})

	base := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	entries := []Entry{
		{Time: base, Client: "claude-code", Tool: "device_tap", Device: "tablet", Decision: "allow", Frame: "f7"},
		{Time: base.Add(time.Minute), Client: "cursor", Tool: "fs_read", Device: "phone", Decision: "deny", Reason: "outside roots"},
		{Time: base.Add(2 * time.Minute), Client: "claude-code", Tool: "fs_write", Device: "tablet", Decision: "deny", Error: "disk full"},
		{Time: base.Add(3 * time.Minute), Client: "opencode", Tool: "device_screen", Device: "phone", Decision: "allow"},
	}
	for _, e := range entries {
		if err := j.Append(e); err != nil {
			t.Fatal(err)
		}
	}

	cases := []struct {
		name string
		q    Query
		want int
	}{
		{"all", Query{}, 4},
		{"agent part", Query{Agent: "CLAUDE"}, 2},
		{"device", Query{Device: "phone"}, 2},
		{"action", Query{Action: "device_"}, 2},
		{"decision", Query{Decision: "DENY"}, 2},
		{"since", Query{Since: base.Add(2 * time.Minute)}, 2},
		{"until", Query{Until: base.Add(time.Minute)}, 2},
		{"range", Query{Since: base.Add(time.Minute), Until: base.Add(2 * time.Minute)}, 2},
		{"text reason", Query{Text: "outside"}, 1},
		{"text error", Query{Text: "disk full"}, 1},
		{"text frame", Query{Text: "f7"}, 1},
		{"agent and decision", Query{Agent: "claude", Decision: "deny"}, 1},
		{"offset", Query{Offset: 1, Limit: 2}, 2},
		{"no match", Query{Agent: "nobody"}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := j.Query(tc.q)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != tc.want {
				t.Fatalf("got %d entries, want %d: %+v", len(got), tc.want, got)
			}
		})
	}

	page, _ := j.Query(Query{Offset: 1, Limit: 2})
	if len(page) != 2 || page[0].Tool != "fs_read" || page[1].Tool != "fs_write" {
		t.Fatalf("page = %+v", page)
	}
	if !(Query{}).Empty() || (Query{Agent: "x"}).Empty() {
		t.Fatal("Empty is wrong")
	}
}

func TestExport(t *testing.T) {
	entries := []Entry{
		{Time: time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC), Seq: 1, Client: "a", Tool: "tap", Decision: "allow", Hash: "h1"},
		{Time: time.Date(2026, 12, 20, 10, 1, 0, 0, time.UTC), Seq: 2, Client: "b", Tool: "read", Decision: "deny", Reason: "no", Hash: "h2"},
	}
	var jsonl bytes.Buffer
	if err := Export(&jsonl, entries, FormatJSONL); err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(jsonl.String(), "\n"); lines != 2 {
		t.Fatalf("jsonl lines = %d", lines)
	}

	var arr bytes.Buffer
	if err := Export(&arr, entries, FormatJSON); err != nil {
		t.Fatal(err)
	}
	var back []Entry
	if err := json.Unmarshal(arr.Bytes(), &back); err != nil {
		t.Fatal(err)
	}
	if len(back) != 2 || back[1].Reason != "no" {
		t.Fatalf("json = %+v", back)
	}

	var csvOut bytes.Buffer
	if err := Export(&csvOut, entries, FormatCSV); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(csvOut.String(), "ts,seq,client") || strings.Count(csvOut.String(), "\n") != 3 {
		t.Fatalf("csv = %q", csvOut.String())
	}

	var empty bytes.Buffer
	if err := Export(&empty, nil, FormatJSON); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(empty.String()) != "[]" {
		t.Fatalf("empty json = %q", empty.String())
	}

	if _, err := ParseFormat("xml"); err == nil {
		t.Fatal("unknown format accepted")
	}
	if f, _ := ParseFormat(""); f != FormatJSONL {
		t.Fatalf("default = %q", f)
	}
	if err := Export(&bytes.Buffer{}, entries, Format("xml")); err == nil {
		t.Fatal("Export accepted an unknown format")
	}
}

func TestVerifyDetectsEdit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.jsonl")
	j := openTest(t, path, Options{})
	appendN(t, j, 3)
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	tampered := strings.Replace(string(data), `"decision":"allow"`, `"decision":"deny"`, 1)
	if tampered == string(data) {
		t.Fatal("nothing was changed by the test")
	}
	if err := os.WriteFile(path, []byte(tampered), 0o600); err != nil {
		t.Fatal(err)
	}

	k := openTest(t, path, Options{})
	rep, err := k.Verify()
	if err != nil {
		t.Fatal(err)
	}
	if rep.OK || !hasKind(rep.Problems, "bad_hash") {
		t.Fatalf("problems = %v", rep.Problems)
	}
}

func TestVerifyDetectsDeletedSegment(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agent_audit.jsonl")
	j := openTest(t, path, Options{MaxBytes: 1})
	appendN(t, j, 5)
	archives, _ := j.archiveFiles()
	if len(archives) < 3 {
		t.Fatalf("not enough archives: %v", archives)
	}
	if err := os.Remove(archives[1]); err != nil {
		t.Fatal(err)
	}
	rep, err := j.Verify()
	if err != nil {
		t.Fatal(err)
	}
	if rep.OK {
		t.Fatal("a deleted segment was not noticed")
	}
	if !hasKind(rep.Problems, "bad_seq") && !hasKind(rep.Problems, "bad_prev") {
		t.Fatalf("problems = %v", rep.Problems)
	}
}

func TestVerifyDetectsTruncatedTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.jsonl")
	j := openTest(t, path, Options{})
	appendN(t, j, 4)
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	cut := strings.Join(lines[:len(lines)-2], "\n") + "\n"
	if err := os.WriteFile(path, []byte(cut), 0o600); err != nil {
		t.Fatal(err)
	}

	k := openTest(t, path, Options{})
	rep, err := k.Verify()
	if err != nil {
		t.Fatal(err)
	}
	if rep.OK || !hasKind(rep.Problems, "head_missing") {
		t.Fatalf("problems = %v head=%+v", rep.Problems, rep.Head)
	}
}

func TestVerifyToleratesTornTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.jsonl")
	j := openTest(t, path, Options{})
	appendN(t, j, 2)

	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"ts":"2026-12-20T10:00:00Z","tool":"half`); err != nil {
		t.Fatal(err)
	}
	f.Close()

	all, err := j.Read(0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("entries = %d, want 2", len(all))
	}
	rep, err := j.Verify()
	if err != nil {
		t.Fatal(err)
	}
	if !rep.OK || !rep.Torn {
		t.Fatalf("report = %+v", rep)
	}
}

func TestVerifyFlagsCorruptMiddleLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.jsonl")
	j := openTest(t, path, Options{})
	appendN(t, j, 3)
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	lines[1] = `{"broken":`
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	k := openTest(t, path, Options{})
	rep, err := k.Verify()
	if err != nil {
		t.Fatal(err)
	}
	if rep.OK || rep.Torn || !hasKind(rep.Problems, "bad_json") {
		t.Fatalf("report = %+v", rep)
	}
}

func TestLegacyLinesAreSkipped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.jsonl")
	legacy := `{"ts":"2026-12-19T10:00:00Z","tool":"old","decision":"allow"}` + "\n"
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	j := openTest(t, path, Options{})
	got := appendN(t, j, 2)
	if got[0].Seq != 1 || got[0].Prev != "" {
		t.Fatalf("first chained entry = %+v", got[0])
	}
	rep, err := j.Verify()
	if err != nil {
		t.Fatal(err)
	}
	if !rep.OK || rep.Legacy != 1 || rep.Hashed != 2 {
		t.Fatalf("report = %+v", rep)
	}
}

func TestConcurrentAppend(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.jsonl")
	j := openTest(t, path, Options{MaxBytes: 2048})

	const writers, per = 8, 25
	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < per; i++ {
				if err := j.Append(Entry{Tool: fmt.Sprintf("w%d-%d", w, i), Decision: "allow"}); err != nil {
					t.Error(err)
					return
				}
			}
		}(w)
	}
	wg.Wait()

	all, err := j.Read(0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != writers*per {
		t.Fatalf("entries = %d, want %d", len(all), writers*per)
	}
	for i, e := range all {
		if e.Seq != uint64(i+1) {
			t.Fatalf("entry %d has seq %d", i, e.Seq)
		}
	}
	rep, err := j.Verify()
	if err != nil {
		t.Fatal(err)
	}
	if !rep.OK {
		t.Fatalf("problems = %v", rep.Problems)
	}
}

func TestAppendAfterClose(t *testing.T) {
	j, err := Open(filepath.Join(t.TempDir(), "a.jsonl"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	j.Close()
	if err := j.Append(Entry{Tool: "x"}); err == nil {
		t.Fatal("append after close succeeded")
	}
}

func TestParseArchive(t *testing.T) {
	j := &Journal{base: "agent_audit"}
	cases := map[string]bool{
		"agent_audit-202612.jsonl":   true,
		"agent_audit-202612-2.jsonl": true,
		"agent_audit.jsonl":          false,
		"agent_audit-notes.jsonl":    false,
		"agent_audit-202612-1.jsonl": false,
		"other-202612.jsonl":         false,
		"agent_audit.head.json":      false,
	}
	for name, want := range cases {
		if _, _, ok := j.parseArchive(name); ok != want {
			t.Fatalf("parseArchive(%q) = %v, want %v", name, ok, want)
		}
	}
}

func hasKind(problems []Problem, kind string) bool {
	for _, p := range problems {
		if p.Kind == kind {
			return true
		}
	}
	return false
}
