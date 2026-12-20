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
	"unicode/utf8"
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

// searchFields lists what a free-text filter matches, in the order
// SearchText joins it.
func (e Entry) searchFields() [9]string {
	return [9]string{
		e.Client, e.Tool, e.Device, e.Path, e.Frame,
		e.Decision, e.Outcome, e.Reason, e.Error,
	}
}

// SearchText is everything a free-text filter matches against, lowercased.
func (e Entry) SearchText() string {
	fields := e.searchFields()
	return strings.ToLower(strings.Join(fields[:], " "))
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

	// textFold is Text lowercased once by prepare, so matching an entry does
	// not fold the query again.
	textFold     string
	textPrepared bool
}

// Empty reports whether the query only pages and does not filter.
func (q Query) Empty() bool {
	return q.Agent == "" && q.Device == "" && q.Action == "" && q.Decision == "" &&
		q.Since.IsZero() && q.Until.IsZero() && q.Text == ""
}

// prepare folds the free-text filter once for the whole scan. Match still
// works on an unprepared query; it just folds Text itself.
func (q Query) prepare() Query {
	if q.Text != "" {
		q.textFold = strings.ToLower(q.Text)
		q.textPrepared = true
	}
	return q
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
	if q.Text != "" {
		needle := q.textFold
		if !q.textPrepared {
			needle = strings.ToLower(q.Text)
		}
		if !e.containsText(needle) {
			return false
		}
	}
	return true
}

// containsText reports whether needle, already lowercased, occurs in the
// lowercased space-joined search text of e, without building that string.
func (e Entry) containsText(needle string) bool {
	// The fields are joined by a single space, so a needle without a space
	// cannot span two of them: checking each field alone is equivalent and
	// allocation free. A needle with a space keeps the exact joined search.
	if !strings.Contains(needle, " ") {
		fields := e.searchFields()
		for _, f := range fields {
			if containsFold(f, needle) {
				return true
			}
		}
		return false
	}
	return strings.Contains(e.SearchText(), needle)
}

// containsFold reports whether haystack contains needle, ignoring case. For
// ASCII it scans in place; anything else keeps the Unicode behaviour of
// lowercasing both sides.
func containsFold(haystack, needle string) bool {
	if isASCII(haystack) && isASCII(needle) {
		return containsFoldASCII(haystack, needle)
	}
	return strings.Contains(strings.ToLower(haystack), strings.ToLower(needle))
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// containsFoldASCII is strings.Contains(strings.ToLower(h), strings.ToLower(n))
// for ASCII h and n, without allocating.
func containsFoldASCII(haystack, needle string) bool {
	n := len(needle)
	if n == 0 {
		return true
	}
	if n > len(haystack) {
		return false
	}
	first := lowerASCII(needle[0])
	for i := 0; i+n <= len(haystack); i++ {
		if lowerASCII(haystack[i]) != first {
			continue
		}
		j := 1
		for j < n && lowerASCII(haystack[i+j]) == lowerASCII(needle[j]) {
			j++
		}
		if j == n {
			return true
		}
	}
	return false
}

func lowerASCII(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}
