# ADR: Mac app

Status: accepted, 2026-12-28

## Context

One window with everything: separate Linux workspaces, each with projects,
terminals, browser tabs, containers and a network. It must work without other
software. App and command line tool were first called go-wifi. A
workspace renames volumes that still have that name when it starts, also those from an old snapshot.
A version from before 2026-12-30 does not find them after that.

## Decisions

**Wails v3 with its cgo-free backend.** That backend is experimental. If it
fails, `Taskfile.yml` says how to switch to the cgo one.

**A workspace is one guest with its own data.** Several run side by side, and
each has its own projects, Docker, k3s, network rules and browser cookies. The
idea comes from [Agent Substrate](https://github.com/agent-substrate/substrate):
a named, stateful, sandboxed unit that starts and stops independently of its
data. Substrate itself runs on Kubernetes and is not used. Unlike there, a
stopped workspace keeps its files but not its memory: gvx refuses to checkpoint
a guest that has extensions, and the network rules are one.

**Snapshots and duplicates are clones of the volumes.** APFS copies a file in an
instant and shares the unchanged blocks, so a copy of 300 MB took 4 ms and no space.
The guest first writes everything to disk (`sync`). A copy of a running workspace
is like the disk after a power failure. Restoring first takes a snapshot of the
present state, then swaps both folders in one step. A duplicate has the same
data, rules and settings.

**The Resources screen shows what is really used.** Volumes are measured by the
blocks that they take on the Mac, and their contents by `du` in the running guest.
What snapshots take is counted by the place of each block on the disk (`F_LOG2PHYS_EXT`): all
that no workspace has any more, each block once. The size that APFS gives for a single file
leaves out what two snapshots share only with each other, so their sum can be far too low.
It is still shown as what deleting one alone frees. Deleting files in a workspace gives the
space back to the Mac at once. The screen can delete the build cache, snapshots
and Linux images of older app versions. It does not delete images or volumes:
Docker cannot tell which ones k3s uses. Processor and memory are read as in
Activity Monitor (memory of a workspace: see below), without WebKit's own processes.

**Data that must not get lost is in Application Support**, not in Caches as at
first: people and programs empty that one. The app moves older data at its next
start. Sockets and what can be made again stay in Caches. Time Machine leaves the
volumes out, as it would copy whole files of gigabytes after each change. See
[LAYOUT.md](LAYOUT.md).

**Projects are clones inside the workspace**, in the volume `/projects`. Nothing
of the Mac is mounted. Files, changes and diffs are read by programs in the
guest, because a repository's git configuration can name commands to run. The
Mac runs only `git ls-remote`, outside any repository, and `gh` or `glab`, with a checked repository and branch name, to look
up the pull or merge request with the user's own login.

**A worktree is a project too**, in `/projects/REPO--BRANCH`, listed under its
repository. Switching to it switches tabs, files, changes and request, and does
not touch what runs in the other branch. Those made with `git worktree add`
beside the repository in a shell are listed as well.

**Terminals are [ghostty-web](https://github.com/coder/ghostty-web)**: Ghostty's
terminal core as WebAssembly, with xterm.js's API. Its last release is a year
old, so a pinned `next` build is included. Ghostty's own `libghostty-vt` has no
renderer, and the full `ghostty.h` calls itself internal to Ghostty's Mac app.

**Copies go to the macOS clipboard through Wails**, not through WebKit's
`navigator.clipboard`, which allows a copy only right after a click. OSC 52 writes
are accepted from the shell in use only; reads are never answered.

**The title of the shell in use names its tab** (OSC 0 and 2). It is only ever text, without
invisible or reversing characters, because any program can send one, also over SSH. The page's
own icons and buttons stay as they are.
The page's security policy allows WebAssembly for this, but no other new code.

**The guest is a child process.** The app runs the `go-workspace` tool that it
carries in `Contents/Helpers` and joins the guest over its control socket. Only
that tool has the hypervisor entitlement. The guest's first program ends when
the app's end of a pipe closes, so no guest outlives the app.

**Passwords in the login keychain.** They are saved only after a connection
worked, and never appear in arguments, logs or browser storage.

**Browser tabs are native web views laid over the window.** Wails has one web
view per window, so the app adds its own through AppKit. They share nothing
with the app's page: no functions of the app, no cookies, nothing on disk. This
needs macOS 14.

**Pages load from the guest's network, never from the Mac's.** The tabs use a
SOCKS proxy on a random port of `127.0.0.1`, with a random password, that leads
to a proxy in the guest. That one follows the sandbox's network setting and routes. Each
workspace has its own proxy and cookies.

**Programs in a workspace use browser tabs of their own** (2027-01-01), with the command `browser`, so that an
agent sees a page as it is after its scripts ran. A browser in the image would be large and nobody would see what
it does. What a program can do is open web addresses, and read and close tabs that it opened:

- These tabs share cookies with each other, but not with those of the user, which a program cannot reach. Otherwise
  each agent could read whatever the user is signed in to.
- They show no files. In other tabs `file:` is the Mac, and files of the Mac are not for the workspace.
- The network is that of every browser tab, so rules for hosts and Access hold. But rules for programs see the proxy
  and not the one that asked: a program that may not reach a host can read it with `browser`, unless the rule is for the host or
  for "Browser tabs".
- A workspace has at most 10 of them, and each opens behind the tab in use, so that it takes no keys from the user.
- It is always on: pages that an agent chooses run in WebKit's own sandbox, as those do that the user opens.

The requests go through the pipes of `go-workspace-guest tabs`, like those of the SSH agent, so the Mac needs no port
and no socket. A server without a window does not start it, and on Windows pages are in Edge, which the app cannot read.

**No USB WiFi adapter any more** (2026-12-30). The app began as a way to use an adapter that macOS
has no driver for, with a driver of its own in the guest. The network of the Mac and the iPhone
are enough, so the driver, the USB proxy, the WiFi screen and the saved passwords are gone, about
10,000 lines of Go and the firmware in the image. Settings from before still load: what went through WiFi goes
through the Mac. Passwords that were saved stay in the login keychain as "WiFi in go-workspace"
until the user deletes them there.

## Consequences

- The app is signed ad hoc. After a rebuild macOS may ask once whether it may
  use a saved password. Another Mac needs its own build or a real signature.
- Two copies of the app cannot run together: they share the volumes.
- When a workspace stops, only `/projects`, `/root`, Docker, k3s and the registry are kept.
- Snapshots and duplicates include `/root`, so also logins that programs keep there.
- Snapshots are on the same disk. They are no backup.
- Private repositories need a login in the guest. Clone them from a shell.
- Deleting a project or a workspace also deletes work that was not pushed.
  Its snapshots go too. The last workspace cannot be deleted.

## The command line controls the app

The app owns the running guests, so `go-workspace workspace` and `project` ask it to do the
work instead of doing it themselves. It listens on `~/Library/Caches/go-workspace/control.sock`
(mode 0600) for JSON requests (`internal/control`). Guests cannot reach the socket. Whoever
runs programs as this user can, but they could change the files of the app as well. For `exec`,
the app only says where the guest is, and the tool connects to it directly.

Only one app runs at a time, because two would use the same volumes.

## Screens show one section at a time

The settings were long pages to scroll. Each screen about a workspace (Containers, Network,
Workspace settings) now has a list of sections on its left, which also says how each one
stands, and shows only one. Within a section, tabs separate what is seldom needed. The title
bar has a list to change the workspace. In Resources, the three figures at the top are the tabs.

## Shells of the Mac

"Terminal" below a Mac is a place with tabs, not a workspace: it has no settings, containers, traffic
or browser. The page asks for it with `@mac` in place of the ID of a workspace, which no ID can be,
or `work:@mac` for the server `work`. What answers other Macs refuses it unless the link allows it
(see [remote/ADR.md](../remote/ADR.md)), and a test checks that. The window's streams use no
port, so neither web pages nor other programs reach them.

## Memory and process 1 of a workspace

**The first process collects ended ones.** It was `cat`, which ends when the app closes its
input but never waits for children. What Docker and k3s orphan stayed as zombies: 45 after 12
minutes with a cluster. A shell now waits for that `cat`, and collects every orphan meanwhile.

**The memory of a workspace is counted from its regions.** macOS adds each page of the guest
to the footprint twice, once for the helper and once for the virtual machine: a program
of 1.6 GB raised it by 3.2 GB, the Mac's use by about 1.6 GB. So Resources adds up
the dirty and compressed pages of the regions (`proc_pidinfo`) and shows less than Activity
Monitor. This is only for processes above 256 MB, at most every 10 seconds.

**A table splits that memory** into Linux programs, gVisor, helpers and the app. gvx maps the memory
of the programs in pieces of 1 GB, which macOS puts above `0x7000000000`. The Go heap can be there
too, so the helper tells an address in its heap (`/debug/heap-address`). Compressed pages count by their
size before compression, and can be in the swap file: macOS does not tell which.

**The kernel of a guest collects garbage at 25%, not at Go's 100%.** gvx keeps the files of all
running programs in the Go heap: 2.7 GB of 3.0 GB with a cluster, which could grow to 6 GB
before a collection. With the same load, 10 times a mapped file of 300 MB, the heap took 489 MB instead of
787 MB, in the same time. `GOGC` still overrides it. The rest is for gvx itself: on macOS
the file cache is in the heap because guest pages are mapped by pointer there.

**One port for all profiles.** The helper offers its profiles on a socket in its private folder,
and the app passes them on. The Mac's own loopback is open to guests as 10.0.2.2, so the
helper's network filter refuses that one port.

## Containers that Docker starts by itself

The Docker socket on the Mac asks for the folders of a container before it passes a request on.
`dockerd` also starts containers without a request, so after each start of Docker the app compares
the folders of all containers that run, or should, with those that are there. It asks for the rest
and restarts these containers. It does so afterwards, not before: the question can wait for a user
who is away, and Docker must not.

## Ports that are partly taken

gvx offers ports on `0.0.0.0`, which fails if a program has the port on any single address. The app
reads gvx's warning and adds a rule for `127.0.0.1`. It removes the rule when nothing in the guest
listens on the port or forwards it any more; it looks every 10 seconds.

## The app under a rebuild and under two starts

`task app` builds in `build/stage` and renames at the end. It once deleted the bundle first, and an
app that ran from there lost its helper: Go ends a child that cannot run its program with `exit`,
Apple's libraries crash in that, and macOS reported a crash of the app every few seconds. Commands
of the helper now fail before the fork if it is gone.

A start that waited for another one with the same settings does nothing. The window starts
workspaces when it opens, and `go-workspace workspace start` at that moment ended the new guest.

To test the whole app beside the one in use, build it with `-ldflags '-X main.instance=NAME'` and
run it with another `HOME`.

## Files: tree, editor and previews

The side panel has the files of a project, the home folder, or a Mac. On a Mac it follows the folder of
the terminal. A click opens a tab: Markdown and HTML as they look, with Edit and Both beside it, and the
rest as text. ⌘P finds a file by a part of its name.

- **A preview runs nothing in the app's page.** Markdown is built from elements, never from its HTML
  (`markdown.js`). HTML, pictures and PDFs are native views apart from the window, like browser tabs.
- **Saving never undoes another change.** Each save names the version that was read. If the file has
  changed since, the tab offers both. Changes that were not saved survive the end of the app.
- **New Folder, New File, Delete.** On a Mac, Delete moves to the Trash. A workspace has none, so there it
  asks. It refuses the project itself and shared folders (`toDelete`, `Mac.Delete`).

## Windows

The same app, with other parts in `*_windows.go`. What differs, and why:

- **The hypervisor has to be switched on**, by an administrator and with a restart (`internal/setup`). Windows
  in a virtual machine on a Mac has none. For that there is a compatibility mode, gvx's systrap. Windows
  cannot confine its system calls, so **nothing isolates Linux programs from Windows** there. It is never
  on by itself, and other computers cannot switch it on.
- **Starting a program takes about 0.2 s in that mode.** The normal prompt starts some 25 of them, so
  `guest/zsh/light.zsh` draws a similar one without any.
- **Terminals of a workspace do not use the console of Windows.** It draws everything anew and drops what it
  does not know. The helper's `attach` command carries keys and sizes in frames instead.
- **Browser tabs are windows of Edge** with a proxy into the workspace. Edge cannot send a password, so
  other programs of the PC can use that proxy while it is open.
- Folders of Windows reach a workspace through a server in the app (`mount serve`), not a bind mount.
