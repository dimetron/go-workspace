package usb

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

// comObj is a COM style object from IOUSBLib. Its first word points at a table
// of function pointers.
type comObj struct{ vt *[64]uintptr }

// Slots in the IOUSBLib tables, from offsetof() on the SDK's version 500
// structs. Published interface versions are frozen ABI.
const (
	comQueryInterface = 1
	comRelease        = 3

	devCreateInterfaceIterator = 28

	ifOpen              = 8
	ifClose             = 9
	ifGetNumEndpoints   = 19
	ifGetPipeProperties = 26
	ifAbortPipe         = 28
	ifReadPipe          = 31
	ifWritePipe         = 32
	ifControlRequestTO  = 37
	ifReadPipeTO        = 39
	ifWritePipeTO       = 40
	ifClearStallBoth    = 45
)

// UUIDs from IOUSBLib.h and IOCFPlugIn.h.
const (
	uuidDeviceClient    = "9dc7b7809ec011d4a54f000a27052861"
	uuidInterfaceClient = "2d9786c69ef311d4ad51000a27052861"
	uuidPlugIn          = "c244e858109c11d491d40050e4c6426f"
	uuidDevice500       = "a33cf0474b5b48e2b57d0207fceae13b"
	uuidInterface500    = "6c0d38c3b0934ea7809b09fb5dddac16"
)

//go:uintptrescapes
func (o *comObj) call(slot int, args ...uintptr) uint32 {
	var a [8]uintptr
	copy(a[:], args)
	return uint32(ccall(o.vt[slot], uintptr(unsafe.Pointer(o)),
		a[0], a[1], a[2], a[3], a[4], a[5], a[6], a[7]))
}

// faultSignals are raised by the thread itself and must stay deliverable:
// SIGILL, SIGTRAP, SIGABRT, SIGFPE, SIGBUS and SIGSEGV.
const faultSignals = 1<<3 | 1<<4 | 1<<5 | 1<<7 | 1<<9 | 1<<10

// transfer is call for functions that wait for the device. A signal that
// reaches a thread inside IOKit makes the transfer fail with kIOReturnAborted,
// and the Go scheduler sends SIGURG to threads all the time. So keep signals
// away from this thread; the kernel gives them to another one.
//
//go:uintptrescapes
func (d *iokitDevice) transfer(slot int, args ...uintptr) uint32 {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	const sigBlock, sigSetMask = 1, 3
	set, old := ^uint32(faultSignals), uint32(0)
	ccall(d.api.pthread_sigmask, sigBlock, uintptr(unsafe.Pointer(&set)), uintptr(unsafe.Pointer(&old)))
	rc := d.intf.call(slot, args...)
	ccall(d.api.pthread_sigmask, sigSetMask, uintptr(unsafe.Pointer(&old)), 0)
	return rc
}

// uuidWords splits a UUID into the two registers that carry a 16-byte struct
// passed by value.
func uuidWords(s string) (lo, hi uintptr) {
	b, _ := hex.DecodeString(s)
	return uintptr(binary.LittleEndian.Uint64(b)), uintptr(binary.LittleEndian.Uint64(b[8:]))
}

func (a *api) uuid(s string) uintptr {
	lo, hi := uuidWords(s)
	return ccall(a.CFUUIDCreateFromUUIDBytes, 0, lo, hi)
}

// plugin loads the IOUSBLib user client for service and returns interface iid.
func (a *api) plugin(service uint32, client, iid string) (*comObj, error) {
	ct, pt := a.uuid(client), a.uuid(uuidPlugIn)
	defer ccall(a.CFRelease, ct)
	defer ccall(a.CFRelease, pt)
	var p, out *comObj
	var score int32
	if rc := uint32(ccall(a.IOCreatePlugInInterfaceForService, uintptr(service), ct, pt,
		uintptr(unsafe.Pointer(&p)), uintptr(unsafe.Pointer(&score)))); rc != 0 {
		return nil, ioErr(rc)
	}
	lo, hi := uuidWords(iid)
	hr := p.call(comQueryInterface, lo, hi, uintptr(unsafe.Pointer(&out)))
	ccall(a.IODestroyPlugInInterface, uintptr(unsafe.Pointer(p)))
	if hr != 0 || out == nil {
		return nil, fmt.Errorf("usb: IOUSBLib interface %s unavailable (%#x)", iid, hr)
	}
	return out, nil
}

// property reads one integer registry property of an IOKit service.
func (a *api) property(service uint32, name string) (int64, bool) {
	key := ccall(a.CFStringCreateWithCString, 0, uintptr(cstr(name)), 0x08000100 /* UTF-8 */)
	defer ccall(a.CFRelease, key)
	num := ccall(a.IORegistryEntryCreateCFProperty, uintptr(service), key, 0, 0)
	if num == 0 {
		return 0, false
	}
	defer ccall(a.CFRelease, num)
	var v int64
	ok := ccall(a.CFNumberGetValue, num, 4 /* kCFNumberSInt64Type */, uintptr(unsafe.Pointer(&v)))
	return v, ok&0xff != 0
}

// find returns the first device service that matches id. The caller releases it.
func (a *api) find(id ID) (uint32, error) {
	m := ccall(a.IOServiceMatching, uintptr(cstr("IOUSBHostDevice")))
	var it uint32
	if rc := uint32(ccall(a.IOServiceGetMatchingServices, 0, m, uintptr(unsafe.Pointer(&it)))); rc != 0 {
		return 0, ioErr(rc)
	}
	defer ccall(a.IOObjectRelease, uintptr(it))
	for {
		s := uint32(ccall(a.IOIteratorNext, uintptr(it)))
		if s == 0 {
			return 0, ErrNotFound
		}
		v, _ := a.property(s, "idVendor")
		p, _ := a.property(s, "idProduct")
		l, _ := a.property(s, "locationID")
		if v == int64(id.Vendor) && p == int64(id.Product) && (id.Location == 0 || uint32(l) == id.Location) {
			return s, nil
		}
		ccall(a.IOObjectRelease, uintptr(s))
	}
}

type iokitDevice struct {
	api       *api
	dev, intf *comObj
	desc      []byte
	pipes     map[uint8]uintptr // endpoint address to pipe index

	closed atomic.Bool
	// inflight lets Close wait until no thread is inside a transfer.
	inflight sync.RWMutex
}

// Open claims interface 0 of the matching device without root or a kernel
// extension. It works because macOS ships no driver for vendor-class radios.
func Open(id ID) (Device, error) {
	d, err := open(id)
	if err != nil {
		return nil, fmt.Errorf("open %04x:%04x: %w", id.Vendor, id.Product, err)
	}
	return d, nil
}

func open(id ID) (_ *iokitDevice, err error) {
	a, err := loadAPI()
	if err != nil {
		return nil, err
	}
	s, err := a.find(id)
	if err != nil {
		return nil, err
	}
	d := &iokitDevice{api: a, pipes: map[uint8]uintptr{}}
	d.dev, err = a.plugin(s, uuidDeviceClient, uuidDevice500)
	ccall(a.IOObjectRelease, uintptr(s))
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			d.Close()
		}
	}()

	request := [4]uint16{0xffff, 0xffff, 0xffff, 0xffff} // kIOUSBFindInterfaceDontCare
	var it uint32
	if rc := d.dev.call(devCreateInterfaceIterator, uintptr(unsafe.Pointer(&request)), uintptr(unsafe.Pointer(&it))); rc != 0 {
		return nil, ioErr(rc)
	}
	is := uint32(ccall(a.IOIteratorNext, uintptr(it)))
	ccall(a.IOObjectRelease, uintptr(it))
	if is == 0 {
		return nil, ErrNotFound
	}
	intf, err := a.plugin(is, uuidInterfaceClient, uuidInterface500)
	ccall(a.IOObjectRelease, uintptr(is))
	if err != nil {
		return nil, err
	}
	if rc := intf.call(ifOpen); rc != 0 {
		intf.call(comRelease)
		return nil, ioErr(rc)
	}
	d.intf = intf

	var n uint8
	if rc := intf.call(ifGetNumEndpoints, uintptr(unsafe.Pointer(&n))); rc != 0 {
		return nil, ioErr(rc)
	}
	for i := uintptr(1); i <= uintptr(n); i++ {
		var dir, num, typ, interval uint8
		var mps uint16
		if rc := intf.call(ifGetPipeProperties, i, uintptr(unsafe.Pointer(&dir)), uintptr(unsafe.Pointer(&num)),
			uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&mps)), uintptr(unsafe.Pointer(&interval))); rc != 0 {
			return nil, ioErr(rc)
		}
		if dir == 1 { // kUSBIn
			num |= 0x80
		}
		d.pipes[num] = i
	}
	return d, d.readDescriptors()
}

func (d *iokitDevice) readDescriptors() error {
	get := func(typ uint16, n int) ([]byte, error) {
		b := make([]byte, n)
		got, err := d.Control(Setup{0x80, 6, typ << 8, 0}, b, time.Second)
		return b[:got], err
	}
	dev, err := get(1, 18)
	if err != nil {
		return fmt.Errorf("read device descriptor: %w", err)
	}
	head, err := get(2, 9)
	if err != nil || len(head) < 9 {
		return fmt.Errorf("read configuration header: %w", errors.Join(err, ErrStall))
	}
	cfg, err := get(2, int(head[2])|int(head[3])<<8)
	if err != nil {
		return fmt.Errorf("read configuration descriptor: %w", err)
	}
	d.desc = append(dev, cfg...)
	return nil
}

func (d *iokitDevice) Descriptors() []byte { return d.desc }

// millis rounds up, because IOKit reads zero as "no timeout".
func millis(t time.Duration) uint32 { return uint32((t + time.Millisecond - 1) / time.Millisecond) }

func (d *iokitDevice) enter() error {
	d.inflight.RLock()
	if d.closed.Load() {
		d.inflight.RUnlock()
		return ErrGone
	}
	return nil
}

// devRequestTO mirrors IOUSBDevRequestTO.
type devRequestTO struct {
	requestType, request uint8
	value, index, length uint16
	data                 unsafe.Pointer
	done                 uint32
	noData, completion   uint32
}

func (d *iokitDevice) Control(s Setup, data []byte, timeout time.Duration) (int, error) {
	if len(data) > 0xffff {
		return 0, fmt.Errorf("usb: control transfer of %d bytes", len(data))
	}
	if err := d.enter(); err != nil {
		return 0, err
	}
	defer d.inflight.RUnlock()
	r := &devRequestTO{s.RequestType, s.Request, s.Value, s.Index, uint16(len(data)),
		unsafe.Pointer(unsafe.SliceData(data)), 0, millis(timeout), millis(timeout)}
	rc := d.transfer(ifControlRequestTO, 0, uintptr(unsafe.Pointer(r)))
	runtime.KeepAlive(data)
	return min(int(r.done), len(data)), ioErr(rc)
}

func (d *iokitDevice) pipe(ep uint8) (uintptr, error) {
	p, ok := d.pipes[ep]
	if !ok {
		return 0, fmt.Errorf("usb: no endpoint %#02x", ep)
	}
	return p, d.enter()
}

func (d *iokitDevice) Bulk(ep uint8, data []byte, timeout time.Duration) (int, error) {
	p, err := d.pipe(ep)
	if err != nil {
		return 0, err
	}
	defer d.inflight.RUnlock()
	n := uint32(len(data))
	ms := uintptr(millis(timeout))
	buf := unsafe.Pointer(unsafe.SliceData(data))
	var rc uint32
	switch {
	case ep&0x80 != 0 && ms != 0:
		rc = d.transfer(ifReadPipeTO, p, uintptr(buf), uintptr(unsafe.Pointer(&n)), ms, ms)
	case ep&0x80 != 0:
		rc = d.transfer(ifReadPipe, p, uintptr(buf), uintptr(unsafe.Pointer(&n)))
	case ms != 0:
		rc = d.transfer(ifWritePipeTO, p, uintptr(buf), uintptr(n), ms, ms)
	default:
		rc = d.transfer(ifWritePipe, p, uintptr(buf), uintptr(n))
	}
	if rc != 0 {
		return 0, ioErr(rc)
	}
	return int(n), nil
}

func (d *iokitDevice) Abort(ep uint8) error {
	p, err := d.pipe(ep)
	if err != nil {
		return err
	}
	defer d.inflight.RUnlock()
	return ioErr(d.intf.call(ifAbortPipe, p))
}

func (d *iokitDevice) ClearHalt(ep uint8) error {
	p, err := d.pipe(ep)
	if err != nil {
		return err
	}
	defer d.inflight.RUnlock()
	return ioErr(d.transfer(ifClearStallBoth, p))
}

func (d *iokitDevice) Close() error {
	if d.closed.Swap(true) {
		return nil
	}
	// New transfers are refused from here on. Abort until the ones already
	// inside IOKit have drained, since one may be about to submit.
	for !d.inflight.TryLock() {
		for _, p := range d.pipes {
			d.intf.call(ifAbortPipe, p)
		}
		time.Sleep(time.Millisecond)
	}
	defer d.inflight.Unlock()
	if d.intf != nil {
		d.intf.call(ifClose)
		d.intf.call(comRelease)
	}
	d.dev.call(comRelease)
	return nil
}

func ioErr(rc uint32) error {
	switch rc {
	case 0:
		return nil
	case 0xe0004051, 0xe00002d6: // kIOUSBTransactionTimeout, kIOReturnTimeout
		return ErrTimeout
	case 0xe000404f: // kIOUSBPipeStalled
		return ErrStall
	case 0xe00002c0, 0xe00002d9: // kIOReturnNoDevice, kIOReturnNotAttached
		return ErrGone
	case 0xe00002c5: // kIOReturnExclusiveAccess
		return ErrBusy
	case 0xe00002f0: // kIOReturnNotFound
		return ErrNotFound
	case 0xe00002eb: // kIOReturnAborted
		return ErrAborted
	}
	return fmt.Errorf("usb: IOKit error %#08x", rc)
}
