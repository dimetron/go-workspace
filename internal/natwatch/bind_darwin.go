package natwatch

import (
	"syscall"

	"golang.org/x/sys/unix"
)

// bindToInterface has the system use one interface for a socket, whatever the
// routing table says. If the interface is gone, the socket gets no route.
func bindToInterface(raw syscall.RawConn, index int) error {
	var inner error
	if err := raw.Control(func(fd uintptr) {
		inner = unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_BOUND_IF, index)
	}); err != nil {
		return err
	}
	return inner
}
