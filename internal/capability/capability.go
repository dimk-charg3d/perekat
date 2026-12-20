// Package capability issues and checks capability tokens: short-lived,
// scoped, revocable credentials that let an agent do exactly what a person
// granted and nothing more.
//
// A token carries a set of scopes such as screen:read, input:tap,
// fs:read:/home/me/projects or compute:exec, an optional expiry and an
// optional call limit. The secret is shown once, when the token is issued;
// the store keeps only its SHA-256 hash. A token never widens a permission:
// Guard combines it with the existing Permission Broker and the narrower
// answer wins.
package capability

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// Errors a check can return. They are wrapped with details, so callers match
// them with errors.Is.
var (
	ErrUnknownToken = errors.New("unknown capability token")
	ErrRevoked      = errors.New("capability token is revoked")
	ErrExpired      = errors.New("capability token has expired")
	ErrScope        = errors.New("capability token does not allow this action")
	ErrLimit        = errors.New("capability token call limit reached")
	ErrAmbiguous    = errors.New("capability token reference is ambiguous")
)

// Scope is one capability, written kind:action or kind:action:resource, for
// example screen:read, input:tap, fs:read:/home/me/docs or compute:exec.
//
// Matching is one-way: a granted scope covers a requested scope when the
// kind is equal, the action is equal (or the grant is kind:*), and the
// resource is equal. An empty resource in a grant means every resource of
// that kind. For fs the resource is a path and covers everything below it,
// so fs:read:/data covers /data/a.txt but never /database.
type Scope string

// ParseScope validates and canonicalizes a scope. kind and action are
// lower-cased; an fs path is cleaned and must be absolute.
func ParseScope(s string) (Scope, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", errors.New("scope is empty")
	}
	if strings.ContainsRune(s, 0) {
		return "", errors.New("scope contains NUL")
	}
	parts := strings.SplitN(s, ":", 3)
	if len(parts) < 2 {
		return "", fmt.Errorf("scope %q wants kind:action[:resource]", s)
	}
	kind := strings.ToLower(strings.TrimSpace(parts[0]))
	action := strings.ToLower(strings.TrimSpace(parts[1]))
	if kind == "" || action == "" {
		return "", fmt.Errorf("scope %q has an empty kind or action", s)
	}
	if !validSegment(kind) || !validSegment(action) {
		return "", fmt.Errorf("scope %q: kind and action are letters, digits, - _ . or *", s)
	}
	resource := ""
	if len(parts) == 3 {
		resource = parts[2]
	}
	if kind == "fs" {
		if resource == "" {
			return "", fmt.Errorf("scope %q: fs needs a path", s)
		}
		if strings.ContainsRune(resource, 0) {
			return "", fmt.Errorf("scope %q: path contains NUL", s)
		}
		if !filepath.IsAbs(resource) {
			return "", fmt.Errorf("scope %q: fs path must be absolute", s)
		}
		resource = filepath.Clean(resource)
	}
	if resource == "" {
		return Scope(kind + ":" + action), nil
	}
	return Scope(kind + ":" + action + ":" + resource), nil
}

func validSegment(s string) bool {
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '-', r == '_', r == '.', r == '*':
		default:
			return false
		}
	}
	return true
}

// Parts splits a scope. A malformed scope yields empty strings.
func (s Scope) Parts() (kind, action, resource string) {
	parts := strings.SplitN(string(s), ":", 3)
	if len(parts) < 2 {
		return "", "", ""
	}
	kind, action = parts[0], parts[1]
	if len(parts) == 3 {
		resource = parts[2]
	}
	if kind == "" || action == "" {
		return "", "", ""
	}
	return kind, action, resource
}

// Valid reports whether s is a canonical, parseable scope.
func (s Scope) Valid() bool {
	parsed, err := ParseScope(string(s))
	return err == nil && parsed == s
}

// Allows reports whether a token holding granted may perform req.
func (granted Scope) Allows(req Scope) bool {
	gk, ga, gr := granted.Parts()
	rk, ra, rr := req.Parts()
	if gk == "" || rk == "" || gk != rk {
		return false
	}
	if ga != "*" && ga != ra {
		return false
	}
	if gr == "" || gr == "*" {
		return true
	}
	if rk == "fs" {
		return pathContains(gr, rr)
	}
	return gr == rr
}

// pathContains reports whether p is root or lies below it. Both paths are
// cleaned first, so ".." cannot escape a root.
func pathContains(root, p string) bool {
	if root == "" || p == "" {
		return false
	}
	if strings.ContainsRune(root, 0) || strings.ContainsRune(p, 0) {
		return false
	}
	root = filepath.Clean(root)
	p = filepath.Clean(p)
	if !filepath.IsAbs(root) || !filepath.IsAbs(p) {
		return false
	}
	if root == p {
		return true
	}
	rel, err := filepath.Rel(root, p)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// TTLSession is the ttl that never expires by time: the token lives until it
// is revoked, for example when the agent session that owns it ends.
const TTLSession = "session"

// ParseTTL turns a ttl into an expiry. "session" returns a nil expiry; any
// positive Go duration ("10m", "1h30m") returns now+d. Zero and negative
// durations are refused.
func ParseTTL(ttl string, now time.Time) (*time.Time, error) {
	s := strings.ToLower(strings.TrimSpace(ttl))
	if s == "" {
		return nil, errors.New("ttl is empty (want a duration such as 10m or session)")
	}
	if s == TTLSession {
		return nil, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return nil, fmt.Errorf("ttl %q: %w", ttl, err)
	}
	if d <= 0 {
		return nil, fmt.Errorf("ttl %q must be positive", ttl)
	}
	at := now.Add(d)
	return &at, nil
}

// FormatExpiry renders an expiry for people: "session" without one, the
// remaining time when it is still ahead, "expired" otherwise.
func FormatExpiry(expires *time.Time, now time.Time) string {
	if expires == nil {
		return TTLSession
	}
	if !now.Before(*expires) {
		return "expired"
	}
	return expires.Sub(now).Round(time.Second).String()
}
