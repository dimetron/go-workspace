# go-workspace

An app that runs isolated Linux workspaces for coding agents and their projects. These are the words that
the window, the docs and the code use, and what they mean here.

## Language

### Workspaces

**Workspace**:
A named Linux system with its own files, network rules and settings, which starts and stops as one.
_Avoid_: sandbox, VM, container, environment

**Main**:
The workspace that exists from the first start of the app.
_Avoid_: default workspace

**Guest**:
One run of a workspace, from its start to its stop. A stopped workspace has none.
_Avoid_: VM, instance

**Helper**:
The program on the Mac inside which one guest runs.
_Avoid_: daemon, hypervisor

**Image**:
The Linux system that every workspace starts from, the same for all. Docker's images are always called
Docker images.
_Avoid_: template, base

**Volume**:
A disk of one workspace that is kept when it stops.
_Avoid_: disk image, mount

**Pause**:
To halt all programs of a guest where they are, with their memory kept.
_Avoid_: suspend, sleep

**Snapshot**:
The volumes of a workspace as they were at one moment, to go back to. It is no backup.
_Avoid_: backup, checkpoint

**Duplicate**:
A new workspace with the data, rules and settings of another.
_Avoid_: clone (that is for repositories), fork

### Work

**Project**:
A git repository with its tasks and milestones. It exists without any workspace; in one, it is a clone.
_Avoid_: repo, folder

**Worktree**:
Another branch of a project in a folder of its own, in the same workspace.
_Avoid_: checkout, copy

**Task**:
A piece of work on the board of a project. It can be linked to an issue, but need not be.
_Avoid_: ticket, card, to-do

**Local tasks**:
The board for tasks that belong to no repository.
_Avoid_: inbox, personal project

**Request**:
A pull request of GitHub or a merge request of GitLab.
_Avoid_: PR, MR, except where only one of the two is meant

**Sync**:
To bring tasks and issues in line, both ways, when the user asks for it.
_Avoid_: import, mirror

### What a workspace may use

**Share**:
A folder of the Mac that the user lets a workspace use.
_Avoid_: mount, bind mount

**Lend**:
To let a workspace ask for signatures with the user's SSH keys, while the keys stay on the Mac.
_Avoid_: forward, copy, import

**Add-on**:
Docker, k3s, the registry or Tailscale, running in a workspace when the user wants it.
_Avoid_: plugin, extension

**Registry**:
The add-on that keeps Docker images inside a workspace for tools that push and pull.

**Default of this Mac**:
The one workspace that the Mac's own `docker` and `kubectl` use while it runs.
_Avoid_: active workspace, current context

### Network

**Access**:
Which part of the network a workspace may reach at all: everything, listed local subnets, only the
internet, or nothing.
_Avoid_: network mode, firewall

**Rule**:
A decision to allow or deny one program, one host, or one program to one host. The most specific one wins.
_Avoid_: filter, ACL

**Policy**:
All rules of a workspace, with what happens to that which no rule names.
_Avoid_: firewall

**Traffic**:
The list of which program talked to which host, how much, and what was denied.
_Avoid_: log, connections

**Evidence**:
What is known about the process behind a connection: its file with the hash, its user, parents, container and command
line. It is for people to look at, and no rule depends on it.
_Avoid_: signature (Linux programs have none), attestation

**Origin**:
What comparing a program's file with the image tells: the same, the same under another name, changed, or not from there.
_Avoid_: trusted, verified

**Way out**:
The network that a connection leaves through: the Mac's own, or the iPhone's.
_Avoid_: uplink, egress

**Plan**:
Which addresses take which way out.
_Avoid_: routing table, routes (those are what Linux makes of it)

**Pinned name**:
A host name that always has the address that the user gave it.
_Avoid_: hosts entry, alias

**Forward**:
A port of the Mac that leads to one port of a pod or a k3s service.
_Avoid_: tunnel, published port

**Published port**:
A port that a program in a workspace listens on, offered on the computer that runs it without being asked.
_Avoid_: forward

**Proxy**:
A port of this computer through which other programs use the network of a workspace.
_Avoid_: VPN, gateway

### Computers

**Host**:
A computer that runs workspaces: This Mac, or a remote server. In a rule, a host is instead the name or
address that a program talks to.
_Avoid_: machine, node

**Remote server**:
Another computer whose workspaces are used in this window.
_Avoid_: peer, client

**Link**:
The permission for one other app to use the workspaces of this computer, until it is revoked.
_Avoid_: invite, token, connection

**Terminal**:
The entry below a host for shells of that computer itself, outside every workspace. Shells of a workspace
are tabs.
_Avoid_: console
