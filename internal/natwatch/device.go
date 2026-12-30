package natwatch

import (
	"z.gfire.dev/gvx/pkg/context"
	"z.gfire.dev/gvx/pkg/sentry/kernel"
	"z.gfire.dev/gvx/pkg/sentry/kernel/auth"
	"z.gfire.dev/gvx/pkg/sentry/vfs"
)

// DevicePath is a device that does nothing but be opened. gvx gives extensions
// no access to its kernel, but the device learns it from whoever opens it. So it
// has to be opened once before programs can be told apart.
const DevicePath = "/dev/netwatch"

// Open implements vfs.Device.
func (o *owners) Open(ctx context.Context, mnt *vfs.Mount, d *vfs.Dentry, opts vfs.OpenOptions) (*vfs.FileDescription, error) {
	if k := kernel.KernelFromContext(ctx); k != nil {
		o.kernel.CompareAndSwap(nil, k)
	}
	h := &handle{}
	if err := h.vfsfd.Init(h, opts.Flags, auth.CredentialsFromContext(ctx), mnt, d, &vfs.FileDescriptionOptions{
		UseDentryMetadata: true, SpecialFile: true, DenyPRead: true, DenyPWrite: true,
	}); err != nil {
		return nil, err
	}
	return &h.vfsfd, nil
}

// handle is the open device. It cannot be read or written.
type handle struct {
	vfsfd vfs.FileDescription
	vfs.FileDescriptionDefaultImpl
	vfs.DentryMetadataFileDescriptionImpl
	vfs.NoLockFD
}

func (h *handle) Release(context.Context) {}
