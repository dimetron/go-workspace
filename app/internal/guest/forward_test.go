package guest

import (
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParsePorts(t *testing.T) {
	ports, err := parsePorts([]byte(`{"items":[
	{"kind":"Pod","metadata":{"name":"web-1","namespace":"default"},"status":{"phase":"Running","podIP":"10.42.0.5"},
	 "spec":{"containers":[{"ports":[{"containerPort":80,"protocol":"TCP"},{"containerPort":53,"protocol":"UDP"}]},{}]}},
	{"kind":"Pod","metadata":{"name":"gone","namespace":"default"},"status":{"phase":"Succeeded"},"spec":{"containers":[{"ports":[{"containerPort":1}]}]}},
	{"kind":"Service","metadata":{"name":"web","namespace":"default"},"spec":{"clusterIP":"10.43.0.9","ports":[{"port":5432,"name":"db"},{"port":443}]}},
	{"kind":"Service","metadata":{"name":"none","namespace":"default"},"spec":{"clusterIP":"None","ports":[{"port":1}]}},
	{"kind":"Service","metadata":{"name":"--evil","namespace":"default"},"spec":{"clusterIP":"10.43.0.9","ports":[{"port":1}]}}]}`))
	want := []Port{{"service", "default", "web", 443, "", "https"}, {"service", "default", "web", 5432, "db", ""}, {"pod", "default", "web-1", 80, "", "http"}}
	if err != nil || len(ports) != len(want) {
		t.Fatalf("%+v %v", ports, err)
	}
	for i := range want {
		if ports[i] != want[i] {
			t.Errorf("got %+v, want %+v", ports[i], want[i])
		}
	}
	for _, bad := range []Port{{Kind: "node", Namespace: "a", Name: "b", Port: 1}, {Kind: "pod", Namespace: "a", Name: "-o", Port: 1},
		{Kind: "pod", Namespace: "a b", Name: "b", Port: 1}, {Kind: "pod", Namespace: "a", Name: "b;c", Port: 1}, {Kind: "pod", Namespace: "a", Name: "b", Port: 70000}} {
		if bad.check() == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestListenLocal(t *testing.T) {
	for _, address := range []string{"127.0.0.1:0", ":0"} { // the second would let us in
		l, err := net.Listen("tcp", address)
		if err != nil {
			t.Skip(err)
		}
		port := l.Addr().(*net.TCPAddr).Port
		if taken, err := listenLocal(port); err == nil {
			taken.Close()
			t.Errorf("took port %d from a program on %s", port, address)
		} else if !strings.Contains(err.Error(), "in use") {
			t.Error(err)
		}
		l.Close()
		free, err := listenLocal(port)
		if err != nil {
			t.Fatal(err)
		}
		if a := free.Addr().(*net.TCPAddr); !a.IP.Equal(net.IPv4(127, 0, 0, 1)) || a.Port != port {
			t.Error("listens on", a)
		}
		free.Close()
	}
	if _, err := listenLocal(81); err == nil || !strings.Contains(err.Error(), "1024") {
		t.Error(err)
	}
}

func mustAddrPort(s string) netip.AddrPort { return netip.MustParseAddrPort(s) }

// TestForward carries a connection through a stand-in for the guest's proxy.
func TestForward(t *testing.T) {
	p := &Process{dir: t.TempDir(), done: make(chan struct{})}
	if len(p.browserSocket()) > 100 { // the limit for a Unix socket
		dir, err := os.MkdirTemp("/tmp", "f")
		if err != nil {
			t.Skip(err)
		}
		defer os.RemoveAll(dir)
		p.dir = dir
	}
	proxy, err := net.Listen("unix", filepath.Clean(p.browserSocket()))
	if err != nil {
		t.Skip(err)
	}
	defer proxy.Close()
	asked := make(chan string, 10)
	go func() {
		for {
			c, err := proxy.Accept()
			if err != nil {
				return
			}
			go func() {
				b := make([]byte, 10)
				io.ReadFull(c, b[:3])
				c.Write([]byte{5, 0})
				io.ReadFull(c, b)
				asked <- net.IP(b[4:8]).String()
				c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
				io.Copy(c, c) // until the client has sent everything
				c.Close()
			}()
		}
	}()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	f := &forward{proc: p, listener: l, conns: map[net.Conn]struct{}{}, resolved: time.Now()}
	f.address = mustAddrPort("10.43.0.9:80")
	fs := &forwards{open: []*forward{f}}
	go f.serve()
	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	c.SetDeadline(time.Now().Add(5 * time.Second))
	c.Write([]byte("hello"))
	c.(*net.TCPConn).CloseWrite()
	if b, err := io.ReadAll(c); string(b) != "hello" || err != nil {
		t.Errorf("%q %v", b, err)
	}
	if a := <-asked; a != "10.43.0.9" {
		t.Error("asked for", a)
	}
	c, _ = net.Dial("tcp", l.Addr().String())
	c.SetDeadline(time.Now().Add(5 * time.Second))
	c.Write([]byte("x"))
	io.ReadFull(c, make([]byte, 1))
	fs.stopAll()
	if _, err := c.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Error("a connection outlives its forward:", err)
	}
	if _, err := net.Dial("tcp", l.Addr().String()); err == nil || len(fs.list()) != 0 {
		t.Error("the port is still open")
	}
}
