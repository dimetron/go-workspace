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
- With rules for programs, the first UDP datagram of a flow over the Mac is
  dropped until its program is known. Programs send it again.
- A change of rules does not end UDP flows that are already running, and their
  bytes are not counted on the Mac's path.
- UDP that is sent without connecting the socket is told by its port. It shows as "Unknown program" if programs in several
  network namespaces use the same port, or if a NAT in the guest changes it.
- There is no world map as in Little Snitch: it would need a location service
  that learns every address.

## Evidence about processes

Added 2026-12-30. Someone who looks into a connection needs to know what made it, and a path does not tell: any file can be put there.

**Read in the kernel process, through the process itself.** The SHA-256 is of the file that the process has open as its
executable, not of what is at its path. So it is right for a file that was replaced or deleted since. Nothing in the guest takes part.

**Away from the packets, and with limits.** The guest decides how large and how slow its files are. Reading happens in
the background: two files at a time, up to 1 GB, 10 seconds for a process. Each content is read once, known by its inode, size and times. A
record waits for its hash at most that long. Files of FUSE are not read, because a program of the guest answers for them.
Whatever has no hash says why.

**No guess.** If several processes could have made a connection, only the program is named, as before.

**No parsing.** ELF headers, build IDs and notes are not read: that would be a parser for hostile input in the process that is the boundary.

**The image in place of a signature.** Linux programs carry no signature. The image comes with the app and cannot be changed
from a guest, so a hash that is in there shows that a file is original. It shows no more than that: the image is as trustworthy as the app.

**Secrets.** Command lines often have some, so those that can be told by their form are removed before the text leaves the helper. Environment variables are never read.

**Stays informative.** Rules still go by path. A rule for a hash would break with each update, and give a false sense of a boundary.

Known gaps:

- The hash is of the executable only: not of libraries, scripts (they show as `node` or `python`) or code that was put into memory.
- It is taken at the first connection of a process. Root that changes the file in place before that is not noticed as such.
- Command lines can be changed by their process, and control groups, which tell the container, by root in the guest.
- For a short program that ends within milliseconds, the container can be missing.
- Everything is in the app's memory, up to 1000 processes for each workspace, and gone when the app ends. Export it to keep it.
