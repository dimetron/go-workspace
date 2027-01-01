# Architecture

go-workspace runs Linux workspaces on a Mac. Each is a guest of
[gvx](https://github.com/gfire-sigs/gvx): gVisor's kernel, running as one ordinary macOS process on
Hypervisor.framework. There is no VM image, no root access, no kernel extension and no cgo.

This page shows how the parts fit together. Why they are that way is in the
[decision records](README.md#decision-records), and the words are in the [glossary](../GLOSSARY.md).

- [Processes](#processes)
- [Modules](#modules)
- [Seams](#seams)
- [How a workspace starts](#how-a-workspace-starts)
- [The way of a connection](#the-way-of-a-connection)
- [Browser tabs and terminals](#browser-tabs-and-terminals)
- [Workspaces of another computer](#workspaces-of-another-computer)
- [State](#state)
- [Who is trusted with what](#who-is-trusted-with-what)
- [Tests](#tests)

## Processes

```mermaid
flowchart TB
  subgraph mac["macOS, your account"]
    page["Window<br>app/frontend in a web view"]
    app["go-workspace.app<br>app/"]
    cli["go-workspace workspace, project, …<br>cmd/go-workspace"]
    subgraph h1["Helper of workspace shop: go-workspace run"]
      k1["gVisor kernel, network rules, phone link"]
      g1["Guest: shells, agents, Docker, k3s"]
      g1 -->|system calls| k1
    end
    subgraph h2["Helper of workspace trial"]
      k2["another kernel and guest"]
    end
  end
  page <-->|calls and events| app
  cli -->|control.sock| app
  app -->|"starts; pipes, sockets"| h1
  app -->|"starts; pipes, sockets"| h2
```

- **The app** owns everything: the window and the command line only ask it. So both always agree.
- **A helper** is one process for each running workspace, and holds the kernel, the memory and the
  network of its guest. Only this program may use the hypervisor.
- **No guest outlives the app.** Process 1 of the guest ends when the app's end of a pipe closes, also
  after a crash.
- Terminals and commands are short-lived helpers too. They join a guest over its control socket.

## Modules

An arrow means "uses". An arrow past a neighbour is left out: `remote`, for example, also uses `workspace` and
`guest` directly. The program of the helper is `cmd/go-workspace`, that of the guest `cmd/go-workspace-guest`. Small modules that many use (`applog`, `files`, `keychain`, `cocoa`, `profile`) are left out.

```mermaid
flowchart TB
  main["app/main.go<br>joins the parts"]
  subgraph appmod["app/internal: the app"]
    command
    browser
    remote
    proxy
    project
    workspace
    hostdefault
    macshell
    guest
  end
  subgraph root["internal: shared"]
    control
    netwatch
    routing
    sshagent
  end
  subgraph helper["the helper"]
    natwatch
    phonelink
  end
  subgraph linux["in the guest"]
    inguest
    addons
  end
  main --> command & browser & remote & proxy
  command --> project & remote & proxy & control
  browser --> remote & macshell
  remote --> project & macshell & control
  proxy --> control
  project --> workspace
  workspace --> guest & hostdefault & netwatch
  hostdefault & macshell --> guest
  guest --> netwatch & routing & sshagent
  natwatch --> netwatch & phonelink & routing
  inguest --> addons & sshagent & routing
```

| Module | What it hides behind its interface | Decisions |
|---|---|---|
| `guest` | One running workspace: boot, terminals, shares, add-ons, forwards, snapshots, lent keys. Callers say `Start`, `Pause`, `Terminal`, and never see a gvx flag. The deepest module of the app. | [app](app/ADR.md), [addons](addons/ADR.md), [sshagent](sshagent/ADR.md) |
| `workspace` | The list of workspaces, their saved settings, what each may use, and the resources of all | [app](app/ADR.md) |
| `project` | Repositories and worktrees in workspaces, the task board, GitHub and GitLab | [projects](projects/ADR.md) |
| `remote` | `Remotes` uses the workspaces of other computers, `Links` offers those of this one | [remote](remote/ADR.md) |
| `browser` | Native web views over the window, each loading from the network of a workspace | [app](app/ADR.md) |
| `proxy`, `command` | The network of a workspace for other programs; the answers to the command line | [cli](cli/ADR.md) |
| `hostdefault` | Lending the Mac's `docker` and `kubectl` to one workspace, and putting back what was there | [addons](addons/ADR.md) |
| `netwatch` | The policy and the counters. It knows nothing of gvx, so its tests need no guest | [netwatch](netwatch/ADR.md) |
| `natwatch` | One call, `Attach`, adds the rules and the phone link to gvx's network | [netwatch](netwatch/ADR.md) |
| `phonelink` | A small network stack for `phone0`, whose only way out is the dialer it is given | [phone](phone/ADR.md) |
| `routing` | The plan: which addresses take which way out | [phone](phone/ADR.md) |
| `inguest`, `addons` | What only works inside: the agent's socket, the proxy, routes, the state of the add-ons | [addons](addons/ADR.md) |

There are two Go modules, the root and `app/`. The helper and the guest's program need no window toolkit,
so they are in the root. Around the code are the image (`Dockerfile`, `apk.list`, `guest/`, see
[image](image/ADR.md)) and the page (`app/frontend`, plain JavaScript without a build step).

## Seams

These are the places where one side can change without the other.

| Seam | Interface | Adapters |
|---|---|---|
| Operating system | Functions with the same name in `*_darwin.go`, `*_linux.go` and `*_windows.go` | macOS, Linux and Windows |
| Window or no window | `workspace.Workspaces` with its hooks `Emit`, `Ask`, `Choose` and `Save` | `app/main.go` shows dialogs and events; `app/server` has no window |
| Here or on another computer | The ID of a workspace: `main` is here, `work:main` is on the server `work` (`frontend/services.js`) | the app's own modules, and `Remotes.Call` |
| Command line to app | `internal/control`: JSON over a Unix socket that only this user can open | the running app, and the server |
| Policy to kernel | `natwatch` calls `netwatch` for each name, connection and flow | gvx's NAT on `eth0`, and `phonelink` on `phone0` |
| Passwords | `keychain`: save, read and delete | the login keychain, and an encrypted file |
| The page to the app | `/wails/runtime.js` | Wails, and the made-up data of `cmd/screenshots` |

## How a workspace starts

The order matters: gvx locks its own process down before any code of the guest runs, and macOS then
refuses to open new files and devices.

```mermaid
sequenceDiagram
  participant A as App (guest)
  participant H as Helper
  participant K as gVisor kernel
  participant G as Guest
  A->>A: snapshot "Before the update", if the image is new
  A->>H: go-workspace run, with volumes, sockets and Access
  A->>H: first network configuration, through a pipe
  H->>H: natwatch.Attach: rules and phone link
  H->>K: lock the process down, then start the kernel
  K->>G: process 1, a shell that waits for the app
  loop every 100 ms until it works
    A->>G: open /dev/netwatch
  end
  Note over K,G: now the rules can tell programs apart
  A->>G: mount the shares
  A->>A: open Docker's socket and the k3s port on the Mac
  A-->>A: running
  A->>G: add-ons that start with the workspace
```

While it runs, the app sends each change of rules or plan down the same pipe, and the helper reports
the traffic back every second.

```mermaid
stateDiagram-v2
  [*] --> stopped
  stopped --> starting: Start
  starting --> running: ready
  starting --> stopped: did not start
  running --> paused: Pause
  paused --> running: Resume
  running --> stopped: Stop, or it ended by itself
  paused --> stopped: Stop
```

## The way of a connection

```mermaid
flowchart LR
  p["Program, container or pod"] --> s["gVisor network stack"]
  s -->|routes from the plan| e["eth0 10.0.2.15"]
  s -->|routes from the plan| f["phone0 10.0.3.15"]
  subgraph hooks["In the helper, on the Mac's side"]
    e --> n["gvx NAT"]
    f --> l["phonelink"]
    n --> r1{"rules"}
    l --> r2{"the same rules"}
  end
  r1 -->|allowed| m["socket of macOS:<br>Wi-Fi, Ethernet, VPN"]
  r2 -->|allowed| i["socket bound<br>to the iPhone"]
  r1 & r2 -->|denied| x["refused, and<br>shown in Traffic"]
```

- The rules: `natwatch` finds the program and the host, and asks `netwatch`. The program is the owner of the socket in the kernel's own tables, and the host is known from DNS
  answers and from what the connection says first. Nothing in the guest takes part, so root there cannot switch it off.
- `natwatch` also collects evidence about the process: the hash of the file that it runs, its user, parents, container and command
  line. The app compares the hash with its image (`origin.go`). No rule depends on it. See [the ADR](netwatch/ADR.md#evidence-about-processes).
- `phonelink` never falls back. Without the phone, its connections fail.
- Everything about addresses, DNS and Access is in [NETWORKING.md](NETWORKING.md).

**Coming in**, gvx offers each port that opens in a guest on the computer that runs it. On a Mac that is
`0.0.0.0`, so the local network reaches it too; on Windows and on a Linux server it is `127.0.0.1`
(`PublishAddr`). Docker's socket and the k3s API are different: they lead to the app first, which checks
whether the user allows their use, and asks before a container gets a new folder of the Mac.

## Browser tabs and terminals

```mermaid
flowchart LR
  tab["Browser tab<br>native web view"] -->|"SOCKS, password"| gw["gateway in the app<br>127.0.0.1, random port"]
  gw -->|browser.sock| px["go-workspace-guest proxy"]
  px --> net["routes and rules of the guest"]
  term["Terminal in the page"] <-->|"stream, no port"| app["Remotes.Terminal"]
  app <-->|"helper, control socket"| sh["zsh in the guest"]
  app <-->|only for @mac| ms["macshell: a shell of the Mac"]
```

The command `browser` in a workspace asks `go-workspace-guest tabs`, whose pipes lead to the app (`internal/tabs`).
`Browser.Answer` has the page make the tab, and reads only tabs that were made this way.

A tab loads from the network of the workspace and never from the Mac's, DNS included. It is a web view
apart from the app's page, and has none of the app's functions.

## Workspaces of another computer

```mermaid
flowchart LR
  subgraph here["This Mac"]
    w["Window"] --> rs["Remotes"]
  end
  subgraph there["The server work"]
    ln["Links"] -->|"only what peerMethods lists"| ws["workspace, project"]
    ws --> gs["its guests"]
  end
  rs <-->|"TLS 1.3, port 47600<br>certificate and secret from the link"| ln
```

Calls, events, terminals and browser tabs share this connection. The other app does all the work, so
nothing of its workspaces is stored here. A server without a window (`app/server`) is the same
from the outside.

## State

| What | Where | Owner |
|---|---|---|
| Workspaces, settings, rules, plan | `workspaces.json` | `workspace` |
| Projects and tasks; local tasks | `projects.json`; `tasks.db` | `project` |
| Servers, and links to this computer | `remotes.json`; `links.json`, `links.pem` | `remote` |
| Secrets of servers | login keychain | `keychain` |
| Files of a workspace | `workspaces/ID/volumes`, `snapshots` | `guest` |
| All else in a guest | memory, gone at its stop | |

The page keeps only how it looks, such as the width of the list, and edits that were not saved. A change
goes one way: a call changes the state in Go, which emits an event, and the event goes to the page, the
menu bar and all linked apps alike. All folders are in [app/LAYOUT.md](app/LAYOUT.md).

## Who is trusted with what

- **Guest to Mac.** gvx's process is locked down by a macOS sandbox profile. What the guest can reach
  of the Mac are the shares, and its network as far as Access allows.
- **Workspace to workspace.** Each is a separate process with its own volumes. Both can reach the
  published ports of the other through the Mac, unless their Access excludes it.
- **Program to network.** Rules for hosts hold against root in the guest. Rules for programs do
  not. The gaps are in [netwatch/ADR.md](netwatch/ADR.md).
- **Local network to a workspace.** On a Mac, published ports are open to it. Whatever listens there
  needs its own login.
- **Another computer to this one.** Only while there is a link. Its holder has a shell in every
  workspace and can change them, but gets a shell of the Mac only if its user allows that for the
  link, and can neither share its folders nor change its `docker` and `kubectl`.
- **The window to the Mac.** Terminal below a Mac opens shells of the user, without isolation. The
  app's own page can ask for one, and another computer as said above.
- **Web pages to the app.** Browser tabs cannot call the app, and reach only the guest's network.
- **Guest to browser tabs.** Programs can open web pages in the window, and read those tabs but no others. See
  [app/ADR.md](app/ADR.md).

What separates containers, workspaces and the Mac is in [DOCKER_K3S.md](DOCKER_K3S.md).

## Tests

| Command | What runs | Needs |
|---|---|---|
| `task test` | unit tests of both Go modules, and `go vet` for Linux and Windows | nothing |
| `task test:guest` | `inguest` inside a real guest | the hypervisor |
| `task test:live` | whole workspaces: isolation, rules, Docker, k3s, snapshots, links | the hypervisor, the internet, time |

GitHub runs only the first, as its Macs have no hypervisor, and builds the image on Linux.
