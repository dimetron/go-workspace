package guest

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"go-workspace/internal/control"
)

func TestIsLocalhost(t *testing.T) {
	for host, want := range map[string]bool{
		"localhost": true, "shop.localhost": true, "Shop.LocalHost.": true, "127.0.0.1": true, "127.1.2.3": true, "::1": true, "::ffff:127.0.0.1": true,
		"example.com": false, "localhost.example.com": false, "notlocalhost": false, "10.0.2.15": false, "": false,
	} {
		if isLocalhost(host) != want {
			t.Errorf("%q: want %v", host, want)
		}
	}
}

// TestKeptForward uses a stand-in for the guest's proxy that connects to a test
// server, and says what it was asked for.
func TestKeptForward(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "f") // a Unix socket has a short path
	if err != nil {
		t.Skip(err)
	}
	defer os.RemoveAll(dir)
	p := &Process{dir: dir, done: make(chan struct{})}
	web := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { fmt.Fprint(rw, r.Host) }))
	defer web.Close()
	proxy, err := net.Listen("unix", p.browserSocket())
	if err != nil {
		t.Skip(err)
	}
	defer proxy.Close()
	asked := make(chan string, 20)
	go func() {
		for {
			c, err := proxy.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				io.ReadFull(c, make([]byte, 3))
				c.Write([]byte{5, 0})
				b := make([]byte, 4)
				io.ReadFull(c, b)
				var host string
				if b[3] == 3 {
					n := make([]byte, 1)
					io.ReadFull(c, n)
					name := make([]byte, n[0])
					io.ReadFull(c, name)
					host = string(name)
				} else {
					ip := make([]byte, 4)
					io.ReadFull(c, ip)
					host = net.IP(ip).String()
				}
				port := make([]byte, 2)
				io.ReadFull(c, port)
				asked <- net.JoinHostPort(host, strconv.Itoa(int(port[0])<<8|int(port[1])))
				to, err := net.Dial("tcp", web.Listener.Addr().String())
				if err != nil {
					return
				}
				defer to.Close()
				c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
				control.Relay(c, to)
			}()
		}
	}()

	busy, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	defer busy.Close()
	local := busy.Addr().(*net.TCPAddr).Port
	service := Port{Kind: "service", Namespace: "default", Name: "web", Port: 80}
	kept := []KeptForward{{Port: service, Local: local}}
	g := New(Config{Kept: func() []KeptForward { return kept }}, Net{})
	g.proc = p

	g.openKept(p)
	if f := g.Forwards(); len(f) != 1 || !f[0].Kept || !strings.Contains(f[0].Problem, "in use") {
		t.Fatalf("while another program has the port: %+v", f)
	}
	busy.Close()
	g.openKept(p)
	g.openKept(p) // it is open already
	if f := g.Forwards(); len(f) != 1 || !f[0].Kept || f[0].Problem != "" {
		t.Fatalf("with a free port: %+v", f)
	}
	f := g.forwards.at(local)
	f.mu.Lock()
	f.address = netip.MustParseAddrPort("10.43.0.9:80") // the cluster would tell
	f.mu.Unlock()

	// tab does what a browser tab does.
	tab := func(address string) string {
		t.Helper()
		client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, Dial: func(_, to string) (net.Conn, error) {
			c, err := g.BrowserProxy()
			if err != nil {
				return nil, err
			}
			host, port, _ := net.SplitHostPort(to)
			n, _ := strconv.Atoi(port)
			req := []byte{5, 1, 0, 5, 1, 0, 3, byte(len(host))}
			if ip := net.ParseIP(host).To4(); ip != nil {
				req = append(req[:6], 1)
				host = string(ip)
			}
			c.Write(append(append(req, host...), byte(n>>8), byte(n)))
			answer := make([]byte, 12)
			if _, err := io.ReadFull(c, answer); err != nil || answer[3] != 0 {
				return nil, fmt.Errorf("answer %v, %v", answer, err)
			}
			return c, nil
		}}}
		r, err := client.Get("http://" + address)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return string(b)
	}
	own := fmt.Sprintf("shop.localhost:%d", local)
	for _, c := range []struct{ address, asked string }{
		{own, "10.43.0.9:80"},
		{fmt.Sprintf("127.0.0.1:%d", local), "10.43.0.9:80"},
		{"shop.localhost:1", "localhost:1"}, // a server in the workspace
		{"localhost:1", "localhost:1"},
		{fmt.Sprintf("example.com:%d", local), fmt.Sprintf("example.com:%d", local)},
	} {
		if got := tab(c.address); got != c.address {
			t.Errorf("%s: the server saw %q", c.address, got)
		}
		if got := <-asked; got != c.asked {
			t.Errorf("%s: went to %s, want %s", c.address, got, c.asked)
		}
	}
	// A browser of the Mac.
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	r, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d", local))
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if got := <-asked; got != "10.43.0.9:80" {
		t.Error("from the Mac: went to", got)
	}

	g.stopForwards()
	if g.forwards.at(local) == nil {
		t.Error("a kept forward ended with the cluster")
	}
	kept = nil
	if slices.ContainsFunc(g.Forwards(), func(f Forward) bool { return f.Kept }) {
		t.Error("still kept")
	}
	g.StopForward(local)
	g.openKept(p)
	if f := g.Forwards(); len(f) != 0 {
		t.Errorf("after the stop: %+v", f)
	}
	close(p.done)
}
