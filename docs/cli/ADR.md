# ADR: Command line

Status: accepted, 2026-12-28

## Context

Two uses: "scan with my adapter" in one command, and running gvx's Docker and
Kubernetes recipes with the adapter attached.

## Decisions

**Wrap `rungvx` instead of embedding the lower-level API.** rungvx accepts
plugins that add flags and extensions. Terminal handling, volumes, ports,
`exec` and `ps` come with it, and the recipes work by replacing `rungvx` with
`go-workspace`.

**Attach the adapter by default.** `--usb=none` leaves it out, and
`--usb=VENDOR:PRODUCT@LOCATION` picks one of several. Without a location any
port matches, because the location changes when the adapter is moved.

**`scan` and `info` run with no network.** They do not need one.

**`--local-subnet` names the private subnets that a guest may reach.** gvx lets
a guest reach the whole LAN and the Mac's loopback services by default. It has
an allow-list for private subnets but no flag for it. Naming one subnet closes
all the others and the Mac itself. The checks are gvx's own, run while flags
are parsed. See [NETWORKING.md](../NETWORKING.md).

**Ad-hoc signing in the build.** macOS requires the hypervisor entitlement. An
ad-hoc signature is enough on the machine that built the binary.

## Consequences

- One guest at a time can hold the adapter. A second one stops with "device
  claimed by another process". Guests with `--usb=none` are not limited.
- A copy sent to another Mac needs a real signature or a local rebuild.
- rungvx's flags are not a stable API. The gvx version is pinned in `go.mod`.
