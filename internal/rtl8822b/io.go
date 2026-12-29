// Package rtl8822b drives the Realtek RTL8822BU 802.11ac radio from user space.
// It is a partial port of the Linux rtw88 driver (dual GPL-2.0 OR
// BSD-3-Clause, used here under BSD-3-Clause; see LICENSE.rtw88). Constant
// names follow rtw88 so that the two can be compared side by side.
package rtl8822b

import (
	"errors"
	"fmt"
	"math/bits"
	"time"

	"go-workspace/internal/usb"
)

const (
	usbRequest  = 0x05
	ioTimeout   = time.Second
	pollTimeout = 500 * time.Millisecond
)

// The register helpers keep the first error in c.err and then do nothing, so
// that long register sequences stay readable. Each step checks c.err at its end.

func (c *Chip) control(typ uint8, addr uint32, b []byte) {
	if c.err != nil {
		return
	}
	n, err := c.dev.Control(usb.Setup{RequestType: typ, Request: usbRequest, Value: uint16(addr)}, b, ioTimeout)
	if err == nil && n != len(b) {
		err = fmt.Errorf("short transfer, %d of %d bytes", n, len(b))
	}
	if err != nil {
		c.err = fmt.Errorf("register %#04x: %w", addr, err)
	}
}

// access is one register transfer. The chip needs a dummy write to 0x4E0
// after each access to the always-on section (rtw_usb_reg_sec).
func (c *Chip) access(typ uint8, addr uint32, b []byte) {
	c.control(typ, addr, b)
	if addr <= 0xff || addr >= 0x1000 && addr <= 0x10ff {
		c.control(0x40, 0x4e0, b[:1])
	}
}

func (c *Chip) read(addr uint32, size int) uint32 {
	var b [4]byte
	c.access(0xc0, addr, b[:size])
	if c.err != nil {
		return 0
	}
	return le.Uint32(b[:])
}

func (c *Chip) write(addr uint32, size int, v uint32) {
	var b [4]byte
	le.PutUint32(b[:], v)
	c.access(0x40, addr, b[:size])
}

func (c *Chip) read8(a uint32) uint32      { return c.read(a, 1) }
func (c *Chip) read16(a uint32) uint32     { return c.read(a, 2) }
func (c *Chip) read32(a uint32) uint32     { return c.read(a, 4) }
func (c *Chip) write8(a uint32, v uint32)  { c.write(a, 1, v) }
func (c *Chip) write16(a uint32, v uint32) { c.write(a, 2, v) }
func (c *Chip) write32(a uint32, v uint32) { c.write(a, 4, v) }

func (c *Chip) set8(a uint32, v uint32)  { c.write8(a, c.read8(a)|v) }
func (c *Chip) clr8(a uint32, v uint32)  { c.write8(a, c.read8(a)&^v) }
func (c *Chip) set16(a uint32, v uint32) { c.write16(a, c.read16(a)|v) }
func (c *Chip) set32(a uint32, v uint32) { c.write32(a, c.read32(a)|v) }
func (c *Chip) clr32(a uint32, v uint32) { c.write32(a, c.read32(a)&^v) }

// replace puts v into the field that mask selects.
func replace(old, mask, v uint32) uint32 {
	return old&^mask | v<<bits.TrailingZeros32(mask)&mask
}

func (c *Chip) mask8(a, mask, v uint32)  { c.write8(a, replace(c.read8(a), mask, v)) }
func (c *Chip) mask32(a, mask, v uint32) { c.write32(a, replace(c.read32(a), mask, v)) }

// maskBoth writes the same field for RF paths A and B.
func (c *Chip) maskBoth(a, mask, v uint32) {
	c.mask32(a, mask, v)
	c.mask32(a+0x200, mask, v)
}

func (c *Chip) field(a, mask uint32) uint32 {
	return c.read32(a) & mask >> bits.TrailingZeros32(mask)
}

// poll waits until the bits of mask in a register equal want.
func (c *Chip) poll(what string, addr uint32, size int, mask, want uint32) {
	deadline := time.Now().Add(pollTimeout)
	for c.err == nil {
		v := c.read(addr, size)
		if c.err == nil && v&mask == want {
			return
		}
		if time.Now().After(deadline) {
			c.fail("%s: register %#04x is %#x, want %#x in mask %#x", what, addr, v, want, mask)
		}
	}
}

func (c *Chip) fail(format string, args ...any) {
	if c.err == nil {
		c.err = fmt.Errorf(format, args...)
	}
}

// ErrFirmware reports a firmware file that this driver cannot load.
var ErrFirmware = errors.New("rtl8822b: bad firmware image")

const rfMask = 0xfffff

func (c *Chip) readRF(path int, addr uint32) uint32 {
	return c.read32([...]uint32{0x2800, 0x2c00}[path]+addr&0xff<<2) & rfMask
}

func (c *Chip) writeRF(path int, addr, mask, v uint32) {
	if mask != rfMask {
		v = replace(c.readRF(path, addr), mask, v)
	}
	c.write32([...]uint32{0xc90, 0xe90}[path], addr&0xff<<20|v&rfMask)
}
