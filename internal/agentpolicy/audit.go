package agentpolicy

import (
	"github.com/charg3d/perekat/internal/audit"
)

// AuditEntry is one line of the agent audit journal. It is the journal's own
// entry type so the daemon, the CLI and the Agents page read one shape:
// ts, client, tool (the action), device, decision, reason, error, ms and an
// optional frame link, plus the hash-chain fields.
type AuditEntry = audit.Entry

// Audit is the broker's handle on the append-only, rotating JSONL journal.
type Audit struct {
	journal *audit.Journal
}

// OpenAudit opens (or creates) the audit log at path. The parent directory is
// created with 0700 and the file with 0600; an existing file keeps its mode.
func OpenAudit(path string) (*Audit, error) {
	j, err := audit.Open(path, audit.Options{})
	if err != nil {
		return nil, err
	}
	return &Audit{journal: j}, nil
}

// Path returns the log's location.
func (a *Audit) Path() string { return a.journal.Path() }

// Append writes one entry. Entries are never rewritten or removed.
func (a *Audit) Append(e AuditEntry) error { return a.journal.Append(e) }

// Read returns up to limit entries, skipping offset entries from the start.
// A limit of zero or less reads everything from offset.
func (a *Audit) Read(offset, limit int) ([]AuditEntry, error) { return a.journal.Read(offset, limit) }

// ReadQuery returns the entries matching q, oldest first.
func (a *Audit) ReadQuery(q audit.Query) ([]AuditEntry, error) { return a.journal.Query(q) }

// Verify checks the journal's hash chain and checkpoint.
func (a *Audit) Verify() (audit.Report, error) { return a.journal.Verify() }

// Close closes the log.
func (a *Audit) Close() error { return a.journal.Close() }

// sensitiveKeys are argument names whose values never reach the log.
var sensitiveKeys = map[string]bool{
	"token": true, "password": true, "passwd": true, "secret": true,
	"key": true, "apikey": true, "api_key": true, "authorization": true,
	"cookie": true, "credential": true, "private": true, "text": true,
	"content": true, "data": true,
}

// RedactArgs copies args with secret-looking values replaced. It is applied
// before anything is written to the audit log.
func RedactArgs(args map[string]string) map[string]string {
	if args == nil {
		return nil
	}
	out := make(map[string]string, len(args))
	for k, v := range args {
		lk := lower(k)
		if sensitiveKeys[lk] {
			out[k] = "[redacted]"
			continue
		}
		if len(v) > 200 {
			v = v[:200] + "…"
		}
		out[k] = v
	}
	return out
}

func lower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}
