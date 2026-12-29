# ADR: WiFi commands

Status: accepted, 2026-12-28

## Context

The guest has no cfg80211, so `iw` and `wpa_supplicant` have nothing to talk
to. The radio needs its own commands.

## Decisions

**A single static `wifi` binary** with `info`, `scan` and `connect`, for people and, with
`-json`, for programs. It runs in any arm64 Linux container that has the USB
node and the firmware file.

**Passive scanning.** It listens for beacons, 220 ms on each of 38 channels,
about 10 seconds in all. Access points send a beacon every 102 ms or so, which
gives two chances each. Probing would be faster but would transmit.

**`connect` owns the link.** One process holds the radio, the TAP interface,
the DHCP client, the routes and the login check, and undoes all of it when it
ends. With `-json` it prints one line for each change and ends with its input,
which suits the app.

**The password comes on standard input**, not as an argument, where every
process could read it.

**BusyBox `udhcpc` for DHCP.** `wifi` is its own event script. That keeps the
address logic in one tested place.

**The channel comes from the beacon.** Strong signals leak into neighbouring
channels, so the channel that the network names is used, and the tuned one only
if it names none.

**Network names are untrusted.** Control and text-direction characters are
replaced before printing. Anyone nearby can choose those bytes.

**The same code runs on the host.** `go-workspace host scan` skips the guest, which
separates driver faults from proxy faults.

## Consequences

- Networks with a quiet or distant access point can be missed in one pass. Use
  `-dwell 500ms` for a more thorough scan.
- 6 GHz networks are never listed. The radio cannot tune there.
- Security is a summary for reading, not a full account of the ciphers.
