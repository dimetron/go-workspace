# ADR: Guest image

Status: accepted, 2026-12-28

## Context

The guest needs a small Linux userland, the `wifi` binary and the adapter's
firmware, all in one folder and usable offline.

## Decisions

**Everything is in `linux/`.**

| Path | Size | Content |
|---|---|---|
| `linux/image.tar` | 174 MB | the image, all that is needed to boot |
| `linux/src/` | 10 MB | pinned downloads and the `wifi` binary |
| `linux/packages.txt` | | the versions of the packages in the image |
| `linux/cache/` | varies | gvx's unpacked layers, rebuilt when missing |

`GO_WORKSPACE_LINUX` moves the folder. Otherwise it is looked for next to the
`go-workspace` binary, then in the working directory.

**Alpine's official minirootfs.** The download is pinned by SHA-256, and
`task audit` checks Alpine's release signature on it.

**A `Dockerfile` describes the image.** It is the format that people know for
adding a tool. Alpine packages stay in `apk.list`, one a line, and everything else
is a `RUN`, `COPY` or `ADD` line. Downloads in it have a checksum.

**Our own guest builds it, with buildah.** The build boots the plain root filesystem
in gvx and runs `guest/build-image` there, so nobody needs Docker. A build takes
about 3 minutes, as it has no layer cache. `docker build` with the same file should
work too, after `task image` has run once; that is not tested.

**zsh with Oh My Zsh and Starship.** The settings are in `/etc/zsh` and
`/etc/starship.toml`, because `/root` is a volume and would hide them.

**`task audit` scans with grype.** It fails on a High or Critical vulnerability
that has a fix. Findings without a fix are only counted.

**A standard OCI archive.** The build is not reproducible to the byte: Alpine
updates packages within a release. `packages.txt` records what was installed.

**Pinned downloads.** The Taskfile checks a SHA-256 for the root filesystem,
the firmware and the firmware licence.

## Consequences

- `iptables` points at `iptables-legacy`. `nft` works in workspaces, which start
  with `--nftables`.
- `gcompat` lets most programs run that were built for glibc.
- The folder is not in git; `task build` recreates it. The first build needs a
  network connection. Booting never does.
- Realtek's firmware may be redistributed unmodified with its licence, so the
  licence file is inside the image next to it.
- When linux-firmware publishes a new version the checksum stops matching, and
  the pin in `Taskfile.yml` must be updated on purpose.
