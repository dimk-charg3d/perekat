package audit

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
)

// Format is an export shape.
type Format string

const (
	// FormatJSONL is one entry per line, the journal's own format.
	FormatJSONL Format = "jsonl"
	// FormatJSON is one array of entries.
	FormatJSON Format = "json"
	// FormatCSV is a spreadsheet-friendly table with a header row.
	FormatCSV Format = "csv"
)

// ParseFormat reads a format name; the empty string means JSONL.
func ParseFormat(s string) (Format, error) {
	switch f := Format(s); f {
	case "":
		return FormatJSONL, nil
	case FormatJSONL, FormatJSON, FormatCSV:
		return f, nil
	}
	return "", fmt.Errorf("unknown format %q (want jsonl, json or csv)", s)
}

// Export writes entries in the given shape.
func Export(w io.Writer, entries []Entry, format Format) error {
	if entries == nil {
		entries = []Entry{}
	}
	switch format {
	case "", FormatJSONL:
		enc := json.NewEncoder(w)
		for _, e := range entries {
			if err := enc.Encode(e); err != nil {
				return err
			}
		}
		return nil
	case FormatJSON:
		return json.NewEncoder(w).Encode(entries)
	case FormatCSV:
		cw := csv.NewWriter(w)
		header := []string{"ts", "seq", "client", "tool", "device", "path", "frame", "decision", "outcome", "reason", "error", "bytes", "ms", "hash"}
		if err := cw.Write(header); err != nil {
			return err
		}
		for _, e := range entries {
			row := []string{
				e.Time.Format("2006-01-02T15:04:05.999999999Z07:00"),
				strconv.FormatUint(e.Seq, 10),
				e.Client, e.Tool, e.Device, e.Path, e.Frame, e.Decision,
				e.Outcome, e.Reason, e.Error,
				strconv.FormatInt(e.Bytes, 10), strconv.FormatInt(e.MS, 10), e.Hash,
			}
			if err := cw.Write(row); err != nil {
				return err
			}
		}
		cw.Flush()
		return cw.Error()
	}
	return fmt.Errorf("audit: unknown format %q", format)
}
