# ADR: Guest image

Status: accepted, 2026-12-28

## Context

The guest needs a small Linux userland and our own program `go-workspace-guest`, all in
one folder and usable offline.

## Decisions

**Everything is in `linux/`.**

| Path | Size | Content |
|---|---|---|
| `linux/image.tar` | 574 MB | the image, all that is needed to boot |
| `linux/src/` | 11 MB | the pinned root filesystem and `go-workspace-guest` |
| `linux/packages.txt` | | the versions of the packages in the image |
| `linux/cache/` | varies | gvx's unpacked layers, rebuilt when missing |

`GO_WORKSPACE_LINUX` moves the folder. Otherwise it is looked for next to the
`go-workspace` binary, then in the working directory.

**Wolfi is the base.** It has small packages like Alpine, but glibc, so programs built for other
Linux systems run as they are, and it builds a package again for each fix. Both images were scanned with
grype on 2026-12-30: Alpine's had 7 Critical and 42 High findings, Wolfi's none and 14. The price: 72 MB more, and
no releases. The digest in the `Dockerfile` pins only the base, and the packages are the newest of the day.
Tailscale is held at 1.104, as 1.106 needs files in `/sys` that gvx lacks.

**The build itself runs in Alpine's official minirootfs.** The download is pinned by SHA-256, and
`task audit` checks Alpine's release signature on it.

**A `Dockerfile` describes the image.** It is the format that people know for
adding a tool. Wolfi packages stay in `apk.list`, one a line, and everything else
is a `RUN`, `COPY` or `ADD` line. Downloads in it have a checksum.

**Our own guest builds it, with buildah.** The build boots the plain root filesystem
in gvx and runs `guest/build-image` there, so nobody needs Docker. A build takes
about 3 minutes, as it has no layer cache. `docker build` with the same file should
work too, after `task image` has run once; that is not tested.

**GitHub builds it with buildah on the machine itself** (`task image:ci`). Its Macs cannot start a
guest, because they are virtual machines without a hypervisor of their own. So a Linux runner for arm64
makes `image.tar`, and the Mac packs the app around it.

**pi comes from its own install script**, into `/usr/local/bin`. `pi upgrade` runs that script too. By
itself it could add a package in `/usr/bin`, where the older pi of the image hides it, and the next
start could not add that package again. So zsh gives an upgrade the same folder. The price: the image
gets whichever release is the latest when it is built, and an upgrade lasts until the workspace
stops, like all of `/usr`.

**Go and four of its tools are in the image**: `gopls`, `dlv`, `impl` and `goplay`, which editors otherwise
offer to install in each workspace. The Dockerfile pins their versions and builds them with the Go of
that day. They are in `/usr/local/lib/go-tools/bin`, last in `PATH`, so a newer one in `~/go/bin` wins.
Known limit: if a program ends after it stopped at a breakpoint, `dlv` does not notice and waits. Stop it
by hand. Breakpoints, steps and values work.

**zsh with Oh My Zsh and Starship.** The settings are in `/etc/zsh` and
`/etc/starship.toml`, because `/root` is a volume and would hide them.

**Claude Code has managed settings** (`guest/claude/managed-settings.json`). They turn off its updates in the
background, telemetry, Remote Control, artifacts, and the connectors, skills and plugins of the claude.ai account.
Commits and pull requests get no line about Claude Code.
Its own sandbox is off: the workspace is one already, and bubblewrap cannot make a network namespace on this kernel. Nothing
in `/root` or a project overrides them. To have a feature back, change the file and build the image.

**`task audit` scans with grype.** It fails on a Critical vulnerability that has a fix.
High ones are listed by program but do not fail: `oc` and others bundle their own
libraries, and only their makers can build them again. GitHub runs the same scan each
day on a new image, because a finding can appear without any change of ours. The image has
no releases of its packages to wait for, so a new build is what brings the fixes.

**A standard OCI archive.** The build is not reproducible to the byte: Wolfi
updates its packages all the time. `packages.txt` records what was installed.

**Pinned downloads.** The Taskfile checks a SHA-256 for the root filesystem,
and the Dockerfile one for each program that is not from a package repository.

## Consequences

- `iptables` points at `iptables-legacy`. `nft` works in workspaces, which start
  with `--nftables`.
- Programs built for musl do not run. A Claude Code that was installed in a workspace
  with the Alpine image is replaced by the one of the image.
- The folder is not in git; `task build` recreates it. The first build needs a
  network connection. Booting never does.
