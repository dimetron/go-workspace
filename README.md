<img src="docs/images/icon.png" width="96" alt="">

# go-workspace

Isolated Linux workspaces for coding agents and their projects, as one Mac app. Each has its own
files, terminals, browser tabs, Docker, Kubernetes and network rules, so an agent can work freely in
it without the keys, files and logins of your Mac.

There is no virtual machine image, no root access, no kernel extension and no cgo. The Linux kernel
is [gvx](https://github.com/gfire-sigs/gvx), a port of [gVisor](https://gvisor.dev), which runs as an
ordinary macOS process on Apple's hypervisor.

> **Early software.** It is used every day on one developer's Macs. The packages for Windows on ARM
> and for Linux servers are newer and less tested. There are no signed downloads yet: build it yourself.

![go-workspace: a list of workspaces, a terminal in one of them, and the hosts that its programs talk to](docs/images/workspaces.png)

*The pictures in the docs show made-up projects.*

## What you get

- **Isolation by default.** A workspace sees only the folders that you share. Private SSH keys stay on
  the Mac, or in 1Password: it can only ask for signatures.
- **Network rules for each program**, with a live list of who talks to which host.
- **Docker, k3s and a registry** inside the workspace, sharing their images. Your Mac's `docker` and
  `kubectl` can use them.
- **Projects** with worktrees, files, changes, pull requests and a task board.
- **Claude Code and [pi](https://github.com/dimetron/pi-go)** are installed.
- **Go** with `gopls`, the `dlv` debugger, `impl` and `goplay`, as editors ask for them.
- **Snapshots, pause and duplicates** of a whole workspace.
- **Workspaces of another computer** in the same window, without SSH.
- **Two ways out:** the network of the Mac, or the mobile data of an iPhone on its USB port, by address.

```mermaid
flowchart LR
  you([You]) --> app[go-workspace.app]
  app --> a["Workspace: shop<br>agent, shells, Docker, k3s"]
  app --> b["Workspace: trial<br>its own files, kernel and rules"]
  a -->|rules for each program| net([Network])
  b -->|rules for each program| net
  keys["SSH keys on the Mac"] -.->|signatures only| a
```

## Get started

You need Apple silicon, macOS 14 or newer, Go (the version in [go.mod](go.mod)) and
[Task](https://taskfile.dev).

```sh
git clone https://github.com/dimetron/go-workspace.git
cd go-workspace
task app                       # the first build makes the Linux image: about 10 minutes
open build/go-workspace.app
```

`task dmg` packs it as a disk image. Press + to make a workspace, then + on it to clone a repository.

## Documentation

| To use it | |
|---|---|
| [Using the app](docs/USING.md) | every screen, with pictures |
| [Command line](docs/CLI.md) | control the app from a shell or a script |
| [Docker, k3s and isolation](docs/DOCKER_K3S.md) | what a container sees, shared folders, what is fast |
| [Networking](docs/NETWORKING.md) | what a workspace can reach, and which way addresses go |
| [Troubleshooting](docs/TROUBLESHOOTING.md) | what is slow or hangs, logs and profiles |

| To change it | |
|---|---|
| [Architecture](docs/ARCHITECTURE.md) | processes, modules and paths, with diagrams |
| [Glossary](GLOSSARY.md) | what the words mean |
| [Files and folders](docs/app/LAYOUT.md) | where the app keeps its data, and the source |
| [Decision records](docs/README.md#decision-records) | why it is the way it is |
| [Contributing](CONTRIBUTING.md) | set up, tests and rules |
| [Security](SECURITY.md) | what counts as a vulnerability, and how to report one |

## Windows and Linux

`task windows` packs `build/go-workspace-windows-arm64-setup.exe` (`task windows -- amd64` needs
`linux/image-amd64.tar`). It installs for one user, without an administrator. Requirements, the
compatibility mode for PCs without a hypervisor, and the differences from the Mac are in
[app/WINDOWS.txt](app/WINDOWS.txt), which is installed as `README.txt`.

`task server -- arm64` (or `amd64`) packs a server for a Linux machine. It runs workspaces there, and
you use them from the app through Remote servers.

## Development

| Command | |
|---|---|
| `task` | lists all tasks |
| `task test` | unit tests |
| `task test:live` | two real workspaces side by side |
| `task test:guest` | tests of the guest-only code, in a guest |
| `task screenshots` | takes the pictures of the docs again (needs Chrome) |
| `task audit` | base image signature, and a vulnerability scan of the image and our code (grype, govulncheck) |

GitHub runs the tests and builds the app for each change on `main` and each pull request
([.github/workflows/build.yml](.github/workflows/build.yml)). The disk image is under Artifacts of the
run. It is signed ad hoc only, so macOS asks before it opens a downloaded one.

Each day, and for a change of the image or of a dependency, it also scans for known vulnerabilities
([.github/workflows/security.yml](.github/workflows/security.yml)). The findings are under Security, Code scanning.

The Linux image comes from the [Dockerfile](Dockerfile), with the packages in [apk.list](apk.list): add
your tools to either, then run `task app`.

## Licence

[MIT](LICENSE). Parts of other projects keep their own licences:

- ghostty-web and Ghostty are MIT: `app/frontend/vendor/LICENSE.ghostty-web` and `LICENSE.ghostty`
  (0.4.0-next.66.gf027daf). The text editor's parts are in `LICENSE.editor`.
- gvx is Apache-2.0. This project uses [a fork](https://github.com/dimetron/gvx) with changes that are
  proposed upstream.

go-workspace is not a product of, or endorsed by, any of the companies and projects named here.

---

> ॐ असतो मा सद्गमय ।<br>
> तमसो मा ज्योतिर्गमय ।<br>
> मृत्योर्मा अमृतं गमय ।<br>
> ॐ शान्तिः शान्तिः शान्तिः ॥
>
> *Om Asato Mā Sadgamaya<br>
> Tamaso Mā Jyotirgamaya<br>
> Mṛtyormā Amṛtaṃ Gamaya<br>
> Om Śāntiḥ Śāntiḥ Śāntiḥ*

```diff
+ Wake up, Neo...
```
