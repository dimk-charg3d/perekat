package core

import (
	"errors"
	"net"
	"testing"
)

// fakeConn is just enough of a connection for the accept loop: a non-TCP
// address and a recorded Close.
type fakeConn struct {
	net.Conn
	closed bool
}

func (f *fakeConn) RemoteAddr() net.Addr { return fakeAddr{} }
func (f *fakeConn) Close() error         { f.closed = true; return nil }

type fakeAddr struct{}

func (fakeAddr) Network() string { return "fake" }
func (fakeAddr) String() string  { return "fake" }

type fakeListener struct {
	conns []net.Conn
	taken int
}

func (l *fakeListener) Accept() (net.Conn, error) {
	if l.taken < len(l.conns) {
		c := l.conns[l.taken]
		l.taken++
		return c, nil
	}
	return nil, errors.New("listener closed")
}
func (l *fakeListener) Close() error   { return nil }
func (l *fakeListener) Addr() net.Addr { return fakeAddr{} }

func TestServeDropsConnectionWhenHandshakesAreFull(t *testing.T) {
	c := newTestCore(t)
	for i := 0; i < cap(c.incoming); i++ {
		c.incoming <- struct{}{}
	}
	conn := &fakeConn{}
	ln := &fakeListener{conns: []net.Conn{conn}}
	if err := c.Serve(t.Context(), ln); err == nil {
		t.Fatal("Serve returned no error after the listener failed")
	}
	if !conn.closed {
		t.Fatal("a connection beyond the handshake limit was not closed")
	}
}
