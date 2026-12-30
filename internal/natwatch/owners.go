package natwatch

import (
	"context"
	"encoding/json"
	"iter"
	"net/netip"
	"path"
	"sync/atomic"

	"z.gfire.dev/gvx/pkg/abi/linux"
	gvcontext "z.gfire.dev/gvx/pkg/context"
	"z.gfire.dev/gvx/pkg/gvx"
	"z.gfire.dev/gvx/pkg/sentry/fsimpl/sys"
	"z.gfire.dev/gvx/pkg/sentry/kernel"
	"z.gfire.dev/gvx/pkg/sentry/mm"
	"z.gfire.dev/gvx/pkg/sentry/socket"
	"z.gfire.dev/gvx/pkg/sentry/vfs"

	"go-workspace/internal/netwatch"
)

// From the range for local use, where gvx itself counts up from 240.
const deviceMajor, deviceMinor = 254, 77

// owners finds the program that owns a connection, from outside the guest.
type owners struct {
	watch  *netwatch.Watcher
	kernel atomic.Pointer[kernel.Kernel]
	examiner
}

func (o *owners) Name() string { return "netwatch" }

func (o *owners) Validate(gvx.ValidationEnv) error { return nil }

func (o *owners) OpenPreLockdown(context.Context, gvx.PreLockdownEnv) (gvx.BoundExtension, error) {
	return o, nil
}

func (o *owners) NeedsHelperSpawn() bool                      { return false }
func (o *owners) LockdownRequirements() gvx.ExtensionLockdown { return gvx.ExtensionLockdown{} }
func (o *owners) CheckpointPolicy() gvx.CheckpointPolicy      { return gvx.CheckpointUnsupported }
func (o *owners) SysfsTopologies() []sys.TopologyAddition     { return nil }
func (o *owners) AbortPending()                               {}
func (o *owners) Close(bool) error                            { return nil }
func (o *owners) Stats() (json.RawMessage, error)             { return json.RawMessage("{}"), nil }
func (o *owners) Inspect() (json.RawMessage, error)           { return json.RawMessage("{}"), nil }

func (o *owners) AttachKernel(_ context.Context, env *gvx.KernelEnv) error {
	return env.VFS.RegisterDevice(vfs.CharDevice, deviceMajor, deviceMinor, o, &vfs.RegisterDeviceOptions{
		GroupName: "netwatch", Pathname: path.Base(DevicePath), FilePerms: 0o600,
	})
}

// find returns the process with a socket that is connected to dst,
// preferably one with the given local port. A container's port may be another
// one, because the guest translates its addresses. It is nil if there is none.
//
// A UDP socket can send without being connected, and one that serves many peers
// does, such as that of Tailscale. Then its port is all there is to go by. It
// counts only if all sockets with that port belong to the same program.
func (o *owners) find(protocol string, port uint16, dst netip.AddrPort) *netwatch.Process {
	if dst.Addr().IsLoopback() { // the guest knows the Mac by another address
		dst = netip.AddrPortFrom(gateway, dst.Port())
	}
	kind := linux.SockType(linux.SOCK_STREAM)
	if protocol == "udp" {
		kind = linux.SOCK_DGRAM
	}
	var other, sender candidate
	for by, s := range o.sockets(kind) {
		local, _, err := s.GetSockName(nil)
		same := port == 0 || err == nil && address(local).Port() == port
		if peer, _, err := s.GetPeerName(nil); err != nil {
			if protocol == "udp" {
				if same && port != 0 {
					sender.add(by)
				}
				continue
			}
			// The peer of a connection that is still being opened is not told.
			if s.State() != linux.TCP_SYN_SENT || !same || port == 0 {
				continue
			}
		} else if address(peer) != dst {
			continue
		}
		if same {
			return o.process(by)
		}
		other.add(by)
	}
	if other.first.t == nil && !sender.programs {
		return o.of(sender)
	}
	return o.of(other)
}

// candidate is a process that could have made a connection, and whether others
// could have too.
type candidate struct {
	first               owner
	name                string
	programs, processes bool // several
}

func (c *candidate) add(by owner) {
	switch name := by.name(); {
	case c.first.t == nil:
		c.first, c.name = by, name
	case by.t != c.first.t:
		c.processes = true
		c.programs = c.programs || name != c.name
	}
}

// of returns the process, or only the program if it could be several processes:
// evidence about the wrong one is worse than none.
func (o *owners) of(c candidate) *netwatch.Process {
	switch {
	case c.first.t == nil:
		return nil
	case c.processes:
		return &netwatch.Process{App: c.name}
	}
	return o.process(c.first)
}

// connecting returns the process that is opening a TCP connection right now.
// Its socket is locked until the packet path returns, so its address cannot be
// asked for. If there are several such programs, the answer is nil.
func (o *owners) connecting() *netwatch.Process {
	var c candidate
	for by, s := range o.sockets(linux.SOCK_STREAM) {
		if s.State() != linux.TCP_SYN_SENT {
			continue
		}
		if c.add(by); c.programs {
			return nil
		}
	}
	return o.of(c)
}

// sockets goes through the IP sockets of all processes, each with its
// owner.
func (o *owners) sockets(kind linux.SockType) iter.Seq2[owner, socket.Socket] {
	return func(yield func(owner, socket.Socket) bool) {
		k := o.kernel.Load()
		if k == nil {
			return
		}
		ctx := k.SupervisorContext()
		for _, tg := range k.RootPIDNamespace().ThreadGroups() {
			if t := tg.Leader(); t != nil && !eachSocket(ctx, t, kind, yield) {
				return
			}
		}
	}
}

func eachSocket(ctx gvcontext.Context, t *kernel.Task, kind linux.SockType, yield func(owner, socket.Socket) bool) bool {
	var files *kernel.FDTable
	t.WithMuLocked(func(t *kernel.Task) {
		// A task that exits has given its table up, but still points at it.
		if files = t.FDTable(); files != nil && !files.TryIncRef() {
			files = nil
		}
	})
	if files == nil {
		return true
	}
	defer files.DecRef(ctx)
	by := owner{ctx, t}
	for _, fd := range files.GetFDs(ctx) {
		file, _ := files.Get(fd)
		if file == nil {
			continue
		}
		more := true
		if s, ok := file.Impl().(socket.Socket); ok {
			family, typ, _ := s.Type()
			if typ&linux.SOCK_TYPE_MASK == kind && (family == linux.AF_INET || family == linux.AF_INET6) {
				more = yield(by, s)
			}
		}
		file.DecRef(ctx)
		if !more {
			return false
		}
	}
	return true
}

func address(a linux.SockAddr) netip.AddrPort {
	port := func(p uint16) uint16 { return p<<8 | p>>8 } // network byte order
	switch a := a.(type) {
	case *linux.SockAddrInet:
		return netip.AddrPortFrom(netip.AddrFrom4(a.Addr), port(a.Port))
	case *linux.SockAddrInet6:
		return netip.AddrPortFrom(netip.AddrFrom16(a.Addr).Unmap(), port(a.Port))
	}
	return netip.AddrPort{}
}

// owner is the process of a socket, by its first thread.
type owner struct {
	ctx gvcontext.Context
	t   *kernel.Task
}

func (o owner) name() string { return program(o.ctx, o.t) }

// memoryOf returns the memory of a process, which stays until DecUsers, or nil
// if it has ended.
func memoryOf(t *kernel.Task) *mm.MemoryManager {
	var memory *mm.MemoryManager
	t.WithMuLocked(func(t *kernel.Task) {
		if memory = t.MemoryManager(); memory != nil && !memory.IncUsers() {
			memory = nil
		}
	})
	return memory
}

// program names the executable. BusyBox is many programs in one file, so there
// the name of the command follows.
func program(ctx gvcontext.Context, t *kernel.Task) string {
	memory := memoryOf(t)
	if memory == nil {
		return ""
	}
	defer memory.DecUsers(ctx)
	file := memory.Executable()
	if file == nil {
		return ""
	}
	defer file.DecRef(ctx)
	vd := file.VirtualDentry()
	name, err := vd.Mount().Filesystem().VirtualFilesystem().PathnameInFilesystem(ctx, vd)
	if err != nil {
		return t.Name()
	}
	if path.Base(name) == "busybox" {
		name += ":" + t.Name()
	}
	return name
}
