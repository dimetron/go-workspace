//go:build !darwin

package natwatch

import (
	"errors"
	"syscall"
)

func bindToInterface(syscall.RawConn, int) error {
	return errors.New("binding a socket to an interface is done on macOS only")
}
