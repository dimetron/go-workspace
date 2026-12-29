// Package usbproxy gives a gvx guest one physical USB device. It claims the
// device from macOS before the sandbox locks itself down, then serves it to
// the guest as /dev/bus/usb/001/002 with the Linux usbfs ioctl ABI and a
// matching sysfs tree. Guest programs see ordinary Linux USB.
package usbproxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unicode/utf16"

	"z.gfire.dev/gvx/pkg/gvx"
	"z.gfire.dev/gvx/pkg/sentry/fsimpl/sys"
	"z.gfire.dev/gvx/pkg/sentry/vfs"

	"go-workspace/internal/usb"
	"go-workspace/internal/usbfs"
)

// Extension implements gvx.Extension.
type Extension struct {
	ID usb.ID
	// Open claims the device. Nil means usb.Open.
	Open func(usb.ID) (usb.Device, error)
}

func (e *Extension) Name() string { return "usbproxy" }

func (e *Extension) Validate(env gvx.ValidationEnv) error {
	if env.HasCheckpoint || env.IsRestore {
		return fmt.Errorf("usbproxy: a physical device cannot be checkpointed: %w", gvx.ErrCheckpointExtensionUnsupported)
	}
	return nil
}

func (e *Extension) OpenPreLockdown(context.Context, gvx.PreLockdownEnv) (gvx.BoundExtension, error) {
	open := e.Open
	if open == nil {
		open = usb.Open
	}
	dev, err := open(e.ID)
	if err != nil {
		return nil, err
	}
	top, err := topology(dev.Descriptors(), readStrings(dev))
	if err != nil {
		return nil, errors.Join(err, dev.Close())
	}
	return &bound{node: &node{dev: dev, desc: dev.Descriptors()}, top: top}, nil
}

type bound struct {
	node *node
	top  sys.TopologyAddition
}

func (b *bound) NeedsHelperSpawn() bool                      { return false }
func (b *bound) LockdownRequirements() gvx.ExtensionLockdown { return gvx.ExtensionLockdown{} }
func (b *bound) CheckpointPolicy() gvx.CheckpointPolicy      { return gvx.CheckpointUnsupported }
func (b *bound) SysfsTopologies() []sys.TopologyAddition     { return []sys.TopologyAddition{b.top} }

func (b *bound) AttachKernel(_ context.Context, env *gvx.KernelEnv) error {
	return env.VFS.RegisterDevice(vfs.CharDevice, usbfs.Major, usbfs.Minor(busNum, devNum), b.node,
		&vfs.RegisterDeviceOptions{
			GroupName: "usb_device",
			Pathname:  usbfs.DevPath(busNum, devNum),
			FilePerms: 0o664,
		})
}

// AbortPending closes the device, which wakes every blocked transfer.
func (b *bound) AbortPending()    { _ = b.node.dev.Close() }
func (b *bound) Close(bool) error { return b.node.dev.Close() }

func (b *bound) Inspect() (json.RawMessage, error) {
	d := b.node.desc
	return json.Marshal(map[string]any{
		"node": "/dev/" + usbfs.DevPath(busNum, devNum),
		"id":   fmt.Sprintf("%02x%02x:%02x%02x", d[9], d[8], d[11], d[10]),
	})
}

func (b *bound) Stats() (json.RawMessage, error) {
	return json.Marshal(map[string]uint64{
		"transfers": b.node.transfers.Load(),
		"bytes_in":  b.node.bytesIn.Load(),
		"bytes_out": b.node.bytesOut.Load(),
	})
}

// readStrings fetches the string descriptors. Missing strings stay empty.
func readStrings(dev usb.Device) deviceStrings {
	d := dev.Descriptors()
	get := func(off int) string {
		if len(d) <= off || d[off] == 0 {
			return ""
		}
		b := make([]byte, 255)
		n, err := dev.Control(usb.Setup{RequestType: 0x80, Request: 6, Value: 3<<8 | uint16(d[off]), Index: 0x0409}, b, time.Second)
		if err != nil || n < 2 {
			return ""
		}
		var u []uint16
		for i := 2; i+1 < min(n, int(b[0])); i += 2 {
			u = append(u, le.Uint16(b[i:]))
		}
		return string(utf16.Decode(u))
	}
	return deviceStrings{get(14), get(15), get(16)}
}
