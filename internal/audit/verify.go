package audit

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// chainHash is the SHA-256 of the entry's content, its sequence number and the
// previous hash. Time is hashed as UnixNano so a time zone or formatting change
// can never make an honest line look tampered with.
func chainHash(e Entry) string {
	payload := struct {
		Seq      uint64 `json:"seq"`
		Prev     string `json:"prev"`
		Time     int64  `json:"ts"`
		Client   string `json:"client"`
		Tool     string `json:"tool"`
		Device   string `json:"device"`
		Path     string `json:"path"`
		Frame    string `json:"frame"`
		Decision string `json:"decision"`
		Outcome  string `json:"outcome"`
		Reason   string `json:"reason"`
		Error    string `json:"error"`
		Bytes    int64  `json:"bytes"`
		MS       int64  `json:"ms"`
	}{
		Seq: e.Seq, Prev: e.Prev, Time: e.Time.UnixNano(),
		Client: e.Client, Tool: e.Tool, Device: e.Device, Path: e.Path,
		Frame: e.Frame, Decision: e.Decision, Outcome: e.Outcome,
		Reason: e.Reason, Error: e.Error, Bytes: e.Bytes, MS: e.MS,
	}
	data, _ := json.Marshal(payload)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Problem is one integrity finding.
type Problem struct {
	File   string `json:"file"`
	Line   int    `json:"line,omitempty"`
	Kind   string `json:"kind"`
	Detail string `json:"detail,omitempty"`
}

func (p Problem) String() string {
	where := p.File
	if p.Line > 0 {
		where = fmt.Sprintf("%s:%d", p.File, p.Line)
	}
	if p.Detail == "" {
		return where + ": " + p.Kind
	}
	return where + ": " + p.Kind + ": " + p.Detail
}

// Report is the result of Verify. OK is false when the chain is broken. Torn
// means the active file ends in a half-written line, which a crash may leave
// and which is not treated as tampering. Behind means the checkpoint is older
// than the last entry (a crash before it was updated); a checkpoint whose hash
// is not in the journal at all is a Problem.
type Report struct {
	OK       bool      `json:"ok"`
	Files    int       `json:"files"`
	Entries  int       `json:"entries"`
	Hashed   int       `json:"hashed"`
	Legacy   int       `json:"legacy"`
	Torn     bool      `json:"torn,omitempty"`
	Behind   bool      `json:"behind,omitempty"`
	FirstSeq uint64    `json:"firstSeq,omitempty"`
	LastSeq  uint64    `json:"lastSeq,omitempty"`
	LastHash string    `json:"lastHash,omitempty"`
	Head     *Head     `json:"head,omitempty"`
	Problems []Problem `json:"problems,omitempty"`
}

func (r *Report) problem(file string, line int, kind, detail string) {
	r.Problems = append(r.Problems, Problem{File: file, Line: line, Kind: kind, Detail: detail})
}

// Verify walks every segment oldest-first and checks the hash chain: sequence
// numbers increase by one, each Prev is the previous Hash, and each Hash is
// the entry's own content. Lines written before the chain existed are counted
// as Legacy and skipped. It also checks the checkpoint for truncation.
func (j *Journal) Verify() (Report, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	files, err := j.filesLocked()
	if err != nil {
		return Report{}, err
	}
	rep := Report{Files: len(files)}
	seen := make(map[string]bool)
	var prev string
	var seq uint64
	for fi, path := range files {
		name := pathRelative(j.dir, path)
		f, err := os.Open(path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return rep, err
		}
		newline := endsWithNewline(f)
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64<<10), maxLine)
		lineNo := 0
		var invalids []struct {
			line   int
			detail string
		}
		for sc.Scan() {
			lineNo++
			line := sc.Bytes()
			if len(strings.TrimSpace(string(line))) == 0 {
				continue
			}
			var e Entry
			if err := json.Unmarshal(line, &e); err != nil {
				invalids = append(invalids, struct {
					line   int
					detail string
				}{lineNo, err.Error()})
				continue
			}
			rep.Entries++
			if e.Hash == "" {
				rep.Legacy++
				continue
			}
			rep.Hashed++
			if rep.FirstSeq == 0 {
				rep.FirstSeq = e.Seq
			}
			if e.Seq != seq+1 {
				rep.problem(name, lineNo, "bad_seq", fmt.Sprintf("seq %d, want %d", e.Seq, seq+1))
			}
			if e.Prev != prev {
				rep.problem(name, lineNo, "bad_prev", fmt.Sprintf("prev %q, want %q", short(e.Prev), short(prev)))
			}
			if got := chainHash(e); got != e.Hash {
				rep.problem(name, lineNo, "bad_hash", fmt.Sprintf("hash %q, content hashes to %q", short(e.Hash), short(got)))
			}
			seq, prev = e.Seq, e.Hash
			seen[e.Hash] = true
		}
		err = sc.Err()
		f.Close()
		if err != nil {
			return rep, fmt.Errorf("audit: verify %s: %w", name, err)
		}
		// Only the unterminated last line of the active file may be
		// half-written by a crash; every other unreadable line is corruption.
		if n := len(invalids); n > 0 {
			last := invalids[n-1]
			if fi == len(files)-1 && !newline && last.line == lineNo {
				rep.Torn = true
				invalids = invalids[:n-1]
			}
			for _, inv := range invalids {
				rep.problem(name, inv.line, "bad_json", inv.detail)
			}
		}
	}
	rep.LastSeq, rep.LastHash = seq, prev

	if h, err := readHead(j.headPath()); err == nil && h.Hash != "" {
		rep.Head = &h
		switch {
		case !seen[h.Hash]:
			rep.problem(pathRelative(j.dir, j.headPath()), 0, "head_missing", "checkpoint hash "+short(h.Hash)+" is not in the journal: the newest entries were truncated or rewritten")
		case h.Hash != prev:
			rep.Behind = true
		}
	}
	rep.OK = len(rep.Problems) == 0
	return rep, nil
}

// endsWithNewline reports whether the file ends at a line boundary, which
// tells a torn tail from a corrupt line.
func endsWithNewline(f *os.File) bool {
	info, err := f.Stat()
	if err != nil || info.Size() == 0 {
		return true
	}
	var last [1]byte
	if _, err := f.ReadAt(last[:], info.Size()-1); err != nil {
		return true
	}
	return last[0] == '\n'
}

func pathRelative(dir, path string) string {
	if rel, err := filepath.Rel(dir, path); err == nil {
		return rel
	}
	return path
}

func short(h string) string {
	if len(h) > 12 {
		return h[:12] + "…"
	}
	return h
}
