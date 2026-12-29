# ADR: USB proxy

Status: accepted, 2026-12-28

## Context

gVisor has no USB support. The guest needs a way to reach one physical device,
and existing Linux tools should recognise it.

## Decisions

**Emulate usbfs, not a USB controller.** The proxy serves
`/dev/bus/usb/001/002` with the `USBDEVFS_*` ioctls and a matching tree under
`/sys/bus/usb/devices`. This is how Linux programs normally drive USB from user
space, so BusyBox `lsusb` works unmodified, and so does the node when passed to
a Docker container.

**A gvx extension, not a patch.** gvx's `Extension` interface has the hooks
needed: open before lockdown, register a device, add sysfs entries. go-workspace
uses a released gvx module and carries no fork.

**Claim before lockdown.** The device is opened in `OpenPreLockdown`. Nothing
is opened later.

**Bounded transfers finish even if a signal arrives.** Linux cancels a
synchronous bulk transfer when a signal comes in. Part of a write may already
be in the device by then, and a caller that retries sends it all again. Guest
Go programs get signals constantly. So a transfer with a timeout runs to its
end, for at most 5 seconds, and only a fatal signal cancels it. Before this,
1 of 25 guest scans failed while loading firmware; after it, 0 of 100. The
cause was inferred from the code and that result, not caught in the act.

## Known differences from Linux

- Discarding one URB cancels every URB queued on that endpoint, because IOKit
  aborts whole pipes.
- `USBDEVFS_RESET` returns `EOPNOTSUPP`. Re-enumerating would lose the claim,
  and it cannot be made again after lockdown.
- One device with one interface. No hub or root hub is shown, and no hotplug
  events are sent.
- The asynchronous URB calls that libusb uses are implemented but have not been
  tested with libusb. The radio driver does not use them.

## Alternatives

- **USB/IP or a virtual xHCI controller.** Both need a USB stack in the guest.
- **Run the driver on the host and give the guest only the results.** Simpler,
  but then the adapter would not be connected to Linux, which is the point.
