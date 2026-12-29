// Package usbfs describes the Linux usbdevice_fs ioctl ABI
// (include/uapi/linux/usbdevice_fs.h) on 64-bit little-endian machines. The
// host proxy decodes it and the guest client encodes it, so both share it.
package usbfs

import (
	"encoding/binary"
	"strconv"
)

// ioctl numbers.
const (
	IoctlControl          = 0xC0185500
	IoctlBulk             = 0xC0185502
	IoctlResetEP          = 0x80045503
	IoctlSetInterface     = 0x80085504
	IoctlSetConfiguration = 0x80045505
	IoctlGetDriver        = 0x41045508
	IoctlSubmitURB        = 0x8038550A
	IoctlDiscardURB       = 0x0000550B
	IoctlReapURB          = 0x4008550C
	IoctlReapURBNDelay    = 0x4008550D
	IoctlClaimInterface   = 0x8004550F
	IoctlReleaseInterface = 0x80045510
	IoctlConnectInfo      = 0x40085511
	IoctlIoctl            = 0xC0105512
	IoctlReset            = 0x00005514
	IoctlClearHalt        = 0x80045515
	IoctlGetCapabilities  = 0x8004551A
	IoctlDisconnectClaim  = 0x8108551B
	IoctlGetSpeed         = 0x0000551F
)

// CapZeroPacket and CapReapAfterDisconnect are GET_CAPABILITIES bits.
const (
	CapZeroPacket          = 0x01
	CapReapAfterDisconnect = 0x10
)

// Major is the character device major of /dev/bus/usb nodes.
const Major = 189

// MaxTransfer bounds one transfer, as usbfs_memory_mb does on Linux.
const MaxTransfer = 1 << 20

// TransferSize is the size of both usbdevfs_ctrltransfer and
// usbdevfs_bulktransfer.
const TransferSize = 24

// Control is struct usbdevfs_ctrltransfer.
type Control struct {
	RequestType, Request uint8
	Value, Index, Length uint16
	Timeout              uint32 // milliseconds, 0 waits forever
	Data                 uint64
}

func (c *Control) Marshal() []byte {
	b := make([]byte, TransferSize)
	b[0], b[1] = c.RequestType, c.Request
	le.PutUint16(b[2:], c.Value)
	le.PutUint16(b[4:], c.Index)
	le.PutUint16(b[6:], c.Length)
	le.PutUint32(b[8:], c.Timeout)
	le.PutUint64(b[16:], c.Data)
	return b
}

func (c *Control) Unmarshal(b []byte) {
	*c = Control{b[0], b[1], le.Uint16(b[2:]), le.Uint16(b[4:]), le.Uint16(b[6:]), le.Uint32(b[8:]), le.Uint64(b[16:])}
}

// Bulk is struct usbdevfs_bulktransfer.
type Bulk struct {
	Endpoint, Length, Timeout uint32
	Data                      uint64
}

func (t *Bulk) Marshal() []byte {
	b := make([]byte, TransferSize)
	le.PutUint32(b, t.Endpoint)
	le.PutUint32(b[4:], t.Length)
	le.PutUint32(b[8:], t.Timeout)
	le.PutUint64(b[16:], t.Data)
	return b
}

func (t *Bulk) Unmarshal(b []byte) {
	*t = Bulk{le.Uint32(b), le.Uint32(b[4:]), le.Uint32(b[8:]), le.Uint64(b[16:])}
}

// URB types.
const (
	URBInterrupt = 1
	URBControl   = 2
	URBBulk      = 3
)

// URBSize is sizeof(struct usbdevfs_urb). Status and ActualLength are the
// fields that the kernel writes back.
const (
	URBSize            = 56
	URBStatusOffset    = 4
	URBActualLenOffset = 28
)

// URB is the input half of struct usbdevfs_urb.
type URB struct {
	Type, Endpoint uint8
	Flags          uint32
	Buffer         uint64
	BufferLength   int32
}

func (u *URB) Unmarshal(b []byte) {
	*u = URB{b[0], b[1], le.Uint32(b[8:]), le.Uint64(b[16:]), int32(le.Uint32(b[24:]))}
}

var le = binary.LittleEndian

// Minor returns the character device minor of a bus and device number.
func Minor(bus, dev int) uint32 { return uint32((bus-1)*128 + dev - 1) }

// DevPath returns the device node path relative to /dev.
func DevPath(bus, dev int) string { return "bus/usb/" + pad3(bus) + "/" + pad3(dev) }

func pad3(n int) string {
	s := strconv.Itoa(n)
	for len(s) < 3 {
		s = "0" + s
	}
	return s
}
