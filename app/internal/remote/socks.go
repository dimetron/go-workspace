package remote

import (
	"bufio"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"strconv"
	"time"

	"go-workspace/internal/control"
)

// hostProxy speaks SOCKS5 on c, and connects over the network of this computer
// itself. `go-workspace-guest proxy` does the same in a workspace.
func hostProxy(c net.Conn) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(30 * time.Second))
	r := bufio.NewReader(c)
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
	c.Write([]byte{5, 0}) // the link has checked who it is
	req := read(4)
	if req == nil || req[0] != 5 {
		return
	}
	var host string
	switch req[3] {
	case 1:
		if a, ok := netip.AddrFromSlice(read(4)); ok {
			host = a.String()
		}
	case 4:
		if a, ok := netip.AddrFromSlice(read(16)); ok {
			host = a.String()
		}
	case 3:
		if n := read(1); n != nil {
			host = string(read(int(n[0])))
		}
	}
	port := read(2)
	if host == "" || port == nil {
		return
	}
	const connect, done, unreachable, unsupported = 1, 0, 4, 7
	answer := func(code byte) { c.Write([]byte{5, code, 0, 1, 0, 0, 0, 0, 0, 0}) }
	if req[1] != connect {
		answer(unsupported)
		return
	}
	out, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(port)))), 15*time.Second)
	if err != nil {
		answer(unreachable)
		return
	}
	defer out.Close()
	answer(done)
	c.SetDeadline(time.Time{})
	control.Relay(&control.BufferedConn{Conn: c, R: r}, out)
}
