# Architecture

go-workspace runs Linux workspaces on a Mac. Each is a guest of
[gvx](https://github.com/gfire-sigs/gvx): gVisor's kernel running as one
ordinary macOS process on Hypervisor.framework. There is no VM image, no root
access, no kernel extension and no cgo.

## Layers

```
 the window                app/frontend, a page in a web view
     │ calls and events
 the app                   app/: workspaces, projects, browser tabs, links
     │ one process for each workspace, its control socket and pipes
 go-workspace run          cmd/go-workspace, wraps rungvx
     │ network rules       internal/natwatch, internal/netwatch
     │ the iPhone link     internal/phonelink
 ────┴──────────────── guest: gVisor kernel, Alpine userland ────
 shells, agents, Docker, k3s
 addon                     guest/addon: installs and runs Docker, k3s and the registry
 go-workspace-guest        internal/inguest: SSH agent, proxy, routes, state of add-ons
```

## Start-up order

The order matters, because gvx locks its own process down before guest code
runs and macOS then refuses to open new files and devices.

1. The app starts `go-workspace run` with the volumes, ports and network of the workspace.
2. `cmd/go-workspace` reads the first network configuration from a pipe, and adds the
   network rules and the iPhone link to gvx's configuration.
3. gvx applies its macOS sandbox profile, creates the guest kernel and starts process 1.
4. The app opens `/dev/netwatch` in the guest once. With that the rules can tell programs apart.
5. The app mounts shared folders, starts add-ons, and starts parts of `go-workspace-guest`
   when they are needed.

## Components

| Component | Code | Decision record |
|---|---|---|
| Guest image | `Dockerfile`, `apk.list`, `guest/`, `linux/` | [image/ADR.md](image/ADR.md) |
| Command line | `cmd/go-workspace` | [cli/ADR.md](cli/ADR.md) |
| Network rules | `internal/netwatch`, `internal/natwatch` | [netwatch/ADR.md](netwatch/ADR.md) |
| Which way addresses go | `internal/routing`, `internal/inguest` | [NETWORKING.md](NETWORKING.md) |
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

- **Guest to host.** gvx's process is locked down by a macOS sandbox profile. What the guest
  can reach of the Mac are the shared folders, and its network as far as Access allows.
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
