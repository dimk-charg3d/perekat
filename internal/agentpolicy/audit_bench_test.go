package agentpolicy

import (
	"fmt"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/audit"
)

// benchAuditEntries is a journal of n entries with the mix a real one has:
// several tools, devices, decisions and reasons.
func benchAuditEntries(n int) []audit.Entry {
	tools := []string{"perekat_device_gesture", "perekat_fs_read", "perekat_fs_write", "perekat_screen", "perekat_compute_submit"}
	decisions := []string{"allow", "ask", "deny"}
	out := make([]audit.Entry, n)
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for i := range out {
		out[i] = audit.Entry{
			Time:     base.Add(time.Duration(i) * time.Minute),
			Client:   "agent-" + fmt.Sprint(i%7),
			Tool:     tools[i%len(tools)],
			Device:   "device-" + fmt.Sprint(i%3),
			Path:     fmt.Sprintf("/home/user/project/file-%d.go", i),
			Decision: decisions[i%len(decisions)],
			Reason:   "the profile allows this action on a paired device",
		}
	}
	return out
}

// BenchmarkQueryMatch measures matching one entry against a filter, the inner
// loop of every audit search.
func BenchmarkQueryMatch(b *testing.B) {
	entries := benchAuditEntries(1024)
	queries := map[string]audit.Query{
		"empty":    {},
		"device":   {Device: "device-1"},
		"decision": {Decision: "deny"},
		"text":     {Text: "project"},
		"time":     {Since: time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC), Until: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)},
	}
	for name, q := range queries {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				_ = q.Match(entries[i%len(entries)])
			}
		})
	}
}

// BenchmarkAuditQuery measures a full search over a journal on disk: the file
// is read, every line decoded and filtered.
func BenchmarkAuditQuery(b *testing.B) {
	a, err := OpenAudit(b.TempDir() + "/mcp.jsonl")
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { a.Close() })
	for _, e := range benchAuditEntries(2000) {
		if err := a.Append(e); err != nil {
			b.Fatal(err)
		}
	}
	queries := map[string]audit.Query{
		"limit":     {Limit: 50},
		"device":    {Device: "device-2", Limit: 50},
		"text":      {Text: "project", Limit: 50},
		"decision":  {Decision: "ask", Limit: 50},
		"no-filter": {},
	}
	for name, q := range queries {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				if _, err := a.ReadQuery(q); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkRedactArgs measures the copy that runs before every audit line is
// written.
func BenchmarkRedactArgs(b *testing.B) {
	args := map[string]string{
		"device": "tablet", "path": "/home/user/project/main.go",
		"text": "hello", "token": "sekrit", "command": "go build ./...",
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		_ = RedactArgs(args)
	}
}
