package wificli

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

type dialFunc func(ctx context.Context, network, address string) (net.Conn, error)

// proxy serves a SOCKS5 proxy that follows the guest's routes and DNS. It
// prints a line when it is ready for connections.
func proxy(ctx context.Context, args []string, stdout io.Writer) error {
	if len(args) != 1 {
		return errors.New("usage: wifi proxy SOCKET")
	}
	dialer := net.Dialer{Timeout: 15 * time.Second}
	if err := serveProxy(ctx, args[0], dialer.DialContext); err != nil {
		return err
	}
	fmt.Fprintln(stdout, "ready")
	<-ctx.Done()
	return nil
}

// wifiDialer connects through the WiFi link only, whatever the routes say,
// and asks only the DNS servers of that network.
type wifiDialer struct{ servers atomic.Pointer[[]string] }

func (d *wifiDialer) dial(ctx context.Context, network, address string) (net.Conn, error) {
	bound := net.Dialer{Timeout: 15 * time.Second, Control: func(_, _ string, c syscall.RawConn) error {
		var err error
		if e := c.Control(func(fd uintptr) { err = unix.BindToDevice(int(fd), linkName) }); e != nil {
			return e
		}
		return err
	}}
	resolver := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		servers := d.servers.Load()
		if servers == nil || len(*servers) == 0 {
			return nil, errors.New("the network has no DNS server")
		}
		return bound.DialContext(ctx, network, net.JoinHostPort((*servers)[0], "53"))
	}}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	ips := []string{host}
	if _, err := netip.ParseAddr(host); err != nil {
		addrs, err := resolver.LookupNetIP(ctx, "ip4", host)
		if err != nil {
			return nil, err
		}
		ips = ips[:0]
		for _, a := range addrs {
			ips = append(ips, a.Unmap().String())
		}
	}
	for _, a := range ips {
		var conn net.Conn
		if conn, err = bound.DialContext(ctx, network, net.JoinHostPort(a, port)); err == nil {
			return conn, nil
		}
	}
	return nil, err
}

// probeURL answers with probeAnswer unless something on the way interferes.
const (
	probeURL    = "http://captive.apple.com/hotspot-detect.html"
	probeAnswer = "<BODY>Success</BODY>"
)

// probe finds out whether the network reaches the internet or wants a login.
func probe(ctx context.Context, d *wifiDialer) (internet, login string) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	client := http.Client{
		Transport:     &http.Transport{DialContext: d.dial, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, probeURL, nil)
	if err != nil {
		return "no", ""
	}
	resp, err := client.Do(req)
	if err != nil {
		return "no", ""
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode == http.StatusOK && strings.Contains(string(body), probeAnswer) {
		return "yes", ""
	}
	return "login", probeURL // the browser follows the redirect itself
}

// serveProxy runs a SOCKS5 proxy on a Unix socket until ctx ends.
func serveProxy(ctx context.Context, path string, dial dialFunc) error {
	os.Remove(path)
	l, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	context.AfterFunc(ctx, func() { l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				socks(ctx, conn, dial)
			}()
		}
	}()
	return nil
}

// socks serves one client that wants an outgoing TCP connection.
func socks(ctx context.Context, conn net.Conn, dial dialFunc) {
	conn.SetDeadline(time.Now().Add(30 * time.Second))
	r := bufio.NewReader(conn)
	read := func(n int) []byte {
		b := make([]byte, n)
		if _, err := io.ReadFull(r, b); err != nil {
			return nil
		}
		return b
	}
	hello := read(2)
	if hello == nil || hello[0] != 5 || read(int(hello[1])) == nil {
		return
	}
	conn.Write([]byte{5, 0}) // no authentication: the socket is private
	req := read(4)
	if req == nil || req[0] != 5 {
		return
	}
	var host string
	switch req[3] {
	case 1, 4:
		if a, ok := netip.AddrFromSlice(read(map[byte]int{1: 4, 4: 16}[req[3]])); ok {
			host = a.String()
		}
	case 3:
		if n := read(1); n != nil {
			host = string(read(int(n[0])))
		}
	}
	port := read(2)
	answer := func(code byte) { conn.Write([]byte{5, code, 0, 1, 0, 0, 0, 0, 0, 0}) }
	const connectCommand, unsupported, unreachable = 1, 7, 4
	if host == "" || port == nil {
		return
	}
	if req[1] != connectCommand {
		answer(unsupported)
		return
	}
	out, err := dial(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(port)))))
	if err != nil {
		answer(unreachable)
		return
	}
	defer out.Close()
	answer(0)
	conn.SetDeadline(time.Time{})
	go func() {
		io.Copy(out, r)
		if c, ok := out.(*net.TCPConn); ok {
			c.CloseWrite()
		}
	}()
	io.Copy(conn, out)
}
