# go-workspace

Linux sandboxes for coding agents and their projects, as one Mac app. Each workspace has its own
files, terminals, browser tabs, Docker, Kubernetes and network rules, so an agent can work freely in
it without the keys, files and logins of your Mac.

There is no virtual machine image, no root access, no kernel extension and no cgo. The Linux kernel
is [gvx](https://github.com/gfire-sigs/gvx), a port of [gVisor](https://gvisor.dev), which runs as an
ordinary macOS process on Apple's hypervisor.

> **Early software.** It is used every day on one developer's Macs. The packages for Windows on ARM
> and for Linux servers are newer and less tested. There are no signed downloads yet: build it yourself.

## What you get

- **Isolation by default.** A workspace sees only the folders that you share. Private SSH keys stay on
  the Mac, or in 1Password: it can only ask for signatures.
- **Network rules for each program**, with a live list of who talks to which host.
- **Docker, k3s and a registry** inside the workspace, sharing their images. Your Mac's `docker` and
  `kubectl` can use them.
- **Projects** with worktrees, files, changes, pull requests and a task board.
- **Claude Code and [pi](https://github.com/dimetron/pi-go)** are installed.
- **Snapshots, pause and duplicates** of a whole workspace.
- **Workspaces of another computer** in the same window, without SSH.
- **A USB WiFi adapter** that macOS has no driver for. The driver runs inside the sandbox.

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

## Using the app

### Workspaces

- **Workspaces:** + makes one. Each is a Linux sandbox of its own.
- **Pause**, beside Stop in the workspace settings and in the menu bar: all programs stop where they
  are, and go on with Resume. They use no processor meanwhile, but keep their memory. Connections
  can time out. Quitting the app stops the workspace.
- **Snapshots**, in the workspace settings: keep the present state, go back to it,
  or duplicate the workspace. The status bar shows how many there are and what they take together.
- **Resources:** processor, memory (Linux programs, gVisor, helpers and app apart), and a map of who uses the disk.
- **The host name** in a workspace is its ID and `.sandbox`, such as `shop.sandbox`.
- **Menu bar icon:** start, pause and stop workspaces.

### Projects and files

- **Projects:** + on a workspace clones a git repository into it. Files, changes and the pull
  or merge request are on the right (`gh` or `glab` must be signed in on the Mac for the last one).
  The Projects page has all repositories with their branches and requests, and a task board with
  milestones. Sync it with GitHub or GitLab issues, and start a workspace from a branch, task or
  request. See [docs/projects/ADR.md](docs/projects/ADR.md).
- **Worktrees:** the branch button on a project opens another branch, new or
  existing, in a folder of its own. Click between them to switch.
- **Local tasks**, first in Projects: a board for what belongs to no repository, in a database
  on this Mac.
- **Paths:** right-click a file, in Files or Changes, to copy its path or its path in the project.
  In Files also to rename (F2) or delete it. Open tabs follow a renamed file.

### Terminals and tabs

- **Tabs:** + opens a shell (⌘T) or a browser (⌘B). Each project has its own. ⌘W
  closes the tab. In a browser, ⌘R reloads the page, and − and + in its bar (⌘−, ⌘+,
  ⌘0) change its size.
- **The shell** is zsh with Oh My Zsh, Starship, completions (Tab) and suggestions
  (the right arrow key takes one). Your own `~/.zshrc` and `~/.config/starship.toml` in the
  workspace come after our settings.
- **Split a shell** with Command-D to the right and Shift-Command-D down. Option-Command
  and an arrow key moves between them.
- **Copy from a shell:** select text, or Command-C. In a program that uses the mouse,
  hold Shift while you select. Programs copy with OSC 52, also over SSH, while their
  shell is the one in use; they can't read the clipboard.
- **Tab names** follow the shell: its folder, the running command, or what a program sets
  as the title (OSC 0 and 2).
- **Coding agents:** `claude` (Claude Code) and `pi` ([pi-go](https://github.com/dimetron/pi-go)) are
  installed. Their settings and logins in `/root` are kept, as is a newer version that you install.
- **Terminal**, below This Mac, in the menu of the + button or with ⇧⌘T: shells of the Mac
  itself, in your home folder. ⌘T always opens one in the workspace.
  They are not in a sandbox and can do whatever you can. Each connected server has one as well, if
  Terminal is switched on for your link on that Mac: Remote servers, Manage. It is off at first.

### Containers and network

- **Containers:** Docker, k3s and an image registry, installed when you want them.
  Start them with the workspace, choose the k3s version, edit Docker's settings,
  forward ports, or make them the default of this Mac's `docker` and `kubectl`.
  Docker and k3s share their images. `docker compose up` works in the folders of the Mac
  that you share. See [docs/DOCKER_K3S.md](docs/DOCKER_K3S.md).
- **Off in a new sandbox:** Tailscale, and the use of its Docker and k3s from the Mac. Docker and k3s
  themselves are not even installed until you ask. Switch each on under Containers (Connect, or Tailscale), or
  with `go-workspace workspace access NAME docker | k3s | tailscale on`. It works at once, and off cuts what
  is connected. Sandboxes from before this choice keep all three on.
- **Traffic**, on the right of a workspace: which program talks to which host,
  with rules to allow or deny it. The network inside k3s is allowed by default.
  Right-click the rules to export them to a JSON file.
- **Network:** interfaces, routes, which addresses go through the Mac or WiFi, DNS
  servers and names with a fixed address.
- **WiFi:** scan, select a network, enter its password, Connect. Browser tabs
  use that network while connected. A login page opens by itself.
- **Tailscale:** once it is allowed, `tailscale up` in a shell joins your tailnet. The login is kept, and Tailscale
  starts with the workspace from then on. A duplicate of the workspace needs a login of its own.
  With `tailscale set --ssh`, `ssh root@NAME` works from your other computers, if the SSH rules
  of your tailnet allow it. For `ssh shop.sandbox`, add to `~/.ssh/config` on them, with your tailnet's name:

  ```
  Host *.sandbox
    User root
    ProxyCommand sh -c 'nc "$(echo %h | tr . -).TAILNET.ts.net" 22'
  ```

### Keys and other computers

- **Your SSH keys and git settings**, in the workspace settings: clone, push and sign
  with the keys in 1Password or another SSH agent. They never enter the workspace.
  Another switch there copies your `~/.ssh/config` into it.
  See [docs/sshagent/ADR.md](docs/sshagent/ADR.md).
- **Remote servers:** use the workspaces of another Mac in this window. On that Mac, open
  Remote servers, Share, Create link. Here, Add server, and paste the link. It uses a port of
  the app itself, not SSH. Whoever has the link has a shell in every workspace of that Mac
  until you revoke it. See [docs/remote/ADR.md](docs/remote/ADR.md).
- **Command line:** `go-workspace workspace` and `go-workspace project` control the
  running app: list, create, start, stop, remove, exec, shell, add, open and sync. See
  [Command line](#command-line).

### What is kept

Projects, the home folder `/root`, Docker, k3s and the registry are kept when a workspace stops, and
programs that you added with `apk` are installed again. Everything else is new at each start.

## Command line

The tool is in the app, at `Contents/Helpers/go-workspace`. It controls the app that is
running, over a socket that only your user can open.

```sh
go-workspace workspace list
go-workspace workspace create "Try it" --project shop --branch my-idea --from main
go-workspace workspace exec try-it -p shop -- go test ./...
go-workspace workspace shell try-it
go-workspace workspace pause try-it           # and resume
go-workspace workspace stop try-it
go-workspace workspace remove try-it          # asks first; --yes for scripts

go-workspace project add https://github.com/OWNER/shop
go-workspace project open shop --in main --branch fix/leak
go-workspace project list --in main
go-workspace project sync shop
go-workspace project remove shop            # forgets it and its tasks
```

`exec` passes on its input, output and exit code. `list --json` is for scripts.
`sandbox` and `ws` also mean `workspace`.

## One guest without the app

```sh
task build
./go-workspace scan                       # networks nearby; listens only
./go-workspace shell                      # a shell; then: wifi connect NAME
./go-workspace shell --local-subnet 192.168.1.0/24
./go-workspace run -it alpine sh          # any image; options as in rungvx
```

## If something is slow or hangs

**Kubernetes pods restart, or its API is slow, while the Mac builds something.** The build takes the
processor time of the workspace. Start large builds with `taskpolicy -c utility`, for example
`taskpolicy -c utility go test ./...`. Why, and what we measured, is in
[docs/DOCKER_K3S.md](docs/DOCKER_K3S.md#when-the-mac-is-busy).

**Some hosts hang.** A firewall for programs on the Mac, such as Little Snitch, sees the traffic of all
workspaces as that of one program, `Contents/Helpers/go-workspace` in the app. Until it has
a rule, connections hang without an error, and a new build may need a new rule. Allow
that program all outgoing connections, and use the rules of the workspace instead.

## Logs

The app keeps what it and its guests say in `~/Library/Logs/go-workspace`:

| File | What is in it |
| :--- | :--- |
| `app.log` | The app: guests that start, stop or end unexpectedly, failed shares, panics. Moved to `app.log.1` beyond 16 MB |
| `guests/WORKSPACE/TIME.log` | One run of a guest: the exact helper command, gvx's kernel log and errors, and how it ended (`exit status 1`, `signal: killed`) and whether the app asked. The last 10 runs are kept, 256 MB each |
| `guests/WORKSPACE/latest.log` | A link to the newest run |

Lines that start with `[go-workspace …]` are the app's own; the rest is the helper's
standard error. gvx's kernel log is on at level 1 (`GVX_DEBUG_LOG=1`): why process 1
ended, and the watchdog's reports of stuck tasks. For more, set a level before the app
starts, then start the workspace again:

```sh
launchctl setenv GVX_DEBUG_LOG 2     # debug lines, such as unresolved page faults
launchctl setenv GVX_STRACE 1        # every system call of the guest; large
launchctl unsetenv GVX_DEBUG_LOG; launchctl unsetenv GVX_STRACE   # the default
tail -f ~/Library/Logs/go-workspace/guests/main/latest.log
```

A crash of the app itself is in `~/Library/Logs/DiagnosticReports/go-workspace-*.ips`.

## Profiles

The app serves Go profiles (pprof) on port 6060 of this Mac, for itself and for the
helper of each running workspace, which holds the Linux kernel. `ID` is the `id` in
`go-workspace workspace list`; the first workspace is `main`.

```sh
go tool pprof http://127.0.0.1:6060/debug/pprof/heap                              # the app
go tool pprof 'http://127.0.0.1:6060/workspace/ID/debug/pprof/profile?seconds=10' # processor time of a workspace
launchctl setenv GO_WORKSPACE_PPROF 127.0.0.1:6070   # another port, or "off"; then restart the app
```

Only this Mac reaches the port, and programs in a workspace do not. The heap profile
covers the Go memory of a process, not the memory of the Linux programs.

## Limits

- One WiFi adapter model, tested with one adapter and one access point: TP-Link Archer T3U
  (`2357:012d`, Realtek RTL8822BU). 802.11ac up to 80 MHz: 9 to 18 MB/s measured, with large swings.
  WPA2-Personal and open networks only.
- Containers can mount only the folders of the Mac that you share with the workspace.
- Containers in one workspace share its kernel. Use another workspace for what must be apart.

## Windows and Linux

`task windows` packs `build/go-workspace-windows-arm64-setup.exe` (`task windows -- amd64` needs
`linux/image-amd64.tar`). It installs for one user, without an administrator. Requirements, the
compatibility mode for PCs without a hypervisor, and the differences from the Mac are in
[app/WINDOWS.txt](app/WINDOWS.txt), which is installed as `README.txt`.

`task server -- arm64` (or `amd64`) packs a server for a Linux machine. It runs workspaces there, and
you use them from the app through Remote servers.

## Documentation

| | |
|---|---|
| [Architecture](docs/ARCHITECTURE.md) | the parts, and links to the decision record (ADR) of each |
| [Docker, k3s and isolation](docs/DOCKER_K3S.md) | what a container sees, shared folders, what is fast |
| [Networking](docs/NETWORKING.md) | what a workspace can reach, and which way addresses go |
| [Contributing](CONTRIBUTING.md) | set up, tests and rules |
| [Security](SECURITY.md) | what counts as a vulnerability, and how to report one |

## Development

| Command | |
|---|---|
| `task` | lists all tasks |
| `task test` | unit tests |
| `task test:live` | two real workspaces side by side |
| `task test:guest` | tests of the guest-only code, in a guest |
| `task audit` | base image signature and vulnerability scan (grype) |

The Linux image comes from the [Dockerfile](Dockerfile), with the packages in [apk.list](apk.list): add
your tools to either, then run `task app`.

## Licence

[MIT](LICENSE). Parts of other projects keep their own licences:

- The WiFi driver is ported from Linux's rtw88 under BSD-3-Clause:
  [internal/rtl8822b/LICENSE.rtw88](internal/rtl8822b/LICENSE.rtw88).
- Realtek's firmware is downloaded by the build and is not in this repository. Its licence is in the image.
- ghostty-web and Ghostty are MIT: `app/frontend/vendor/LICENSE.ghostty-web` and `LICENSE.ghostty`
  (0.4.0-next.66.gf027daf). The text editor's parts are in `LICENSE.editor`.
- gvx is Apache-2.0. This project uses [a fork](https://github.com/dimetron/gvx) with changes that are
  proposed upstream.

go-workspace is not a product of, or endorsed by, any of the companies and projects named here.
