package usbproxy

import (
	"encoding/binary"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"z.gfire.dev/gvx/pkg/context"
	"z.gfire.dev/gvx/pkg/errors/linuxerr"
	"z.gfire.dev/gvx/pkg/hostarch"
	"z.gfire.dev/gvx/pkg/sentry/arch"
	"z.gfire.dev/gvx/pkg/sentry/kernel/auth"
	"z.gfire.dev/gvx/pkg/sentry/vfs"
	"z.gfire.dev/gvx/pkg/usermem"
	"z.gfire.dev/gvx/pkg/waiter"

	"go-workspace/internal/usb"
	"go-workspace/internal/usbfs"
)

// maxURBs bounds the queued URBs of one file, and so the host memory and
// goroutines that a guest can make the sentry hold.
const maxURBs = 64

// Linux errno values stored in URB status fields. These are guest numbers;
// the host's unix package would give the macOS ones.
const (
	lENOENT    = 2
	lEIO       = 5
	lENODEV    = 19
	lEPIPE     = 32
	lETIMEDOUT = 110
)

// node is the character device behind /dev/bus/usb/BBB/DDD.
type node struct {
	dev  usb.Device
	desc []byte

	mu    sync.Mutex
	owner *handle // holder of interface 0, nil when free

	transfers, bytesIn, bytesOut atomic.Uint64
}

// Open implements vfs.Device.Open.
func (n *node) Open(ctx context.Context, mnt *vfs.Mount, d *vfs.Dentry, opts vfs.OpenOptions) (*vfs.FileDescription, error) {
	f := &handle{node: n}
	if err := f.vfsfd.Init(f, opts.Flags, auth.CredentialsFromContext(ctx), mnt, d, &vfs.FileDescriptionOptions{
		UseDentryMetadata: true,
		SpecialFile:       true,
	}); err != nil {
		return nil, err
	}
	return &f.vfsfd, nil
}

// handle is one open usbfs file.
type handle struct {
	vfsfd vfs.FileDescription
	vfs.FileDescriptionDefaultImpl
	vfs.DentryMetadataFileDescriptionImpl
	vfs.NoLockFD

	node  *node
	queue waiter.Queue

	mu      sync.Mutex
	off     int64
	pending map[hostarch.Addr]*urb
	done    []*urb
}

// urb is one asynchronous transfer. buf is private to the transfer goroutine
// until the URB moves to handle.done.
type urb struct {
	addr      hostarch.Addr // guest struct, also the URB's identity
	dst       hostarch.Addr // where IN data goes on reap
	ep        uint8
	buf       []byte
	in        bool
	n         int
	err       error
	discarded bool
}

// Release implements vfs.FileDescriptionImpl.Release.
func (f *handle) Release(context.Context) {
	f.mu.Lock()
	for _, u := range f.pending {
		u.discarded = true
		_ = f.node.dev.Abort(u.ep)
	}
	f.mu.Unlock()
	f.release()
}

func (f *handle) claim() error {
	f.node.mu.Lock()
	defer f.node.mu.Unlock()
	if f.node.owner != nil && f.node.owner != f {
		return linuxerr.EBUSY
	}
	f.node.owner = f
	return nil
}

func (f *handle) release() bool {
	f.node.mu.Lock()
	defer f.node.mu.Unlock()
	if f.node.owner != f {
		return false
	}
	f.node.owner = nil
	return true
}

// Read returns the raw descriptors, as usbfs does.
func (f *handle) Read(ctx context.Context, dst usermem.IOSequence, opts vfs.ReadOptions) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, err := f.PRead(ctx, dst, f.off, opts)
	f.off += n
	return n, err
}

// PRead implements vfs.FileDescriptionImpl.PRead.
func (f *handle) PRead(ctx context.Context, dst usermem.IOSequence, off int64, _ vfs.ReadOptions) (int64, error) {
	if off < 0 {
		return 0, linuxerr.EINVAL
	}
	if off >= int64(len(f.node.desc)) {
		return 0, nil
	}
	n, err := dst.CopyOut(ctx, f.node.desc[off:])
	return int64(n), err
}

// Seek implements vfs.FileDescriptionImpl.Seek.
func (f *handle) Seek(_ context.Context, off int64, whence int32) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch whence {
	case 0:
	case 1:
		off += f.off
	default:
		return 0, linuxerr.EINVAL
	}
	if off < 0 {
		return 0, linuxerr.EINVAL
	}
	f.off = off
	return off, nil
}

// Readiness reports a reapable URB as writable, as usbfs does.
func (f *handle) Readiness(mask waiter.EventMask) waiter.EventMask {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.done) > 0 {
		return mask & waiter.WritableEvents
	}
	return 0
}

func (f *handle) EventRegister(e *waiter.Entry) error { f.queue.EventRegister(e); return nil }
func (f *handle) EventUnregister(e *waiter.Entry)     { f.queue.EventUnregister(e) }
func (f *handle) Epollable() bool                     { return true }

// Ioctl implements vfs.FileDescriptionImpl.Ioctl.
func (f *handle) Ioctl(ctx context.Context, uio usermem.IO, _ uintptr, args arch.SyscallArguments) (uintptr, error) {
	arg := args[2].Pointer()
	switch args[1].Uint() {
	case usbfs.IoctlControl:
		return f.control(ctx, uio, arg)
	case usbfs.IoctlBulk:
		return f.bulk(ctx, uio, arg)
	case usbfs.IoctlSubmitURB:
		return 0, f.submit(ctx, uio, arg)
	case usbfs.IoctlReapURB:
		return 0, f.reap(ctx, uio, arg, true)
	case usbfs.IoctlReapURBNDelay:
		return 0, f.reap(ctx, uio, arg, false)
	case usbfs.IoctlDiscardURB:
		return 0, f.discard(arg)
	case usbfs.IoctlClaimInterface, usbfs.IoctlDisconnectClaim:
		// Both structs start with the interface number.
		if err := onlyInterface0(ctx, uio, arg); err != nil {
			return 0, err
		}
		return 0, f.claim()
	case usbfs.IoctlReleaseInterface:
		if err := onlyInterface0(ctx, uio, arg); err != nil {
			return 0, err
		}
		if !f.release() {
			return 0, linuxerr.EINVAL
		}
		return 0, nil
	case usbfs.IoctlSetInterface:
		b, err := copyIn(ctx, uio, arg, 8)
		if err != nil {
			return 0, err
		}
		if le.Uint64(b) != 0 { // interface 0, alternate 0 is the only one
			return 0, linuxerr.EINVAL
		}
		return 0, nil
	case usbfs.IoctlSetConfiguration:
		b, err := copyIn(ctx, uio, arg, 4)
		if err != nil {
			return 0, err
		}
		if le.Uint32(b) != uint32(f.node.desc[18+5]) {
			return 0, linuxerr.EINVAL
		}
		return 0, nil
	case usbfs.IoctlClearHalt, usbfs.IoctlResetEP:
		b, err := copyIn(ctx, uio, arg, 4)
		if err != nil {
			return 0, err
		}
		if err := f.claim(); err != nil {
			return 0, err
		}
		return 0, errno(f.node.dev.ClearHalt(uint8(le.Uint32(b))))
	case usbfs.IoctlGetDriver, usbfs.IoctlIoctl:
		// No kernel driver is ever bound, which is what libusb asks here.
		return 0, linuxerr.ENODATA
	case usbfs.IoctlConnectInfo:
		return 0, copyOut(ctx, uio, arg, le.AppendUint64(nil, devNum))
	case usbfs.IoctlGetCapabilities:
		return 0, copyOut(ctx, uio, arg, le.AppendUint32(nil, usbfs.CapReapAfterDisconnect))
	case usbfs.IoctlGetSpeed:
		return 3, nil // USB_SPEED_HIGH
	case usbfs.IoctlReset:
		// Re-enumeration would drop the host claim made before lockdown.
		return 0, linuxerr.EOPNOTSUPP
	}
	return 0, linuxerr.ENOTTY
}

func onlyInterface0(ctx context.Context, uio usermem.IO, arg hostarch.Addr) error {
	b, err := copyIn(ctx, uio, arg, 4)
	if err != nil {
		return err
	}
	if le.Uint32(b) != 0 {
		return linuxerr.ENOENT
	}
	return nil
}

type result struct {
	n   int
	err error
}

// maxUninterruptible bounds how long a signalled task waits for a transfer.
const maxUninterruptible = 5 * time.Second

// wait runs a host transfer off the task goroutine so that signals can
// interrupt it. It returns only once the transfer no longer uses its buffer.
//
// Cancelling a write can leave part of it in the device, and a caller that
// sees EINTR sends all of it again. Go programs get signals constantly from
// their own scheduler. So a transfer that has a timeout is allowed to finish,
// and only a fatal signal cancels it early.
func wait(ctx context.Context, timeout time.Duration, abort func(), run func() (int, error)) (int, error) {
	var r result
	done := make(chan struct{})
	go func() {
		r.n, r.err = run()
		close(done)
	}()
	if err := ctx.Block(done); err != nil {
		if timeout > 0 && !ctx.Killed() {
			ctx.UninterruptibleSleepStart()
			select {
			case <-done:
			case <-time.After(maxUninterruptible):
				abort()
			}
			ctx.UninterruptibleSleepFinish()
		} else {
			abort()
		}
		<-done
	}
	return r.n, errno(r.err)
}

func (f *handle) control(ctx context.Context, uio usermem.IO, arg hostarch.Addr) (uintptr, error) {
	b, err := copyIn(ctx, uio, arg, usbfs.TransferSize)
	if err != nil {
		return 0, err
	}
	var c usbfs.Control
	c.Unmarshal(b)
	s := usb.Setup{RequestType: c.RequestType, Request: c.Request, Value: c.Value, Index: c.Index}
	if s.RequestType&0x1f == 1 || s.RequestType&0x60 == 0x40 {
		// Interface and vendor requests need the interface.
		if err := f.claim(); err != nil {
			return 0, err
		}
	}
	buf := make([]byte, c.Length)
	if !s.In() {
		if buf, err = copyIn(ctx, uio, hostarch.Addr(c.Data), int(c.Length)); err != nil {
			return 0, err
		}
	}
	// Register accesses finish in about 100us, so a bounded transfer runs on
	// the task goroutine. Control transfers without a timeout get a cap.
	timeout := time.Duration(c.Timeout) * time.Millisecond
	if timeout == 0 || timeout > 5*time.Second {
		timeout = 5 * time.Second
	}
	n, err := f.node.dev.Control(s, buf, timeout)
	f.node.account(s.In(), n)
	if err != nil {
		return 0, errno(err)
	}
	if s.In() {
		err = copyOut(ctx, uio, hostarch.Addr(c.Data), buf[:n])
	}
	return uintptr(n), err
}

func (f *handle) bulk(ctx context.Context, uio usermem.IO, arg hostarch.Addr) (uintptr, error) {
	b, err := copyIn(ctx, uio, arg, usbfs.TransferSize)
	if err != nil {
		return 0, err
	}
	var t usbfs.Bulk
	t.Unmarshal(b)
	if t.Length > usbfs.MaxTransfer {
		return 0, linuxerr.EINVAL
	}
	if err := f.claim(); err != nil {
		return 0, err
	}
	ep, in := uint8(t.Endpoint), t.Endpoint&0x80 != 0
	buf := make([]byte, t.Length)
	if !in {
		if buf, err = copyIn(ctx, uio, hostarch.Addr(t.Data), int(t.Length)); err != nil {
			return 0, err
		}
	}
	timeout := time.Duration(t.Timeout) * time.Millisecond
	n, err := wait(ctx, timeout, func() { _ = f.node.dev.Abort(ep) }, func() (int, error) {
		return f.node.dev.Bulk(ep, buf, timeout)
	})
	f.node.account(in, n)
	if err != nil {
		return 0, err
	}
	if in {
		err = copyOut(ctx, uio, hostarch.Addr(t.Data), buf[:n])
	}
	return uintptr(n), err
}

func (f *handle) submit(ctx context.Context, uio usermem.IO, arg hostarch.Addr) error {
	b, err := copyIn(ctx, uio, arg, usbfs.URBSize)
	if err != nil {
		return err
	}
	var t usbfs.URB
	t.Unmarshal(b)
	if t.BufferLength < 0 || t.BufferLength > usbfs.MaxTransfer {
		return linuxerr.EINVAL
	}
	if err := f.claim(); err != nil {
		return err
	}
	u := &urb{addr: arg, dst: hostarch.Addr(t.Buffer), ep: t.Endpoint, in: t.Endpoint&0x80 != 0}
	raw, err := copyIn(ctx, uio, u.dst, int(t.BufferLength))
	if err != nil {
		return err
	}
	var run func() (int, error)
	switch t.Type {
	case usbfs.URBBulk, usbfs.URBInterrupt:
		u.buf = raw
		run = func() (int, error) { return f.node.dev.Bulk(u.ep, u.buf, 0) }
	case usbfs.URBControl:
		if len(raw) < 8 || int(le.Uint16(raw[6:])) > len(raw)-8 {
			return linuxerr.EINVAL
		}
		s := usb.Setup{RequestType: raw[0], Request: raw[1], Value: le.Uint16(raw[2:]), Index: le.Uint16(raw[4:])}
		u.in, u.ep = s.In(), 0
		u.dst += 8
		u.buf = raw[8 : 8+int(le.Uint16(raw[6:]))]
		run = func() (int, error) { return f.node.dev.Control(s, u.buf, 5*time.Second) }
	default:
		return linuxerr.EINVAL // isochronous: this device has no such endpoint
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.pending)+len(f.done) >= maxURBs {
		return linuxerr.ENOMEM
	}
	if _, dup := f.pending[arg]; dup {
		return linuxerr.EINVAL
	}
	if f.pending == nil {
		f.pending = map[hostarch.Addr]*urb{}
	}
	f.pending[arg] = u
	go func() {
		n, err := run()
		f.node.account(u.in, n)
		f.mu.Lock()
		u.n, u.err = n, err
		delete(f.pending, arg)
		f.done = append(f.done, u)
		f.mu.Unlock()
		f.queue.Notify(waiter.WritableEvents)
	}()
	return nil
}

// discard cancels a URB. IOKit can only abort a whole pipe, so other URBs that
// are queued on the same endpoint complete as cancelled too.
func (f *handle) discard(arg hostarch.Addr) error {
	f.mu.Lock()
	u, ok := f.pending[arg]
	if ok {
		u.discarded = true
	}
	f.mu.Unlock()
	if !ok {
		return linuxerr.EINVAL
	}
	return errno(f.node.dev.Abort(u.ep))
}

func (f *handle) pop() *urb {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.done) == 0 {
		return nil
	}
	u := f.done[0]
	f.done = f.done[1:]
	return u
}

func (f *handle) reap(ctx context.Context, uio usermem.IO, arg hostarch.Addr, block bool) error {
	u := f.pop()
	if u == nil && !block {
		return linuxerr.EAGAIN
	}
	if u == nil {
		e, ch := waiter.NewChannelEntry(waiter.WritableEvents)
		f.queue.EventRegister(&e)
		defer f.queue.EventUnregister(&e)
		for {
			if u = f.pop(); u != nil {
				break
			}
			if err := ctx.Block(ch); err != nil {
				return linuxerr.EINTR
			}
		}
	}
	if u.in && u.n > 0 {
		if err := copyOut(ctx, uio, u.dst, u.buf[:u.n]); err != nil {
			return err
		}
	}
	if err := copyOut(ctx, uio, u.addr+usbfs.URBStatusOffset, le.AppendUint32(nil, uint32(u.status()))); err != nil {
		return err
	}
	if err := copyOut(ctx, uio, u.addr+usbfs.URBActualLenOffset, le.AppendUint32(nil, uint32(u.n))); err != nil {
		return err
	}
	return copyOut(ctx, uio, arg, le.AppendUint64(nil, uint64(u.addr)))
}

func (u *urb) status() int32 {
	switch {
	case u.err == nil:
		return 0
	case u.discarded, errors.Is(u.err, usb.ErrAborted):
		return -lENOENT
	case errors.Is(u.err, usb.ErrStall):
		return -lEPIPE
	case errors.Is(u.err, usb.ErrGone):
		return -lENODEV
	case errors.Is(u.err, usb.ErrTimeout):
		return -lETIMEDOUT
	}
	return -lEIO
}

func (n *node) account(in bool, bytes int) {
	n.transfers.Add(1)
	if in {
		n.bytesIn.Add(uint64(bytes))
	} else {
		n.bytesOut.Add(uint64(bytes))
	}
}

// errno maps a transfer error to what usbfs returns.
func errno(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, usb.ErrTimeout):
		return linuxerr.ETIMEDOUT
	case errors.Is(err, usb.ErrStall):
		return linuxerr.EPIPE
	case errors.Is(err, usb.ErrGone):
		return linuxerr.ENODEV
	case errors.Is(err, usb.ErrAborted):
		return linuxerr.EINTR
	}
	return linuxerr.EIO
}

var le = binary.LittleEndian

func copyIn(ctx context.Context, uio usermem.IO, addr hostarch.Addr, n int) ([]byte, error) {
	b := make([]byte, n)
	if n == 0 {
		return b, nil
	}
	_, err := uio.CopyIn(ctx, addr, b, usermem.IOOpts{})
	return b, err
}

func copyOut(ctx context.Context, uio usermem.IO, addr hostarch.Addr, b []byte) error {
	if len(b) == 0 {
		return nil
	}
	_, err := uio.CopyOut(ctx, addr, b, usermem.IOOpts{})
	return err
}
