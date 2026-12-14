package mcp

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
)

// LoadToken returns the bearer token of the HTTP server: PEREKAT_MCP_TOKEN
// when set, otherwise a token kept in dir/mcp-token, which is created with
// 0600 on first use.
func LoadToken(dir string) (string, error) {
	if t := strings.TrimSpace(os.Getenv("PEREKAT_MCP_TOKEN")); t != "" {
		return t, nil
	}
	path := filepath.Join(dir, "mcp-token")
	if data, err := os.ReadFile(path); err == nil {
		if t := strings.TrimSpace(string(data)); t != "" {
			return t, nil
		}
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	token := hex.EncodeToString(raw[:])
	if err := os.WriteFile(path, []byte(token+"\n"), 0o600); err != nil {
		return "", err
	}
	return token, nil
}
