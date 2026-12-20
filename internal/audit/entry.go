// Package audit keeps the append-only journal of what agents and clients did
// through Perekat.
//
// The journal is JSONL: one object per line, written with O_APPEND and 0600.
// It rotates by month or size into archive files next to the active one and
// never deletes or rewrites a line. Every line carries a sequence number and a
// SHA-256 hash of its content and of the previous line, so removing, reordering
// or editing a line is visible in Verify. A checkpoint file records the last
// hash at rotation and shutdown, which also makes a truncation of the newest
// lines visible.
//
// The writer is single-process: one daemon owns the active file. Readers may
// run at the same time, and several goroutines may append through one Journal.
package audit

import (
	"strings"
	"time"
)

// Entry is one line of the journal: who did what, on which device, with which
// decision, why, how long it took, and an optional link to the screen frame the
// action was drawn on.
//
// Tool is the action's name (an MCP tool, a route, a recipe). Decision is
// "allow", "ask" or "deny". Reason explains the decision; Error keeps the
// failure text when the action itself failed. Seq, Prev and Hash form the hash
// chain and are filled by Journal.Append.
type Entry struct {
	Time     time.Time `json:"ts"`
	Seq      uint64    `json:"seq,omitempty"`
	Client   string    `json:"client,omitempty"`
	Tool     string    `json:"tool"`
	Device   string    `json:"device,omitempty"`
	Path     string    `json:"path,omitempty"`
	Frame    string    `json:"frame,omitempty"`
	Decision string    `json:"decision"`
	Outcome  string    `json:"outcome,omitempty"`
	Reason   string    `json:"reason,omitempty"`
	Error    string    `json:"error,omitempty"`
	Bytes    int64     `json:"bytes,omitempty"`
	MS       int64     `json:"ms,omitempty"`
	Prev     string    `json:"prev,omitempty"`
	Hash     string    `json:"hash,omitempty"`
}

// SearchText is everything a free-text filter matches against, lowercased.
func (e Entry) SearchText() string {
	fields := []string{
		e.Client, e.Tool, e.Device, e.Path, e.Frame,
		e.Decision, e.Outcome, e.Reason, e.Error,
	}
	return strings.ToLower(strings.Join(fields, " "))
}

// Query selects entries. Empty fields do not filter. Agent, Device, Action and
// Text match as case-insensitive substrings; Decision matches exactly.
// Since and Until bound Time inclusively. Offset skips matched entries and
// Limit caps the result, zero meaning no cap.
type Query struct {
	Agent    string
	Device   string
	Action   string
	Decision string
	Since    time.Time
	Until    time.Time
	Text     string
	Offset   int
	Limit    int
}

// Empty reports whether the query only pages and does not filter.
func (q Query) Empty() bool {
	return q.Agent == "" && q.Device == "" && q.Action == "" && q.Decision == "" &&
		q.Since.IsZero() && q.Until.IsZero() && q.Text == ""
}

// Match reports whether e passes the filters of q. Offset and Limit are not
// part of matching.
func (q Query) Match(e Entry) bool {
	if q.Agent != "" && !containsFold(e.Client, q.Agent) {
		return false
	}
	if q.Device != "" && !containsFold(e.Device, q.Device) {
		return false
	}
	if q.Action != "" && !containsFold(e.Tool, q.Action) {
		return false
	}
	if q.Decision != "" && !strings.EqualFold(e.Decision, q.Decision) {
		return false
	}
	if !q.Since.IsZero() && e.Time.Before(q.Since) {
		return false
	}
	if !q.Until.IsZero() && e.Time.After(q.Until) {
		return false
	}
	if q.Text != "" && !strings.Contains(e.SearchText(), strings.ToLower(q.Text)) {
		return false
	}
	return true
}

func containsFold(haystack, needle string) bool {
	return strings.Contains(strings.ToLower(haystack), strings.ToLower(needle))
}
