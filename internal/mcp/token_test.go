package mcp

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadTokenFromEnv(t *testing.T) {
	t.Setenv("PEREKAT_MCP_TOKEN", "from-env")
	token, err := LoadToken(t.TempDir())
	if err != nil || token != "from-env" {
		t.Fatalf("token = %q, err %v", token, err)
	}
}

func TestLoadTokenCreatesAndReusesFile(t *testing.T) {
	t.Setenv("PEREKAT_MCP_TOKEN", "")
	dir := t.TempDir()
	first, err := LoadToken(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) < 32 {
		t.Fatalf("token = %q", first)
	}
	info, err := os.Stat(filepath.Join(dir, "mcp-token"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o", info.Mode().Perm())
	}
	second, err := LoadToken(dir)
	if err != nil || second != first {
		t.Fatalf("second = %q, err %v", second, err)
	}
}

// TestHTTPHintHidesToken is the regression test for the token printed to
// stderr: the startup line names where the token lives, never the token.
func TestHTTPHintHidesToken(t *testing.T) {
	t.Setenv("PEREKAT_MCP_TOKEN", "")
	dir := t.TempDir()
	token, err := LoadToken(dir)
	if err != nil {
		t.Fatal(err)
	}
	hint := HTTPHint("127.0.0.1:8717", dir)
	if strings.Contains(hint, token) {
		t.Fatalf("the hint contains the token:\n%s", hint)
	}
	if !strings.Contains(hint, filepath.Join(dir, "mcp-token")) {
		t.Fatalf("the hint does not name the token file:\n%s", hint)
	}
	if !strings.Contains(hint, "http://127.0.0.1:8717/mcp") {
		t.Fatalf("the hint does not name the address:\n%s", hint)
	}

	t.Setenv("PEREKAT_MCP_TOKEN", "env-secret")
	hint = HTTPHint("127.0.0.1:8717", dir)
	if strings.Contains(hint, "env-secret") {
		t.Fatalf("the hint contains the environment token:\n%s", hint)
	}
	if !strings.Contains(hint, "PEREKAT_MCP_TOKEN") {
		t.Fatalf("the hint does not name the environment variable:\n%s", hint)
	}
}

func TestRequireBearer(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	h := requireBearer("secret", ok)

	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token: status %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer wrong")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token: status %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer secret")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "ok") {
		t.Fatalf("right token: %d %q", rec.Code, rec.Body.String())
	}
}
