package mcp

import "regexp"

// sensitivePatterns match text that must not be pasted into a model's
// context: private keys, passwords and tokens, card numbers.
var sensitivePatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)begin [a-z ]*private key`),
	regexp.MustCompile(`(?i)(password|passwd|secret|token|api[_-]?key|authorization)\s*[:=]\s*\S+`),
	regexp.MustCompile(`(?i)bearer\s+[a-z0-9._-]{20,}`),
	regexp.MustCompile(`\b(?:sk|ghp|gho|xox[bp])[-_][A-Za-z0-9_-]{16,}`),
	regexp.MustCompile(`\b\d{4}[ -]?\d{4}[ -]?\d{4}[ -]?\d{4}\b`),
}

// Sensitive reports whether text looks like a secret.
func Sensitive(text string) bool {
	for _, re := range sensitivePatterns {
		if re.MatchString(text) {
			return true
		}
	}
	return false
}

// safeClips keeps the entries that may reach a model's context. The clipboard
// history holds whatever was copied anywhere, including passwords and private
// keys from password managers, so every entry is checked like a single clip.
func safeClips(clips []Clip) []Clip {
	out := make([]Clip, 0, len(clips))
	for _, c := range clips {
		if !Sensitive(c.Text) {
			out = append(out, c)
		}
	}
	return out
}
