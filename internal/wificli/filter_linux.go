package wificli

import (
	"errors"
	"io/fs"
	"os"

	"golang.org/x/sys/unix"
)

// The device that applies the network policy to the WiFi link. It is part of
// the guest's kernel, on the Mac's side; see internal/natwatch.
const (
	filterDevice = "/dev/netwatch"
	fromGuest    = 0
	toGuest      = 1
)

// filter is nil if the guest has no network policy.
type filter struct{ *os.File }

func openFilter() (*filter, error) {
	fd, err := unix.Open(filterDevice, unix.O_RDWR|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: filterDevice, Err: err}
	}
	return &filter{os.NewFile(uintptr(fd), filterDevice)}, nil
}

func (f *filter) Close() {
	if f != nil {
		f.File.Close()
	}
}

// permits asks about a frame that the guest sends. If the answer is no, the
// device has the frame now, and may return it later through run.
func (f *filter) permits(frame []byte) bool {
	if f == nil {
		return true
	}
	_, err := f.Write(append([]byte{fromGuest}, frame...))
	return err == nil
}

// received shows the device a frame from the network.
func (f *filter) received(frame []byte) {
	if f != nil {
		f.Write(append([]byte{toGuest}, frame...))
	}
}

// run passes on what comes out of the device until it is closed.
func (f *filter) run(send, deliver func([]byte)) {
	if f == nil {
		return
	}
	buf := make([]byte, 4096)
	for {
		n, err := f.Read(buf)
		if err != nil || n < 1 {
			return
		}
		if buf[0] == toGuest {
			deliver(buf[1:n])
		} else {
			send(buf[1:n])
		}
	}
}
