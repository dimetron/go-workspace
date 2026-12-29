package natwatch

import (
	"errors"
	"fmt"
	"net"
	"time"
)

// socketPair makes the two ends of a stream, as the link wants. Windows has no
// such call, so it is a connection to itself. Another program could connect
// first, hence the look at the address.
func socketPair() (guest, mac net.Conn, err error) {
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return nil, nil, fmt.Errorf("phone link: %w", err)
	}
	defer l.Close()
	if guest, err = net.Dial("tcp4", l.Addr().String()); err != nil {
		return nil, nil, fmt.Errorf("phone link: %w", err)
	}
	l.SetDeadline(time.Now().Add(5 * time.Second))
	for {
		if mac, err = l.Accept(); err != nil {
			guest.Close()
			return nil, nil, errors.Join(errors.New("phone link"), err)
		}
		if mac.RemoteAddr().String() == guest.LocalAddr().String() {
			return guest, mac, nil
		}
		mac.Close()
	}
}
