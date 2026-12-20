package agentpolicy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAuditAppendAndRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit", "agent_audit.jsonl")
	a, err := OpenAudit(path)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("mode = %o, want 600", perm)
	}

	for _, tool := range []string{"t1", "t2", "t3"} {
		if err := a.Append(AuditEntry{Tool: tool, Decision: "allow"}); err != nil {
			t.Fatal(err)
		}
	}
	all, err := a.Read(0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 || all[0].Tool != "t1" || all[2].Tool != "t3" {
		t.Fatalf("entries = %+v", all)
	}
	if all[0].Time.IsZero() {
		t.Fatal("time was not filled in")
	}

	page, err := a.Read(1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 1 || page[0].Tool != "t2" {
		t.Fatalf("page = %+v", page)
	}

	// Append-only: reopening keeps earlier lines.
	a.Close()
	b, err := OpenAudit(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := b.Append(AuditEntry{Tool: "t4"}); err != nil {
		t.Fatal(err)
	}
	all, _ = b.Read(0, 0)
	if len(all) != 4 {
		t.Fatalf("after reopen = %d entries", len(all))
	}
}

func TestAuditReadEmpty(t *testing.T) {
	a, err := OpenAudit(filepath.Join(t.TempDir(), "empty.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	got, err := a.Read(0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("got %+v", got)
	}
}

func TestRedactArgs(t *testing.T) {
	in := map[string]string{
		"path":  "/tmp/a",
		"Token": "s3cret",
		"text":  "copied secret",
		"long":  strings.Repeat("x", 500),
	}
	out := RedactArgs(in)
	if out["Token"] != "[redacted]" || out["text"] != "[redacted]" {
		t.Fatalf("out = %+v", out)
	}
	if out["path"] != "/tmp/a" {
		t.Fatalf("path = %q", out["path"])
	}
	if len(out["long"]) > 210 || !strings.HasSuffix(out["long"], "…") {
		t.Fatalf("long value not truncated: %d", len(out["long"]))
	}
	if in["Token"] != "s3cret" {
		t.Fatal("input was mutated")
	}
}

func TestAuditAppendAfterClose(t *testing.T) {
	a, err := OpenAudit(filepath.Join(t.TempDir(), "a.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	a.Close()
	if err := a.Append(AuditEntry{Tool: "x"}); err == nil {
		t.Fatal("append after close succeeded")
	}
}
