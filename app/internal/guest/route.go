package guest

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"path/filepath"
	"strings"
	"time"

	"go-workspace/internal/control"
)

// The browser tabs of a workspace use its network, where a forward does not
// exist: it is a port of the Mac. So that the same address works in a tab and in
// a browser of the Mac, connections to localhost pass through here. Those to the
// port of a forward go where it leads. All others go to the proxy in the guest,
// which does not know that every name under localhost is this computer.

// routeSocket takes the connections of the browser tabs.
func (p *Process) routeSocket() string { return filepath.Join(p.dir, "route.sock") }

// dialRoute connects to a SOCKS proxy that knows the forwards of g.
func (g *Guest) dialRoute(p *Process) (net.Conn, error) {
	if err := p.needProxy(); err != nil {
		return nil, err
	}
	p.routing.Do(func() {
		l, err := net.Listen("unix", p.routeSocket())
		if err != nil {
			p.routeErr = err
			return
		}
		go func() {
			<-p.done
			l.Close()
		}()
		go func() {
			for {
				c, err := l.Accept()
				if errors.Is(err, net.ErrClosed) {
					return
				}
				if err != nil { // out of files, for example
					time.Sleep(100 * time.Millisecond)
					continue
				}
				go func() {
					defer c.Close()
					g.route(p, c)
				}()
			}
		}()
	})
	if p.routeErr != nil {
		return nil, p.routeErr
	}
	return net.Dial("unix", p.routeSocket())
}

// isLocalhost reports whether a host is the computer itself.
func isLocalhost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	a, err := netip.ParseAddr(host)
	return host == "localhost" || strings.HasSuffix(host, ".localhost") || err == nil && a.Unmap().IsLoopback()
}

// route serves one client that speaks SOCKS 5.
func (g *Guest) route(p *Process, c net.Conn) {
	c.SetDeadline(time.Now().Add(30 * time.Second))
	r := bufio.NewReader(c)
	const version, noPassword, connect, ipv4, byName, ipv6 = 5, 0, 1, 1, 3, 4
	hello := make([]byte, 2)
	if _, err := io.ReadFull(r, hello); err != nil || hello[0] != version {
		return
	}
	if _, err := io.CopyN(io.Discard, r, int64(hello[1])); err != nil {
		return
	}
	c.Write([]byte{version, noPassword}) // the socket is private
	request := make([]byte, 4)
	if _, err := io.ReadFull(r, request); err != nil || request[0] != version {
		return
	}
	size := map[byte]int{ipv4: 4, ipv6: 16}[request[3]]
	if request[3] == byName {
		n, err := r.ReadByte()
		if err != nil {
			return
		}
		request, size = append(request, n), int(n)
	}
	rest := make([]byte, size+2)
	if _, err := io.ReadFull(r, rest); err != nil || size == 0 {
		return
	}
	host, port := string(rest[:size]), rest[size:]
	if a, ok := netip.AddrFromSlice(rest[:size]); ok && request[3] != byName {
		host = a.String()
	}
	c.SetDeadline(time.Time{})
	if request[1] == connect && isLocalhost(host) {
		if f := g.forwards.at(int(binary.BigEndian.Uint16(port))); f != nil {
			f.carry(c, r, func(err error) {
				const reached, unreachable = 0, 4
				code := byte(reached)
				if err != nil {
					code = unreachable
				}
				c.Write([]byte{version, code, 0, ipv4, 0, 0, 0, 0, 0, 0})
			})
			return
		}
		if request[3] == byName {
			const name = "localhost"
			request[4] = byte(len(name))
			rest = append([]byte(name), port...)
		}
	}
	guest, err := p.dialBrowser()
	if err != nil {
		return
	}
	defer guest.Close()
	guest.SetDeadline(time.Now().Add(30 * time.Second))
	guest.Write([]byte{version, 1, noPassword})
	if _, err := io.ReadFull(guest, make([]byte, 2)); err != nil {
		return
	}
	guest.Write(append(request, rest...))
	guest.SetDeadline(time.Time{})
	control.Relay(struct {
		io.Reader
		io.Writer
	}{r, c}, guest)
}

// --- forwards that are kept ---

// KeptForward is a forward that opens with its workspace.
type KeptForward struct {
	Port
	Local int `json:"local"`
}

// openInterval is how often it tries to open a kept forward whose port another
// program has.
const openInterval = 5 * time.Second

func (g *Guest) kept() []KeptForward {
	if g.Kept == nil {
		return nil
	}
	return g.Kept()
}

// keepForwards opens the kept forwards while p runs. They do not wait for the
// cluster: a connection asks it for the address.
func (g *Guest) keepForwards(p *Process) {
	for {
		g.openKept(p)
		select {
		case <-p.done:
			return
		case <-time.After(openInterval):
		}
	}
}

func (g *Guest) openKept(p *Process) {
	fs := &g.forwards
	fs.opening.Lock()
	defer fs.opening.Unlock()
	waiting := map[int]string{}
	for _, k := range g.kept() {
		if k.check() != nil || fs.at(k.Local) != nil {
			continue
		}
		l, err := listenLocal(k.Local)
		if err != nil {
			waiting[k.Local] = err.Error()
			continue
		}
		g.open(&forward{guest: g, proc: p, listener: l, Forward: Forward{Port: k.Port, Local: k.Local}, conns: map[net.Conn]struct{}{}})
	}
	fs.mu.Lock()
	fs.waiting = waiting
	fs.mu.Unlock()
}

// Forwards lists the open forwards, and the kept ones that could not be opened.
func (g *Guest) Forwards() []Forward {
	kept := g.kept()
	all := g.forwards.list()
	for i := range all {
		for _, k := range kept {
			all[i].Kept = all[i].Kept || k.Local == all[i].Local && k.Port == all[i].Port
		}
	}
	g.forwards.mu.Lock()
	defer g.forwards.mu.Unlock()
	for _, k := range kept {
		open := false
		for _, f := range all {
			open = open || f.Local == k.Local
		}
		if why := g.forwards.waiting[k.Local]; !open && why != "" {
			all = append(all, Forward{Port: k.Port, Local: k.Local, Kept: true, Problem: why})
		}
	}
	return all
}

// stopForwards closes those that are not kept.
func (g *Guest) stopForwards() {
	kept := map[int]bool{}
	for _, k := range g.kept() {
		kept[k.Local] = true
	}
	g.forwards.stop(func(f *forward) bool { return !kept[f.Local] })
}
