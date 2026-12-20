package capability

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
)

// Token is a capability token without its secret. The secret is only known
// to the holder; the store keeps a hash of it.
type Token struct {
	ID        string     `json:"id"`
	Name      string     `json:"name,omitempty"`
	Owner     string     `json:"owner,omitempty"`
	Scopes    []Scope    `json:"scopes"`
	CreatedAt time.Time  `json:"createdAt"`
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
	MaxCalls  int        `json:"maxCalls,omitempty"`
	Calls     int        `json:"calls"`
	Revoked   bool       `json:"revoked,omitempty"`
	RevokedAt *time.Time `json:"revokedAt,omitempty"`
}

// Expired reports whether the token is past its expiry at now. A session
// token (no expiry) is never expired by time.
func (t Token) Expired(now time.Time) bool {
	return t.ExpiresAt != nil && !now.Before(*t.ExpiresAt)
}

// Active reports whether the token may still be used at now.
func (t Token) Active(now time.Time) bool {
	return !t.Revoked && !t.Expired(now)
}

// Remaining is how many calls are left: -1 without a limit, 0 when spent.
func (t Token) Remaining() int {
	if t.MaxCalls <= 0 {
		return -1
	}
	if t.Calls >= t.MaxCalls {
		return 0
	}
	return t.MaxCalls - t.Calls
}

// Allows reports whether any of the token's scopes covers req.
func (t Token) Allows(req Scope) bool {
	for _, s := range t.Scopes {
		if s.Allows(req) {
			return true
		}
	}
	return false
}

// ScopeList joins the scopes for display.
func (t Token) ScopeList() string {
	parts := make([]string, 0, len(t.Scopes))
	for _, s := range t.Scopes {
		parts = append(parts, string(s))
	}
	return strings.Join(parts, ", ")
}

// CallsText is "used/max" with a limit, or just "used" without one.
func (t Token) CallsText() string {
	if t.MaxCalls > 0 {
		return fmt.Sprintf("%d/%d", t.Calls, t.MaxCalls)
	}
	return fmt.Sprintf("%d", t.Calls)
}

// IssueSpec is what a caller asks to create.
type IssueSpec struct {
	Name     string
	Owner    string
	Scopes   []string
	TTL      string
	MaxCalls int
}

// Issued is a new token and its secret. The secret is returned once and is
// never stored in clear.
type Issued struct {
	Token  Token  `json:"token"`
	Secret string `json:"secret"`
}

// record is one token as the store keeps it: the public token plus the hash
// of its secret. The embedded Token flattens into the same JSON object.
type record struct {
	Token
	Hash string `json:"hash"`
}

// newID returns a random token id.
func newID() string {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("ct_%d", time.Now().UnixNano())
	}
	return "ct_" + hex.EncodeToString(raw[:])
}

// newSecret returns a random secret. It is URL-safe so it can travel in a
// header without quoting.
func newSecret() string {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		panic("capability: no randomness: " + err.Error())
	}
	return "pk_" + base64.RawURLEncoding.EncodeToString(raw[:])
}

// hashSecret is what the store keeps instead of the secret.
func hashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}
