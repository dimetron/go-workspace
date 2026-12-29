// Package usb defines the small USB contract shared by the host (IOKit) and
// guest (usbfs) sides of go-workspace. The radio driver only sees Device, so the
// same driver code runs on macOS directly and inside the gvx Linux guest.
package usb

import (
	"errors"
	"time"
)

// Errors that both backends map their native codes onto.
var (
	ErrTimeout  = errors.New("usb: transfer timed out")
	ErrStall    = errors.New("usb: endpoint stalled")
	ErrGone     = errors.New("usb: device disconnected")
	ErrBusy     = errors.New("usb: device claimed by another process")
	ErrNotFound = errors.New("usb: device not found")
	ErrAborted  = errors.New("usb: transfer aborted")
)

// ID selects one device. Location is optional (0 matches any port).
type ID struct {
	Vendor, Product uint16
	Location        uint32
}

// Setup is the USB control transfer setup stage without wLength, which is
// always len(data).
type Setup struct {
	RequestType uint8
	Request     uint8
	Value       uint16
	Index       uint16
}

// In reports whether the data stage flows from device to host.
func (s Setup) In() bool { return s.RequestType&0x80 != 0 }

// Device is one claimed USB interface. All methods are safe for concurrent
// use. A zero timeout means wait forever.
type Device interface {
	Control(s Setup, data []byte, timeout time.Duration) (int, error)
	// Bulk transfers on endpoint address ep; bit 7 selects IN.
	Bulk(ep uint8, data []byte, timeout time.Duration) (int, error)
	// Abort cancels all transfers pending on ep.
	Abort(ep uint8) error
	ClearHalt(ep uint8) error
	// Descriptors returns the raw device descriptor followed by the active
	// configuration descriptor, the format of a usbfs node.
	Descriptors() []byte
	Close() error
}

// Endpoint is a parsed endpoint descriptor.
type Endpoint struct {
	Address    uint8
	Attributes uint8
	MaxPacket  uint16
}

// Endpoints parses every endpoint out of a Descriptors blob.
func Endpoints(desc []byte) []Endpoint {
	var eps []Endpoint
	for len(desc) >= 2 {
		n := int(desc[0])
		if n < 2 || n > len(desc) {
			break
		}
		if desc[1] == 5 && n >= 7 {
			eps = append(eps, Endpoint{desc[2], desc[3], uint16(desc[4]) | uint16(desc[5])<<8})
		}
		desc = desc[n:]
	}
	return eps
}
