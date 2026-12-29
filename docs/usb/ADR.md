# ADR: USB access

Status: accepted, 2026-12-28

## Context

The radio driver needs control and bulk transfers in two places: on macOS,
where the hardware is, and in the Linux guest. The build must work with
`CGO_ENABLED=0`.

## Decisions

**One small interface, two backends.** `usb.Device` has `Control`, `Bulk`,
`Abort`, `ClearHalt`, `Descriptors` and `Close`. macOS implements it over
IOKit, Linux over usbfs. The radio driver imports only the interface.

**Call IOKit from Go without cgo.** `dl_darwin_arm64.go` resolves symbols with
`dlopen`/`dlsym` and calls them through the runtime's own `syscall.syscall9`,
as gvx does for Hypervisor.framework. IOUSBLib objects are called through their
function tables at fixed slots. The slots come from `offsetof` on Apple's
version 500 structs, and published versions do not change.

**Synchronous transfers.** Each transfer blocks one thread. That avoids a
CFRunLoop and C callbacks into Go. The driver needs only a few at a time.

**Keep signals away during a transfer.** A signal that reaches a thread inside
IOKit makes the call fail at once with `kIOReturnAborted`. Go's scheduler sends
`SIGURG` to its threads routinely, which broke about one firmware load in 25.
`transfer` masks asynchronous signals on its thread for the length of the call.
`TestSignalsDoNotAbortTransfers` reproduces it on the real adapter: 10 of 10
reads aborted before the change, none after.

## Alternatives

- **cgo shim.** Written first and it worked. Dropped so that cross-compiling
  and building need no C toolchain.
- **purego or a libusb binding.** Another dependency for eleven symbols. libusb
  would also need its C library.

## Consequences

- Apple silicon only. An Intel build needs an amd64 trampoline file.
- `syscall.syscall9` is reached with `go:linkname`. Go keeps it available for
  existing users, but a future release could withdraw it.
- `Abort` does nothing in the guest backend, because usbfs cannot cancel
  another thread's synchronous transfer. Readers use short timeouts instead.
