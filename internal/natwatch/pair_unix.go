//go:build unix

package natwatch

import (
	"fmt"
	"net"
	"os"
	"syscall"
)

// socketPair makes the two ends of a stream, as the link wants.
func socketPair() (guest, mac net.Conn, err error) {
	syscall.ForkLock.RLock()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err == nil {
		syscall.CloseOnExec(fds[0])
		syscall.CloseOnExec(fds[1])
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil, nil, fmt.Errorf("phone link: %w", err)
	}
	var conns [2]net.Conn
	for i, fd := range fds {
		f := os.NewFile(uintptr(fd), "phone link")
		conns[i], err = net.FileConn(f)
		f.Close()
		if err != nil {
			return nil, nil, fmt.Errorf("phone link: %w", err)
		}
	}
	return conns[0], conns[1], nil
}
