package usb

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"go-workspace/internal/usbfs"
)

type usbfsDevice struct {
	f    *os.File
	fd   uintptr
	desc []byte
}

// Open finds the device in sysfs and claims interface 0 through usbfs.
// Location is a macOS concept and is ignored.
func Open(id ID) (Device, error) {
	dirs, _ := filepath.Glob("/sys/bus/usb/devices/*/idVendor")
	for _, p := range dirs {
		attr := func(name string, base int) int {
			b, _ := os.ReadFile(filepath.Join(filepath.Dir(p), name))
			v, _ := strconv.ParseInt(strings.TrimSpace(string(b)), base, 32)
			return int(v)
		}
		if attr("idVendor", 16) != int(id.Vendor) || attr("idProduct", 16) != int(id.Product) {
			continue
		}
		return openNode("/dev/" + usbfs.DevPath(attr("busnum", 10), attr("devnum", 10)))
	}
	return nil, fmt.Errorf("open %04x:%04x: %w", id.Vendor, id.Product, ErrNotFound)
}

func openNode(path string) (Device, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	d := &usbfsDevice{f: f, fd: f.Fd()}
	buf := make([]byte, 4096)
	n, err := f.Read(buf)
	if err == nil {
		var iface uint32
		d.desc = buf[:n]
		_, err = d.ioctl(usbfs.IoctlClaimInterface, unsafe.Pointer(&iface))
	}
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("claim %s: %w", path, err)
	}
	return d, nil
}

func (d *usbfsDevice) ioctl(req uintptr, arg unsafe.Pointer) (int, error) {
	for {
		n, _, e := syscall.Syscall(syscall.SYS_IOCTL, d.fd, req, uintptr(arg))
		switch e {
		case 0:
			return int(n), nil
		case syscall.EINTR: // the Go runtime's preemption signals land here
			continue
		case syscall.ETIMEDOUT:
			return 0, ErrTimeout
		case syscall.EPIPE:
			return 0, ErrStall
		case syscall.ENODEV, syscall.ESHUTDOWN:
			return 0, ErrGone
		case syscall.EBUSY:
			return 0, ErrBusy
		}
		return 0, e
	}
}

func dataPtr(b []byte) uint64 { return uint64(uintptr(unsafe.Pointer(unsafe.SliceData(b)))) }

func millis(t time.Duration) uint32 { return uint32((t + time.Millisecond - 1) / time.Millisecond) }

func (d *usbfsDevice) Control(s Setup, data []byte, timeout time.Duration) (int, error) {
	// The kernel ABI hides the data pointer in an integer, so pin it.
	var p runtime.Pinner
	defer p.Unpin()
	if len(data) > 0 {
		p.Pin(&data[0])
	}
	c := usbfs.Control{RequestType: s.RequestType, Request: s.Request, Value: s.Value, Index: s.Index,
		Length: uint16(len(data)), Timeout: millis(timeout), Data: dataPtr(data)}
	return d.ioctl(usbfs.IoctlControl, unsafe.Pointer(&c.Marshal()[0]))
}

func (d *usbfsDevice) Bulk(ep uint8, data []byte, timeout time.Duration) (int, error) {
	var p runtime.Pinner
	defer p.Unpin()
	if len(data) > 0 {
		p.Pin(&data[0])
	}
	t := usbfs.Bulk{Endpoint: uint32(ep), Length: uint32(len(data)), Timeout: millis(timeout), Data: dataPtr(data)}
	return d.ioctl(usbfs.IoctlBulk, unsafe.Pointer(&t.Marshal()[0]))
}

// Abort is a no-op: usbfs cannot cancel another thread's synchronous
// transfer. Callers that need to stop use bounded timeouts.
func (d *usbfsDevice) Abort(uint8) error { return nil }

func (d *usbfsDevice) ClearHalt(ep uint8) error {
	v := uint32(ep)
	_, err := d.ioctl(usbfs.IoctlClearHalt, unsafe.Pointer(&v))
	return err
}

func (d *usbfsDevice) Descriptors() []byte { return d.desc }

func (d *usbfsDevice) Close() error {
	if err := d.f.Close(); !errors.Is(err, os.ErrClosed) {
		return err
	}
	return nil
}
