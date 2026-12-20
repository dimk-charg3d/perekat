package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/audit"
)

// writeAuditFixture writes four entries with distinct agent, device, action
// and decision values and returns the journal path.
func writeAuditFixture(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agent_audit.jsonl")
	j, err := audit.Open(path, audit.Options{MaxBytes: -1})
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	entries := []audit.Entry{
		{Time: base, Client: "claude-code", Tool: "device_tap", Device: "tablet", Decision: "allow", Reason: "approved by a person", Frame: "f1", MS: 12},
		{Time: base.Add(time.Minute), Client: "cursor", Tool: "fs_read", Device: "phone", Decision: "deny", Reason: "path is outside the allowed roots"},
		{Time: base.Add(2 * time.Minute), Client: "claude-code", Tool: "fs_write", Device: "tablet", Decision: "deny", Error: "disk full"},
		{Time: base.Add(3 * time.Minute), Client: "opencode", Tool: "device_screen", Device: "phone", Decision: "allow"},
	}
	for _, e := range entries {
		if err := j.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func runAudit(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := auditCommandTo(args, &out)
	return out.String(), err
}

func TestAuditCLITail(t *testing.T) {
	path := writeAuditFixture(t)

	out, err := runAudit(t, "tail", "--file", path, "-n", "2", "--json")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 {
		t.Fatalf("lines = %d: %q", len(lines), out)
	}
	var last audit.Entry
	if err := json.Unmarshal([]byte(lines[1]), &last); err != nil {
		t.Fatal(err)
	}
	if last.Tool != "device_screen" {
		t.Fatalf("last = %+v", last)
	}

	table, err := runAudit(t, "tail", "--file", path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(table, "DECISION") || !strings.Contains(table, "device_tap") {
		t.Fatalf("table = %q", table)
	}
}

func TestAuditCLISearchFilters(t *testing.T) {
	path := writeAuditFixture(t)
	cases := []struct {
		name string
		args []string
		want int
	}{
		{"agent and decision", []string{"--agent", "CLAUDE", "--decision", "deny"}, 1},
		{"device", []string{"--device", "phone"}, 2},
		{"action", []string{"--action", "device_"}, 2},
		{"text", []string{"--text", "outside"}, 1},
		{"time", []string{"--since", "2026-12-20T10:01:00Z", "--until", "2026-12-20T10:02:00Z"}, 2},
		{"none", []string{"--agent", "nobody"}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"search", "--file", path, "--json"}, tc.args...)
			out, err := runAudit(t, args...)
			if err != nil {
				t.Fatal(err)
			}
			got := 0
			for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
				if line != "" {
					got++
				}
			}
			if got != tc.want {
				t.Fatalf("got %d entries, want %d: %q", got, tc.want, out)
			}
		})
	}

	out, err := runAudit(t, "search", "--file", path, "--limit", "1", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(strings.TrimSpace(out), "\n") + 1; n != 1 {
		t.Fatalf("limit = %d lines", n)
	}
}

func TestAuditCLIExport(t *testing.T) {
	path := writeAuditFixture(t)

	csvOut, err := runAudit(t, "export", "--file", path, "--format", "csv")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(csvOut, "ts,seq,client") || strings.Count(csvOut, "\n") != 5 {
		t.Fatalf("csv = %q", csvOut)
	}

	jsonOut, err := runAudit(t, "export", "--file", path, "--format", "json", "--decision", "allow")
	if err != nil {
		t.Fatal(err)
	}
	var arr []audit.Entry
	if err := json.Unmarshal([]byte(jsonOut), &arr); err != nil {
		t.Fatal(err)
	}
	if len(arr) != 2 {
		t.Fatalf("allowed = %d entries", len(arr))
	}

	target := filepath.Join(t.TempDir(), "report.jsonl")
	if _, err := runAudit(t, "export", "--file", path, "-o", target); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("export mode = %o", info.Mode().Perm())
	}
	data, _ := os.ReadFile(target)
	if strings.Count(string(data), "\n") != 4 {
		t.Fatalf("export = %q", data)
	}

	if _, err := runAudit(t, "export", "--file", path, "--format", "xml"); err == nil {
		t.Fatal("unknown format accepted")
	}
}

func TestAuditCLIVerify(t *testing.T) {
	path := writeAuditFixture(t)
	out, err := runAudit(t, "verify", "--file", path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "integrity: OK") {
		t.Fatalf("out = %q", out)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(data), `"decision":"allow"`, `"decision":"deny"`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err = runAudit(t, "verify", "--file", path)
	if err == nil {
		t.Fatal("tampering was not reported")
	}
	if !strings.Contains(out, "integrity: FAILED") || !strings.Contains(out, "bad_hash") {
		t.Fatalf("out = %q", out)
	}

	jsonOut, err := runAudit(t, "verify", "--file", path, "--json")
	if err == nil {
		t.Fatal("tampering was not reported in JSON mode")
	}
	var rep audit.Report
	if err := json.Unmarshal([]byte(jsonOut), &rep); err != nil {
		t.Fatal(err)
	}
	if rep.OK || len(rep.Problems) == 0 {
		t.Fatalf("report = %+v", rep)
	}
}

func TestAuditCLIDefaultPath(t *testing.T) {
	config := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", config)
	dir := filepath.Join(config, "perekat")
	path := filepath.Join(dir, "agent_audit.jsonl")

	j, err := audit.Open(path, audit.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Append(audit.Entry{Tool: "from_default", Decision: "allow"}); err != nil {
		t.Fatal(err)
	}
	j.Close()

	out, err := runAudit(t, "tail", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "from_default") {
		t.Fatalf("out = %q", out)
	}
}

func TestAuditCLIErrors(t *testing.T) {
	path := writeAuditFixture(t)
	if _, err := runAudit(t, "tail", "--file", path, "--since", "nonsense"); err == nil {
		t.Fatal("bad time accepted")
	}
	if _, err := runAudit(t, "nope"); err == nil {
		t.Fatal("unknown command accepted")
	}
	if _, err := runAudit(t); err == nil {
		t.Fatal("no command accepted")
	}
	if _, err := runAudit(t, "tail", "--file", path, "extra"); err == nil {
		t.Fatal("extra argument accepted")
	}
}

func TestParseAuditTime(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	got, err := parseAuditTime("24h", now, true)
	if err != nil || !got.Equal(now.Add(-24*time.Hour)) {
		t.Fatalf("24h = %v, %v", got, err)
	}
	got, err = parseAuditTime("7d", now, true)
	if err != nil || !got.Equal(now.AddDate(0, 0, -7)) {
		t.Fatalf("7d = %v, %v", got, err)
	}
	if _, err := parseAuditTime("24h", now, false); err == nil {
		t.Fatal("a relative --until was accepted")
	}
	got, err = parseAuditTime("2026-12-20", now, false)
	if err != nil || got.Day() != 20 {
		t.Fatalf("date = %v, %v", got, err)
	}
}
