package ipc

import (
	"fmt"
	"net/http"
)

// Server collects the daemon's local API routes. Registration happens at
// startup, so an empty or duplicate route is a programming error and panics
// instead of silently shadowing an earlier one.
type Server struct {
	mux  *http.ServeMux
	list []route
	seen map[string]bool
}

// New returns an empty server.
func New() *Server {
	return &Server{mux: http.NewServeMux(), seen: map[string]bool{}}
}

// Handle registers one route.
func (s *Server) Handle(method, pattern string, h http.HandlerFunc) {
	if method == "" || pattern == "" || h == nil {
		panic(fmt.Sprintf("ipc: bad route %q %q", method, pattern))
	}
	key := method + " " + pattern
	if s.seen[key] {
		panic(fmt.Sprintf("ipc: duplicate route %q", key))
	}
	s.seen[key] = true
	s.list = append(s.list, route{Method: method, Pattern: pattern, Handler: h})
	s.mux.HandleFunc(key, h)
}

// Routes returns the registered routes in registration order.
func (s *Server) Routes() []route {
	return append([]route(nil), s.list...)
}

// Handler returns the routes as an http.Handler.
func (s *Server) Handler() http.Handler {
	return s.mux
}
