# ADR: Network rules and the traffic list

Status: accepted, 2026-12-28

## Context

The app shows which program in a workspace talks to which host, and lets the
user allow or deny it, similar to Little Snitch. It must hold against programs
that run as root in the guest.

## Decisions

**Watch in the guest's kernel process, on the Mac's side.** gvx calls our hooks
for each DNS question, TCP connection and UDP flow (`internal/natwatch`). No
program in the guest can switch them off. `internal/netwatch` has the policy and
the counters and knows nothing of gvx.

**The WiFi link passes through the same rules.** `wlan0` does not use gvx's
network. So `wifi connect` hands each frame to `/dev/netwatch`, a device of
ours in the guest's kernel, which asks the same policy
(`internal/framefilter`).

**Names come from what programs ask and say.** A connection is matched with the
DNS answers seen before, and with the host name at its start (TLS server name or
HTTP `Host`). A denied name gets a placeholder address from `198.18.0.0/15`, so
that the attempt itself can be shown with its program.

**The program is the owner of the socket**, found in the kernel's tables. The
lookup must cope with programs that exit while it runs: an earlier version ended
the whole guest then. `TestLive` in `internal/natwatch` starts hundreds of short
programs beside 300 connections to check it.

**Changes apply at once**, also to TCP connections that are open. The app sends
each new configuration down a pipe and gets counters back every second.

## Consequences

Rules for **hosts** are the boundary. Rules for **programs** are a convenience: a
program can be copied to another name, and containers have programs with the same
paths. Known gaps:

- Several names can share an address. If one of them is allowed and the
  connection names no host, it passes.
- Root in a workspace that has the adapter could drive the radio with a program
  of its own, without the filter.
- With rules for programs, the first UDP datagram of a flow over the Mac is
  dropped until its program is known. Programs send it again.
- A change of rules does not end UDP flows that are already running, and their
  bytes are not counted on the Mac's path.
- Connections that come in from the WiFi network are not covered.
- UDP that is sent without connecting the socket shows as "Unknown program".
- If everything is denied by default, the internet check of `wifi connect` is
  denied too, and the app says "No internet access".
- There is no world map as in Little Snitch: it would need a location service
  that learns every address.
