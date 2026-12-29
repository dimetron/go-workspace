package natwatch

import (
	"sync"

	"z.gfire.dev/gvx/pkg/context"
	"z.gfire.dev/gvx/pkg/errors/linuxerr"
	"z.gfire.dev/gvx/pkg/sentry/kernel"
	"z.gfire.dev/gvx/pkg/sentry/kernel/auth"
	"z.gfire.dev/gvx/pkg/sentry/vfs"
	"z.gfire.dev/gvx/pkg/usermem"
	"z.gfire.dev/gvx/pkg/waiter"

	"go-workspace/internal/framefilter"
)

// DevicePath is the device that `wifi connect` passes its frames through. A
// written frame has the direction in front. If the write succeeds, the frame
// may go on; EPERM says that the filter has kept or refused it. Frames that the
// filter lets go later, and its own answers, are read in the same form.
//
// gvx gives extensions no access to its kernel, but the device learns it from
// whoever opens it. So it has to be opened once before programs can be told
// apart.
const DevicePath = "/dev/netwatch"

// Directions of a frame.
const (
	FromGuest = 0
	ToGuest   = 1
)

const (
	maxFrame  = 1 + 2048
	maxQueued = 512
)

// Open implements vfs.Device.
func (o *owners) Open(ctx context.Context, mnt *vfs.Mount, d *vfs.Dentry, opts vfs.OpenOptions) (*vfs.FileDescription, error) {
	if k := kernel.KernelFromContext(ctx); k != nil {
		o.kernel.CompareAndSwap(nil, k)
	}
	h := &handle{}
	h.filter = framefilter.New(o.watch, o.find, h.push)
	if err := h.vfsfd.Init(h, opts.Flags, auth.CredentialsFromContext(ctx), mnt, d, &vfs.FileDescriptionOptions{
		UseDentryMetadata: true, SpecialFile: true, DenyPRead: true, DenyPWrite: true,
	}); err != nil {
		return nil, err
	}
	return &h.vfsfd, nil
}

type handle struct {
	vfsfd vfs.FileDescription
	vfs.FileDescriptionDefaultImpl
	vfs.DentryMetadataFileDescriptionImpl
	vfs.NoLockFD

	filter *framefilter.Filter
	queue  waiter.Queue

	mu    sync.Mutex
	ready [][]byte
}

func (h *handle) push(toGuest bool, frame []byte) {
	direction := byte(FromGuest)
	if toGuest {
		direction = ToGuest
	}
	h.mu.Lock()
	if len(h.ready) < maxQueued {
		h.ready = append(h.ready, append([]byte{direction}, frame...))
	}
	h.mu.Unlock()
	h.queue.Notify(waiter.ReadableEvents)
}

func (h *handle) Release(context.Context) { h.filter.Close() }

func (h *handle) Write(ctx context.Context, src usermem.IOSequence, _ vfs.WriteOptions) (int64, error) {
	n := src.NumBytes()
	if n < 1 || n > maxFrame {
		return 0, linuxerr.EINVAL
	}
	b := make([]byte, n)
	if _, err := src.CopyIn(ctx, b); err != nil {
		return 0, err
	}
	if b[0] == ToGuest {
		h.filter.In(b[1:])
	} else if !h.filter.Out(b[1:]) {
		return 0, linuxerr.EPERM
	}
	return n, nil
}

func (h *handle) Read(ctx context.Context, dst usermem.IOSequence, _ vfs.ReadOptions) (int64, error) {
	h.mu.Lock()
	if len(h.ready) == 0 {
		h.mu.Unlock()
		return 0, linuxerr.ErrWouldBlock
	}
	b := h.ready[0]
	h.ready = h.ready[1:]
	h.mu.Unlock()
	n, err := dst.CopyOut(ctx, b)
	return int64(n), err
}

func (h *handle) Readiness(mask waiter.EventMask) waiter.EventMask {
	h.mu.Lock()
	defer h.mu.Unlock()
	ready := waiter.EventMask(waiter.WritableEvents)
	if len(h.ready) > 0 {
		ready |= waiter.ReadableEvents
	}
	return mask & ready
}

func (h *handle) EventRegister(e *waiter.Entry) error { h.queue.EventRegister(e); return nil }
func (h *handle) EventUnregister(e *waiter.Entry)     { h.queue.EventUnregister(e) }
func (h *handle) Epollable() bool                     { return true }
