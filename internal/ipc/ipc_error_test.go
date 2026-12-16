package ipc

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// testClient points a Client at an httptest server, since Clients normally
// speak to a unix socket under the "perekat" host name.
func testClient(t *testing.T, srv *httptest.Server) *Client {
	t.Helper()
	target, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return &Client{http: http.Client{Transport: rewriteTransport{target: target, base: srv.Client().Transport}}}
}

type rewriteTransport struct {
	target *url.URL
	base   http.RoundTripper
}

func (r rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.URL.Scheme = r.target.Scheme
	req.URL.Host = r.target.Host
	return r.base.RoundTrip(req)
}

func TestClientAccepts204(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	if err := testClient(t, srv).call(http.MethodPost, "/clipboard", nil); err != nil {
		t.Fatalf("204 was treated as an error: %v", err)
	}
}

func TestClientAPIErrorEnvelope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		WriteError(w, http.StatusForbidden, "permission_denied", "not allowed")
	}))
	defer srv.Close()

	err := testClient(t, srv).call(http.MethodGet, "/devices", nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("err = %v, want *APIError", err)
	}
	if apiErr.Status != http.StatusForbidden || apiErr.Code != "permission_denied" || apiErr.Message != "not allowed" {
		t.Fatalf("APIError = %+v", apiErr)
	}
}

func TestClientPlainTextErrorFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "old daemon says no", http.StatusBadRequest)
	}))
	defer srv.Close()

	err := testClient(t, srv).call(http.MethodGet, "/devices", nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("err = %v, want *APIError", err)
	}
	if apiErr.Status != http.StatusBadRequest || apiErr.Message != "old daemon says no" {
		t.Fatalf("APIError = %+v", apiErr)
	}
}

func TestClientReadFile(t *testing.T) {
	content := strings.Repeat("x", 100)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/fs/raw" || r.URL.Query().Get("device") != "dev" || r.URL.Query().Get("path") != "/a" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, content)
	}))
	defer srv.Close()
	c := testClient(t, srv)

	data, truncated, err := c.ReadFile("dev", "/a", 10)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != content[:10] || !truncated {
		t.Fatalf("ReadFile(10) = %d bytes, truncated %v", len(data), truncated)
	}

	data, truncated, err = c.ReadFile("dev", "/a", 1000)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != content || truncated {
		t.Fatalf("ReadFile(1000) = %d bytes, truncated %v", len(data), truncated)
	}
}

func TestWriteError(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteError(rec, http.StatusNotFound, "not_found", "no such device")

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("content type = %q", ct)
	}
	var body struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	if body.Error.Code != "not_found" || body.Error.Message != "no such device" {
		t.Fatalf("body = %+v", body)
	}
}

// A QR code that the daemon refused must be an error, not error text handed
// back as if it were a picture.
func TestClientQRRejectsErrorStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "the text is too long", http.StatusBadRequest)
	}))
	defer srv.Close()
	data, err := testClient(t, srv).QR("x")
	if err == nil {
		t.Fatalf("QR of a rejected text returned %d bytes as a picture", len(data))
	}
}
