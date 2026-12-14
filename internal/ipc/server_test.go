package ipc

import (
	"net/http"
	"testing"
)

func okHandler(http.ResponseWriter, *http.Request) {}

func TestServerRejectsDuplicateRoute(t *testing.T) {
	s := New()
	s.Handle(http.MethodGet, "/x", okHandler)
	defer func() {
		if recover() == nil {
			t.Fatal("a duplicate route did not panic")
		}
	}()
	s.Handle(http.MethodGet, "/x", okHandler)
}

func TestServerRejectsEmptyRoute(t *testing.T) {
	for _, r := range [][2]string{{"", "/x"}, {http.MethodGet, ""}} {
		func() {
			defer func() {
				if recover() == nil {
					t.Fatalf("route %q %q did not panic", r[0], r[1])
				}
			}()
			New().Handle(r[0], r[1], okHandler)
		}()
	}
}

func TestServerIsTheHandler(c *testing.T) {
	s := New()
	s.Handle(http.MethodGet, "/x", okHandler)
	if s.Handler() == nil {
		c.Fatal("Handler() = nil")
	}
	if len(s.Routes()) != 1 || s.Routes()[0].Pattern != "/x" {
		c.Fatalf("Routes() = %+v", s.Routes())
	}
	// The built-in table goes through the same registry and stays unique.
	for _, r := range routes(newTestCore(c)) {
		if r.Handler == nil {
			c.Errorf("route %s %s has no handler", r.Method, r.Pattern)
		}
	}
}
