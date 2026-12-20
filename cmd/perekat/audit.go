package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/charg3d/perekat/internal/audit"
	"github.com/charg3d/perekat/internal/identity"
)

const auditUsage = `usage:
  perekat audit tail   [-n 20] [--json] [filters]
  perekat audit search [--limit N] [--json] [filters]
  perekat audit export [--format jsonl|json|csv] [-o path] [filters]
  perekat audit verify [--json]

filters:
  --agent NAME      client or agent name (substring, case-insensitive)
  --device ID       device id or name (substring)
  --action NAME     tool or action name (substring)
  --decision D      allow, ask or deny (exact)
  --since TIME      RFC3339, YYYY-MM-DD, or an age such as 24h or 7d
  --until TIME      RFC3339 or YYYY-MM-DD
  --text WORDS      free text over every field

The journal is <config>/perekat/agent_audit.jsonl; --file points elsewhere.`

// auditCommand dispatches "perekat audit". It is wired into main.go's switch
// by the coordinator; see the report.
func auditCommand(args []string) error {
	return auditCommandTo(args, os.Stdout)
}

// auditCommandTo is auditCommand with an explicit output, for tests.
func auditCommandTo(args []string, out io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: perekat audit <tail|search|export|verify>\n%s", auditUsage)
	}
	switch args[0] {
	case "tail":
		return auditTail(args[1:], out)
	case "search":
		return auditSearch(args[1:], out)
	case "export":
		return auditExport(args[1:], out)
	case "verify":
		return auditVerify(args[1:], out)
	}
	return fmt.Errorf("unknown audit command %q (want tail, search, export or verify)", args[0])
}

// auditFilter holds the flags every subcommand shares.
type auditFilter struct {
	file     string
	agent    string
	device   string
	action   string
	decision string
	since    string
	until    string
	text     string
}

func (f *auditFilter) bind(fs *flag.FlagSet) {
	fs.StringVar(&f.file, "file", "", "journal file (default: <config>/perekat/agent_audit.jsonl)")
	fs.StringVar(&f.agent, "agent", "", "client or agent name (substring)")
	fs.StringVar(&f.device, "device", "", "device id or name (substring)")
	fs.StringVar(&f.action, "action", "", "tool or action name (substring)")
	fs.StringVar(&f.decision, "decision", "", "allow, ask or deny")
	fs.StringVar(&f.since, "since", "", "start time")
	fs.StringVar(&f.until, "until", "", "end time")
	fs.StringVar(&f.text, "text", "", "free text")
}

// path is the journal's active file.
func (f *auditFilter) path() (string, error) {
	if f.file != "" {
		return f.file, nil
	}
	dir, err := identity.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "agent_audit.jsonl"), nil
}

// query turns the flags into a journal query.
func (f *auditFilter) query(now time.Time) (audit.Query, error) {
	q := audit.Query{Agent: f.agent, Device: f.device, Action: f.action, Decision: f.decision, Text: f.text}
	var err error
	if q.Since, err = parseAuditTime(f.since, now, true); err != nil {
		return q, fmt.Errorf("--since: %w", err)
	}
	if q.Until, err = parseAuditTime(f.until, now, false); err != nil {
		return q, fmt.Errorf("--until: %w", err)
	}
	return q, nil
}

// parseAuditTime reads an absolute time or, when relative is allowed, an age
// such as 24h or 7d counted back from now.
func parseAuditTime(s string, now time.Time, relative bool) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	if relative {
		if d, err := time.ParseDuration(s); err == nil {
			return now.Add(-d), nil
		}
		if days, ok := strings.CutSuffix(s, "d"); ok {
			if n, err := strconv.Atoi(days); err == nil && n > 0 {
				return now.AddDate(0, 0, -n), nil
			}
		}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("cannot read %q as a time (want RFC3339, YYYY-MM-DD or an age like 24h)", s)
}

// openAuditFilter opens the journal read-only and builds the query.
func openAuditFilter(f *auditFilter) (*audit.Journal, audit.Query, error) {
	path, err := f.path()
	if err != nil {
		return nil, audit.Query{}, err
	}
	j, err := audit.OpenReader(path, audit.Options{})
	if err != nil {
		return nil, audit.Query{}, err
	}
	q, err := f.query(time.Now())
	if err != nil {
		return nil, q, err
	}
	return j, q, nil
}

// newAuditFlags is a quiet flag set: errors are returned, not printed.
func newAuditFlags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

func auditTail(args []string, out io.Writer) error {
	f := &auditFilter{}
	fs := newAuditFlags("audit tail")
	n := fs.Int("n", 20, "how many recent entries")
	asJSON := fs.Bool("json", false, "one JSON object per line")
	f.bind(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("audit tail: unexpected argument %q", fs.Arg(0))
	}
	j, q, err := openAuditFilter(f)
	if err != nil {
		return err
	}
	entries, err := j.Query(q)
	if err != nil {
		return err
	}
	if *n > 0 && len(entries) > *n {
		entries = entries[len(entries)-*n:]
	}
	return writeAuditEntries(out, entries, *asJSON)
}

func auditSearch(args []string, out io.Writer) error {
	f := &auditFilter{}
	fs := newAuditFlags("audit search")
	limit := fs.Int("limit", 0, "stop after this many matches (0 means all)")
	asJSON := fs.Bool("json", false, "one JSON object per line")
	f.bind(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("audit search: unexpected argument %q", fs.Arg(0))
	}
	j, q, err := openAuditFilter(f)
	if err != nil {
		return err
	}
	q.Limit = *limit
	entries, err := j.Query(q)
	if err != nil {
		return err
	}
	return writeAuditEntries(out, entries, *asJSON)
}

func auditExport(args []string, out io.Writer) error {
	f := &auditFilter{}
	fs := newAuditFlags("audit export")
	format := fs.String("format", "jsonl", "jsonl, json or csv")
	output := fs.String("o", "", "write to this file instead of stdout")
	limit := fs.Int("limit", 0, "stop after this many matches (0 means all)")
	f.bind(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("audit export: unexpected argument %q", fs.Arg(0))
	}
	shape, err := audit.ParseFormat(*format)
	if err != nil {
		return err
	}
	j, q, err := openAuditFilter(f)
	if err != nil {
		return err
	}
	q.Limit = *limit
	entries, err := j.Query(q)
	if err != nil {
		return err
	}
	w := out
	if *output != "" {
		file, err := os.OpenFile(*output, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		defer file.Close()
		w = file
	}
	return audit.Export(w, entries, shape)
}

func auditVerify(args []string, out io.Writer) error {
	f := &auditFilter{}
	fs := newAuditFlags("audit verify")
	asJSON := fs.Bool("json", false, "print the report as JSON")
	f.bind(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("audit verify: unexpected argument %q", fs.Arg(0))
	}
	path, err := f.path()
	if err != nil {
		return err
	}
	j, err := audit.OpenReader(path, audit.Options{})
	if err != nil {
		return err
	}
	rep, err := j.Verify()
	if err != nil {
		return err
	}
	if *asJSON {
		if err := json.NewEncoder(out).Encode(rep); err != nil {
			return err
		}
	} else {
		fmt.Fprintf(out, "journal: %s\nfiles: %d, entries: %d (hashed %d, legacy %d)\n", path, rep.Files, rep.Entries, rep.Hashed, rep.Legacy)
		fmt.Fprintf(out, "chain: seq %d..%d, last hash %s\n", rep.FirstSeq, rep.LastSeq, auditShortHash(rep.LastHash))
		switch {
		case rep.OK:
			fmt.Fprintln(out, "integrity: OK")
		default:
			fmt.Fprintln(out, "integrity: FAILED")
		}
		if rep.Torn {
			fmt.Fprintln(out, "note: the last line is half-written (a crash), not counted as tampering")
		}
		if rep.Behind {
			fmt.Fprintln(out, "note: the checkpoint is older than the last entry (a crash before it was updated)")
		}
		for _, p := range rep.Problems {
			fmt.Fprintln(out, "  ", p.String())
		}
	}
	if !rep.OK {
		return fmt.Errorf("audit: integrity check failed (%d problem(s))", len(rep.Problems))
	}
	return nil
}

func auditShortHash(h string) string {
	if len(h) > 12 {
		return h[:12] + "…"
	}
	return h
}

// writeAuditEntries prints entries as JSON lines or as a table.
func writeAuditEntries(out io.Writer, entries []audit.Entry, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		for _, e := range entries {
			if err := enc.Encode(e); err != nil {
				return err
			}
		}
		return nil
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "TIME\tDECISION\tACTION\tDEVICE\tCLIENT\tMS\tREASON")
	for _, e := range entries {
		reason := e.Reason
		if reason == "" {
			reason = e.Error
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%d\t%s\n",
			e.Time.Local().Format("2006-01-02 15:04:05"), e.Decision, e.Tool, e.Device, e.Client, e.MS, reason)
	}
	return w.Flush()
}
