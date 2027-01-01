# Using the app

What each screen does. The words are explained in the [glossary](../GLOSSARY.md). The pictures show
made-up projects and figures.

## Workspaces

![The list of workspaces, a terminal in the project shop, and the traffic of its programs](images/workspaces.png)

- **Workspaces:** + makes one. Each is a Linux system of its own.
- **The list** is as wide as its names. Drag its right edge to change that, and double-click the edge
  to fit the names again. The menu above the list shows all hosts, or only one.
- **Pause**, beside Stop in the workspace settings and in the menu bar: all programs stop where they
  are, and go on with Resume. They use no processor meanwhile, but keep their memory. Connections
  can time out. Quitting the app stops the workspace.
- **Snapshots**, in the workspace settings: keep the present state, go back to it,
  or duplicate the workspace. The status bar shows how many there are and what they take together.
- **Resources**, in the bar on the left: processor, memory (Linux programs, gVisor, helpers and app apart), and a map of who uses the disk.
- **The host name** in a workspace is its ID and `.sandbox`, such as `shop.sandbox`.
- **Menu bar icon:** start, pause and stop workspaces.

## Projects and files

![The task board of a project, with a milestone, issues and branches](images/projects.png)

- **Projects:** + on a workspace clones a git repository into it. Files, changes and the pull
  or merge request are on the right (`gh` or `glab` must be signed in on the Mac for the last one).
  The Projects page has all repositories with their branches and requests, and a task board with
  milestones. Sync it with GitHub or GitLab issues, and start a workspace from a branch, task or
  request. See [projects/ADR.md](projects/ADR.md).
- **Worktrees:** the branch button on a project opens another branch, new or
  existing, in a folder of its own. Click between them to switch.
- **Local tasks**, first in Projects: a board for what belongs to no repository, in a database
  on this Mac.
- **Paths:** right-click a file, in Files or Changes, to copy its path or its path in the project.
  In Files also to rename (F2) or delete it. Open tabs follow a renamed file.

## Terminals and tabs

- **Tabs:** + opens a shell (⌘T) or a browser (⌘B). Each project has its own. ⌘W
  closes the tab. In a browser, ⌘R reloads the page, and − and + in its bar (⌘−, ⌘+,
  ⌘0) change its size.
- **Browser tabs for agents:** programs in a workspace can open pages and read them, with the command
  `browser`: `browser open localhost:3000` prints the number of the tab, and then `browser go 3 ADDRESS` goes
  to another page, `browser text 3` and `browser html 3` print it as it is after its scripts ran, and `browser
  list` and `browser close 3` do what they say. Such a tab opens behind the one in use and says
  "Workspace can read this". Programs cannot use the tabs that you open, nor what you are signed in to there.
  But what you sign in to in one of theirs, they can read. It needs the app on a Mac.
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
  Claude Code does not update itself, and Remote Control, artifacts, and the connectors, skills and plugins of your
  claude.ai account are off ([why](image/ADR.md)).
- **Terminal**, below This Mac, in the menu of the + button or with ⇧⌘T: shells of the Mac
  itself, in your home folder. ⌘T always opens one in the workspace.
  They are not in a sandbox and can do whatever you can. Each connected server has one as well, if
  Terminal is switched on for your link on that Mac: Remote servers, Manage. It is off at first.

## Containers and network

![Docker in a workspace, with three running containers](images/containers.png)

![Ports of the cluster that are forwarded, two of them each time the workspace starts](images/ports.png)

![The interfaces of a workspace, and which addresses go through the Mac](images/network.png)

- **Ports of a workspace open on the Mac, and on a Mac they are open to your network too**: gvx offers
  every port that a program or container listens on at `0.0.0.0`, if it is free. The k3s API stays on
  this Mac. See [NETWORKING.md](NETWORKING.md#coming-in).
- **Containers:** Docker, k3s and an image registry, installed when you want them.
  Start them with the workspace, choose the k3s version, edit Docker's settings,
  forward ports, or make them the default of this Mac's `docker` and `kubectl`.
  Docker and k3s share their images. `docker compose up` works in the folders of the Mac
  that you share. See [DOCKER_K3S.md](DOCKER_K3S.md).
- **Off in a new workspace:** Tailscale, and the use of its Docker and k3s from the Mac. Docker and k3s
  themselves are not even installed until you ask. Switch each on under Containers (Connect, or Tailscale), or
  with `go-workspace workspace access NAME docker | k3s | tailscale on`. It works at once, and off cuts what
  is connected. Workspaces from before this choice keep all three on.
- **Traffic**, on the right of a workspace: which program talks to which host,
  with rules to allow or deny it. The network inside k3s is allowed by default.
  Right-click the rules to export them to a JSON file.
- **Network rules** (the shield) is a screen for the same: all programs with a switch for each host, a history of their
  connections minute by minute, all rules, and a summary. The history is kept while the app runs, up to 3000 entries.
  Pick a host, such as `controlplane.tailscale.com`, to allow or deny its whole domain (`*.tailscale.com`), for that program
  or for any. You can also type `*.tailscale.com` under Rules. It includes `tailscale.com` itself. A rule for a longer name still wins.
  In a cluster with a service mesh such as Istio, the program is the proxy of the mesh (`ztunnel`), not the one in the pod.
  Hosts are sorted by **network**: the cluster, this computer, the local network (the subnets that the Mac is connected to now),
  the tailnet, other private networks such as an intranet or a lab, and the internet. Pick one to see only that. It goes by the
  address, so what Tailscale sends to reach another device counts as local or internet, and not as tailnet.

  ![The network rules of a workspace: its programs, their connections in the last hour, and a summary](images/rules.png)

  ![A rule for a whole domain](images/domain.png)

- **Files and processes**, in the same screen, tells what was behind the connections of a program: the SHA-256 of the file
  that ran, whether it is the one of the app's image, and each process with its user, its command line and what started it.
  More than one hash means that the file at this path changed, or that containers have their own. A warning is no proof of
  something bad: an update of a package also replaces the file of the image.
  **Export connections…** saves all this as JSON lines with the field names of the
  [Elastic Common Schema](https://www.elastic.co/guide/en/ecs/current/index.html), for a SIEM. Known kinds of secrets in command
  lines are hidden, but others can remain, so treat the file as confidential. The details are kept while the app runs.

  ![The files and processes of a program](images/evidence.png)

- **Network:** interfaces, routes, which addresses go through the Mac or the iPhone, DNS
  servers and names with a fixed address.
- **Tailscale:** once it is allowed, `tailscale up` in a shell joins your tailnet. The login is kept, and Tailscale
  starts with the workspace from then on. A duplicate of the workspace needs a login of its own.
  With `tailscale set --ssh`, `ssh root@NAME` works from your other computers, if the SSH rules
  of your tailnet allow it. For `ssh shop.sandbox`, add to `~/.ssh/config` on them, with your tailnet's name:

  ```
  Host *.sandbox
    User root
    ProxyCommand sh -c 'nc "$(echo %h | tr . -).TAILNET.ts.net" 22'
  ```

## Resources

![A map of the disk space that each workspace uses, by kind](images/resources.png)

The three figures at the top are tabs. A block of the map opens what is inside it, and offers to delete
what can be made again, such as the build cache.

## Keys and other computers

- **Your SSH keys and git settings**, in the workspace settings: clone, push and sign
  with the keys in 1Password or another SSH agent. They never enter the workspace.
  Another switch there copies your `~/.ssh/config` into it.
  See [sshagent/ADR.md](sshagent/ADR.md).
- **Remote servers:** use the workspaces of another Mac in this window. On that Mac, open
  Remote servers, Share, Create link. Here, Add server, and paste the link. It uses a port of
  the app itself, not SSH. Whoever has the link has a shell in every workspace of that Mac
  until you revoke it. See [remote/ADR.md](remote/ADR.md).
- **Command line:** `go-workspace workspace` and `go-workspace project` control the
  running app: list, create, start, stop, remove, exec, shell, add, open and sync. See
  [CLI.md](CLI.md).

## What is kept

Projects, the home folder `/root`, Docker, k3s and the registry are kept when a workspace stops, and
programs that you added with `apk` are installed again. Everything else is new at each start.

## Limits

- Containers can mount only the folders of the Mac that you share with the workspace.
- Containers in one workspace share its kernel. Use another workspace for what must be apart.
