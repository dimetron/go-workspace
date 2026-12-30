# ADR: Command line

Status: accepted, 2026-12-28

## Context

Two uses: the app needs a helper that runs its guests, and gvx's Docker and
Kubernetes recipes should run without the app.

## Decisions

**Wrap `rungvx` instead of embedding the lower-level API.** rungvx accepts
plugins that add flags and extensions. Terminal handling, volumes, ports,
`exec` and `ps` come with it, and the recipes work by replacing `rungvx` with
`go-workspace`.

**`--local-subnet` names the private subnets that a guest may reach.** gvx lets
a guest reach the whole LAN and the Mac's loopback services by default. It has
an allow-list for private subnets but no flag for it. Naming one subnet closes
all the others and the Mac itself. The checks are gvx's own, run while flags
are parsed. See [NETWORKING.md](../NETWORKING.md).

**Ad-hoc signing in the build.** macOS requires the hypervisor entitlement. An
ad-hoc signature is enough on the machine that built the binary.

## Consequences

- A copy sent to another Mac needs a real signature or a local rebuild.
- rungvx's flags are not a stable API. The gvx version is pinned in `go.mod`.
