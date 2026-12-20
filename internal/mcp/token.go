package mcp

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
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

// TokenSource names where LoadToken finds the bearer token without showing
// it: the environment variable when set, otherwise the token file.
func TokenSource(dir string) string {
	if strings.TrimSpace(os.Getenv("PEREKAT_MCP_TOKEN")) != "" {
		return "PEREKAT_MCP_TOKEN"
	}
	return filepath.Join(dir, "mcp-token")
}

// HTTPHint is the startup message of the HTTP server: the address, where the
// token is and how to rotate it. It never contains the token itself, so it is
// safe in a terminal, a log or shell history.
func HTTPHint(addr, dir string) string {
	return fmt.Sprintf("MCP over HTTP on http://%s/mcp\nthe bearer token is in %s; rotate it by replacing that value\n", addr, TokenSource(dir))
}
