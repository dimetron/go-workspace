package inguest

import (
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strconv"
	"time"
)

type dialFunc func(ctx context.Context, network, address string) (net.Conn, error)

// proxy serves a SOCKS5 proxy that follows the guest's routes and DNS. It
// prints a line when it is ready for connections.
func proxy(ctx context.Context, socket string, stdout io.Writer) error {
	dialer := net.Dialer{Timeout: 15 * time.Second}
	if err := serveProxy(ctx, socket, dialer.DialContext); err != nil {
		return err
	}
	fmt.Fprintln(stdout, "ready")
	<-ctx.Done()
	return nil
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
