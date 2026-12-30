# Where the app keeps its files

## The app itself

```
go-workspace.app/Contents/
├── MacOS/go-workspace          the window, menu bar icon and web page (13 MB)
├── Helpers/go-workspace        the gVisor sandbox; one process for each workspace (65 MB)
├── Resources/linux/image.tar   the Linux system that every workspace starts from (66 MB)
├── Resources/icon.icns
└── Info.plist
```

Only the helper has the right to use Apple's hypervisor. Nothing in here changes
while the app runs.

## Your data: `~/Library/Application Support/go-workspace`

```
workspaces.json                 names, settings and network rules of all workspaces
projects.json                   projects with their tasks and milestones
remotes.json                    the servers that were added; their keys are in the keychain
links.json, links.pem           links to this Mac (only the hash of each secret), and its certificate
workspaces/ID/                  "main" for the first one
├── volumes/                    the disks of the workspace
│   ├── go-workspace-projects.ext4   /projects
│   ├── go-workspace-home.ext4       /root: settings, logins and history of programs
│   ├── go-workspace-docker.ext4     Docker's data, and the images that k3s shares
│   ├── go-workspace-k3s.ext4        the cluster and its volumes
│   ├── go-workspace-registry.ext4   the image registry
│   └── go-workspace-packages.ext4   programs of Docker and k3s
├── snapshots/DATE-TIME/        copies of volumes/ that share unchanged blocks
└── system                      the Linux image that it last started with
```

The disks look large in Finder but take only what is used: see the Resources
screen, or `du -h`. **Time Machine does not back this folder up.** Push your work.
Do not copy or open the disks while their workspace runs.

## Can be made again: `~/Library/Caches/go-workspace`

```
*.erofs                         the Linux system, unpacked once for each version
docker.sock, kubeconfig.yaml    how the Mac reaches the first workspace, while it runs
workspaces/ID/                  the same two for each other workspace
k3s-channels.json               the list of k3s versions
```

## Elsewhere

| | |
|---|---|
| Keys of servers | login keychain |
| `$TMPDIR/go-workspace-*` | control sockets of running workspaces |
| `~/.docker/contexts`, `~/.kube/config` | an entry `go-workspace`, only while "Use this workspace for docker and kubectl on this Mac" is on and it runs |

## In a workspace

Kept: `/projects`, `/root` and the data of Docker, k3s and the registry. All else,
such as `/etc` and packages from `apk add`, is gone when it stops.

## The source

```
app/                   the Mac app in Go: main.go joins the parts, menubar.go is its icon
app/frontend           its page
app/internal/          one package for each part:
  workspace            the list of workspaces, their settings and what is done with them
  guest                one running workspace: terminals, network, folders, add-ons, snapshots
  project              repositories in workspaces, the task board, GitHub and GitLab
  browser              browser tabs, and their way into the network of a workspace
  remote               workspaces of other Macs, and links to this one
  macshell             shells of the Mac itself
  hostdefault          the defaults of `docker` and `kubectl` on the Mac
  command              answers the command line tool
  keychain, cocoa, applog   passwords, calls to macOS, the log
cmd/go-workspace       the helper, also usable as a command line tool
cmd/go-workspace-guest the helper in the guest: SSH agent, proxy, routes, state of add-ons
Dockerfile, apk.list   what is in linux/image.tar
cmd/mkimage            makes the small image that builds it
guest/addon            installs and runs Docker, k3s and the registry
internal/              network rules, routes, the phone link, the SSH agent
linux/                 all parts of the Linux image
docs/                  this folder; one ADR.md for each component
build/go-workspace.app the result of `task app`
```
