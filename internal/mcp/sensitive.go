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
