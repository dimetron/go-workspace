package proxy

import (
	"bufio"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// guest is the proxy in a workspace, where every name leads to target.
func guest(target string) Dial {
	return func(workspace string) (net.Conn, error) {
		if workspace == "stopped" {
			return nil, errors.New("the guest is not running")
		}
		a, b := net.Pipe()
		go func() {
			defer b.Close()
			hello := make([]byte, 3)
			io.ReadFull(b, hello)
			go b.Write([]byte{5, 0})
			head := make([]byte, 5)
			io.ReadFull(b, head)
			rest := make([]byte, int(head[4])+2)
			io.ReadFull(b, rest)
			if strings.HasPrefix(string(rest), "nowhere") {
				b.Write([]byte{5, 4, 0, 1, 0, 0, 0, 0, 0, 0})
				return
			}
			c, err := net.Dial("tcp", target)
			if err != nil {
				return
			}
			defer c.Close()
			b.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
			go io.Copy(c, b)
			io.Copy(b, c)
		}()
		return a, nil
	}
}

func TestProxies(t *testing.T) {
	site := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		io.WriteString(rw, r.Host+r.URL.Path+" "+r.Header.Get("Proxy-Connection"))
	}))
	defer site.Close()
	target := site.Listener.Addr().String()
	file := filepath.Join(t.TempDir(), "proxies.json")
	p, err := New(file, guest(target))
	if err != nil {
		t.Fatal(err)
	}
	if s := p.Proxy("a"); s.On || s.Address != "" {
		t.Fatal("on from the start: ", s)
	}
	s, err := p.SetProxy("a", true)
	if err != nil || !s.On || !strings.HasPrefix(s.Address, "127.0.0.1:") {
		t.Fatal(s, err)
	}

	client := func(scheme string) *http.Client {
		return &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, Proxy: http.ProxyURL(&url.URL{Scheme: scheme, Host: s.Address})}}
	}
	for _, scheme := range []string{"http", "socks5h"} {
		resp, err := client(scheme).Get("http://only.there/x")
		if err != nil {
			t.Fatal(scheme, err)
		}
		b, _ := io.ReadAll(resp.Body)
		if string(b) != "only.there/x " {
			t.Errorf("%s: %q", scheme, b)
		}
	}
	if resp, err := client("http").Get("http://nowhere/"); err != nil || resp.StatusCode != http.StatusBadGateway {
		t.Error(resp, err)
	}
	// What a page in a browser can send.
	if resp, err := http.Get("http://" + s.Address + "/x"); err != nil || resp.StatusCode != http.StatusBadRequest {
		t.Error(resp, err)
	}
	// CONNECT, with the first bytes for the other side in the same packet.
	c, err := net.Dial("tcp", s.Address)
	if err != nil {
		t.Fatal(err)
	}
	c.SetDeadline(time.Now().Add(5 * time.Second))
	io.WriteString(c, "CONNECT only.there:80 HTTP/1.1\r\nHost: only.there:80\r\n\r\nGET /y HTTP/1.0\r\nHost: z\r\n\r\n")
	b, _ := io.ReadAll(bufio.NewReader(c))
	if !strings.Contains(string(b), " 200 ") || !strings.HasSuffix(string(b), "z/y ") {
		t.Errorf("CONNECT: %q", b)
	}

	// It opens again on the same port with the app.
	p.mu.Lock()
	p.open["a"].close()
	p.mu.Unlock()
	if p, err = New(file, guest(target)); err != nil || p.Proxy("a") != s {
		t.Fatal(p.Proxy("a"), err)
	}
	idle, _ := net.Dial("tcp", s.Address)
	idle.Write([]byte{5})
	time.Sleep(50 * time.Millisecond)
	if off, err := p.SetProxy("a", false); err != nil || off != (State{}) {
		t.Error(off, err)
	}
	idle.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadAll(idle); errors.Is(err, os.ErrDeadlineExceeded) {
		t.Error("a connection outlives the proxy")
	}
	if _, err := net.Dial("tcp", s.Address); err == nil {
		t.Error("the port is still open")
	}
}

func TestConnect(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, err := l.Accept()
		if err == nil {
			io.WriteString(c, "SSH-2.0-x")
			c.Close()
		}
	}()
	p, _ := New(filepath.Join(t.TempDir(), "p"), guest(l.Addr().String()))
	c, err := p.Connect("a", "host.internal:22")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(c); string(b) != "SSH-2.0-x" {
		t.Errorf("%q", b)
	}
	for _, bad := range []string{"nowhere:22", "x", "x:0", ":22", "x:99999", strings.Repeat("x", 300) + ":22"} {
		if _, err := p.Connect("a", bad); err == nil {
			t.Error("connected to", bad)
		}
	}
	if _, err := p.Connect("stopped", "x:22"); err == nil {
		t.Error("connected through a stopped workspace")
	}
}
