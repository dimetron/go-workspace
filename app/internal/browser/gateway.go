package browser

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"io"
	"net"
	"sync"
	"time"
)

// gateway is the SOCKS proxy that the browser tabs use. It passes every
// connection on to a proxy in the guest, so pages load from the guest's
// network and never from the Mac's. A TCP port is open to every program on
// this Mac, hence the password.
type gateway struct {
	listener net.Listener
	password string
	target   func() (net.Conn, error) // connects to the guest's proxy

	mu    sync.Mutex
	conns map[net.Conn]struct{}
}

const proxyUser = "go-workspace"

func newGateway(target func() (net.Conn, error)) (*gateway, error) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	g := &gateway{listener: l, password: rand.Text(), target: target, conns: map[net.Conn]struct{}{}}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			g.mu.Lock()
			g.conns[c] = struct{}{}
			g.mu.Unlock()
			go func() {
				g.serve(c)
				c.Close()
				g.mu.Lock()
				delete(g.conns, c)
				g.mu.Unlock()
			}()
		}
	}()
	return g, nil
}

func (g *gateway) port() int { return g.listener.Addr().(*net.TCPAddr).Port }

// reset ends all connections. The browser would otherwise reuse those that
// lead through the previous network.
func (g *gateway) reset() {
	g.mu.Lock()
	defer g.mu.Unlock()
	for c := range g.conns {
		c.Close()
	}
}

func (g *gateway) serve(c net.Conn) {
	c.SetDeadline(time.Now().Add(30 * time.Second))
	r := bufio.NewReader(c)
	field := func() []byte { // a length byte, then that many bytes
		n, err := r.ReadByte()
		if err != nil {
			return nil
		}
		b := make([]byte, n)
		if _, err := io.ReadFull(r, b); err != nil {
			return nil
		}
		return b
	}
	const withPassword = 2
	open := g.password == "" // Edge on Windows cannot give one
	if v, err := r.ReadByte(); err != nil || v != 5 {
		return
	}
	if methods := field(); !open && !bytes.Contains(methods, []byte{withPassword}) || open && !bytes.Contains(methods, []byte{0}) {
		c.Write([]byte{5, 0xff})
		return
	}
	if !open {
		c.Write([]byte{5, withPassword})
		if v, err := r.ReadByte(); err != nil || v != 1 {
			return
		}
		user, pass := field(), field()
		if string(user) != proxyUser || subtle.ConstantTimeCompare(pass, []byte(g.password)) != 1 {
			c.Write([]byte{1, 1})
			return
		}
	}
	guest, err := g.target()
	if err != nil {
		return
	}
	defer guest.Close()
	guest.Write([]byte{5, 1, 0})
	if _, err := io.ReadFull(guest, make([]byte, 2)); err != nil {
		return
	}
	if open {
		c.Write([]byte{5, 0})
	} else {
		c.Write([]byte{1, 0})
	}
	c.SetDeadline(time.Time{})
	go func() {
		io.Copy(guest, r)
		if u, ok := guest.(*net.UnixConn); ok {
			u.CloseWrite()
		}
	}()
	io.Copy(c, guest)
}
