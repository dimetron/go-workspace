# Architecture

go-workspace boots a Linux guest on a Mac and gives it a USB WiFi adapter. The guest
is [gvx](https://github.com/gfire-sigs/gvx): gVisor's kernel running as one
ordinary macOS process on Hypervisor.framework. There is no VM image, no root
access, no kernel extension and no cgo.

## The problem

The adapter is a TP-Link Archer T3U (`2357:012d`, Realtek RTL8822BU). Three
facts shape the design:

1. macOS has no driver for it, so any process may claim it through IOKit.
2. The guest kernel is gVisor, not Linux. It has no USB stack, no WiFi stack
   (cfg80211) and no kernel modules, so Realtek's Linux driver cannot load.
3. gVisor does let an embedding program add devices.

So go-workspace adds a USB device to the guest kernel, and runs the radio driver as
an ordinary program inside the guest.

## Layers

```
 guest (gVisor kernel, Alpine userland)
 ┌───────────────────────────────────────────────────────────┐
 │ wifi scan|info|connect   cmd/wifi, internal/wificli       │
 │   wlan0, DHCP, routes    internal/wificli (linux)         │
 │   join and encrypt       internal/station, internal/wpa   │
 │   frame parsers          internal/dot11                   │
 │   radio driver           internal/rtl8822b                │
 │   usbfs client           internal/usb  (linux)            │
 └──────────────┬────────────────────────────────────────────┘
      ioctl on /dev/bus/usb/001/002      ABI: internal/usbfs
 ┌──────────────┴────────────────────────────────────────────┐
 │ usbfs proxy + sysfs tree internal/usbproxy (gvx extension)│
 │ IOKit client             internal/usb  (darwin)           │
 │ command line             cmd/go-workspace   (wraps rungvx)     │
 └──────────────┬────────────────────────────────────────────┘
 go-workspace process│ IOKit user client
 ───────────────┴──────────────────────────────── macOS ─────
        USB 2.0 high speed → RTL8822BU
```

`internal/usb.Device` is the seam. The driver only sees that interface, so the
same driver runs in the guest over usbfs and on macOS over IOKit
(`go-workspace host scan`).

## Start-up order

The order matters, because gvx locks its own process down before guest code
runs and macOS then refuses to open new devices.

1. `cmd/go-workspace` parses flags and hands over to `rungvx`.
2. gvx calls the extension's `OpenPreLockdown`. The USB interface is claimed
   here, and the device's descriptors are read.
3. gvx applies its macOS sandbox profile. The open IOKit connection keeps
   working afterwards.
4. gvx creates the guest kernel and calls `AttachKernel`. The proxy registers
   character device 189:1. Its sysfs tree is merged in.
5. The guest program starts. Its `wifi` command finds the device in sysfs,
   claims it, powers the chip, loads firmware and tunes it.

The whole of `go-workspace scan` with one channel takes about two seconds.

## One register read

`c.read32(0xFC)` in the driver → `USBDEVFS_CONTROL` ioctl → proxy copies the
request from guest memory → `ControlRequestTO` in IOUSBLib → vendor request
0x05 on endpoint 0 → four bytes back the same way. Measured at about 125 µs in
the guest. A start-up does several thousand of these.

## Components

| Component | Code | Decision record |
|---|---|---|
| USB access | `internal/usb`, `internal/usbfs` | [usb/ADR.md](usb/ADR.md) |
| USB proxy | `internal/usbproxy` | [usbproxy/ADR.md](usbproxy/ADR.md) |
| Radio driver | `internal/rtl8822b` | [rtl8822b/ADR.md](rtl8822b/ADR.md) |
| Station | `internal/station`, `internal/wpa` | [station/ADR.md](station/ADR.md) |
| WiFi commands | `internal/dot11`, `internal/wificli`, `cmd/wifi` | [wifi/ADR.md](wifi/ADR.md) |
| Guest image | `Dockerfile`, `apk.list`, `guest/`, `linux/` | [image/ADR.md](image/ADR.md) |
| Command line | `cmd/go-workspace` | [cli/ADR.md](cli/ADR.md) |
| Network rules | `internal/netwatch`, `internal/natwatch`, `internal/framefilter` | [netwatch/ADR.md](netwatch/ADR.md) |
| Which way addresses go | `internal/routing` | [NETWORKING.md](NETWORKING.md) |
| Projects, tasks and sync | `app/internal/project` | [projects/ADR.md](projects/ADR.md) |
| iPhone tethering | `internal/phonelink`, `app/internal/guest/phone.go` | [phone/ADR.md](phone/ADR.md) |
| SSH keys and git settings | `internal/sshagent`, `app/internal/guest/identity.go` | [sshagent/ADR.md](sshagent/ADR.md) |
| Docker, k3s and registry | `guest/addon`, `app/internal/guest/addons.go` | [addons/ADR.md](addons/ADR.md) |
| Workspaces of other Macs | `app/internal/remote` | [remote/ADR.md](remote/ADR.md) |
| Mac app, go-workspace | `app/` | [app/ADR.md](app/ADR.md) |

Guest networking is covered in [NETWORKING.md](NETWORKING.md), and what separates
containers, workspaces and the Mac in [DOCKER_K3S.md](DOCKER_K3S.md). Files and
folders are listed in [app/LAYOUT.md](app/LAYOUT.md).

## Trust boundaries

- **Guest to host.** The proxy treats every ioctl argument as hostile: lengths
  are capped at 1 MiB, queued URBs at 64 per open file, and interface numbers
  are checked. The guest can send any USB request to this one device,
  including ones that write its configuration memory. It cannot reach another
  USB device. Leave the adapter out of guests you do not trust (`--usb=none`).
- **Air to guest.** Received frames come from strangers. The descriptor and
  beacon parsers are bounds-checked and fuzzed, and network names are stripped
  of terminal control characters. DHCP answers are parsed before any part of
  them reaches a command or a file.
- **Workspace to workspace.** Each is a separate guest process with its own
  volumes. Both can reach ports that the other one publishes on `127.0.0.1`,
  unless their network setting excludes the Mac.
- **Program to network.** Rules for hosts hold against root in the guest. Rules
  for programs do not. See [netwatch/ADR.md](netwatch/ADR.md) for the gaps.
- **Another Mac to this one.** Only while there is a link. Its holder has a shell
  in every workspace and can change them, but gets a shell of the Mac
  only if its user allows that for the link, and can
  neither share its folders nor change its `docker` and `kubectl`. See
  [remote/ADR.md](remote/ADR.md).
- **The window to the Mac.** "Terminal" below a Mac opens shells of the user, without a
  sandbox. The app's own page can ask for one, and another Mac as said above (`app/internal/macshell`).
- **Web pages to the app.** Browser tabs cannot call the app, and reach only
  the guest's network. See [app/ADR.md](app/ADR.md).

## What is not there

- **The adapter's full speed.** 802.11ac at 80 MHz works, with 9 to 18 MB/s
  measured. The chip's limit on the air is 867 Mbit/s.
- **WPA3, Enterprise, WEP, TKIP and hidden networks.** They are refused with a
  message.
- **Roaming.** A lost link ends `wifi connect`. It does not look for another
  access point.
- **Other adapters.** The proxy can attach any single-interface vendor device
  that macOS leaves unclaimed, but it reports high speed for all of them, and
  only the RTL8822BU has a driver.
- **Checkpoint and restore** of a guest that has the adapter. gvx refuses it.
- **Unplugging** is not handled beyond an error. Restart the guest.
