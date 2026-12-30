# Docker, k3s and isolation

Each workspace has its own Docker and its own k3s. This page says what
separates them from the Mac, from other workspaces and from each other, and
how to use them. Statements marked with ✓ were tested in a guest on
2026-12-28.

## In short

- **The workspace is the sandbox. Containers inside it are not.** Between a
  workspace and the Mac stands a separate kernel. Between two containers of one
  workspace stands only what containers always have: namespaces and cgroups.
- Put things that must not trust each other into **different workspaces**.
- A container with all rights (`--privileged`, or with Docker's socket) controls
  its workspace. It still cannot get to the Mac's files or to another workspace.

## The layers

```
 macOS, your account
 ├── go-workspace.app
 ├── workspace "Main"   = one macOS process, locked down by a sandbox profile
 │    └── gVisor kernel (Linux system calls, own memory, own network stack)
 │         ├── shell, editor, your projects           all as root of the guest
 │         ├── containerd ── one store of images, namespace k8s.io
 │         │    ├── dockerd ── containers, bridge network docker0
 │         │    └── k3s ────── pods, network cni0
 │         └── volumes: projects, docker, k3s, registry, packages
 └── workspace "Client" = another process, kernel and set of volumes
```

| Boundary | What enforces it | How strong |
|---|---|---|
| workspace → Mac | Programs run in a virtual machine of Apple's hypervisor. Their system calls go to gVisor's kernel, written in Go, not to macOS. That process can open only its own files and sockets. | the one to rely on |
| workspace → workspace | Separate processes, kernels and volumes. | the same |
| container → workspace | Namespaces, cgroups, reduced capabilities and Docker's seccomp profile, all provided by gVisor's kernel. | as with ordinary containers |
| container → container | The same, plus separate Docker networks. | as with ordinary containers |
| pod → pod | The same. Pods reach each other unless a NetworkPolicy says no. | as in any cluster |

There is no Linux virtual machine that all containers of the Mac share, as with
Docker Desktop, Rancher Desktop or OrbStack. A container that breaks out of
Docker lands in its workspace, next to your projects there, and not in a
machine that has your home folder mounted.

## What a container sees

| | ordinary container | `--privileged` container |
|---|---|---|
| Files of the Mac | no ✓ | no ✓ |
| `/projects` and other files of the workspace | only with `-v` ✓ | treat as yes |
| Processes of the workspace | no ✓ | with `--pid=host` ✓ |
| Devices | the harmless ones (`null`, `tty`, …) ✓ | all of the workspace ✓ |
| Capabilities | Docker's usual set ✓ | all ✓ |
| Containers in the same Docker network | yes ✓ | yes |
| Containers in another Docker network | no ✓ | no |

**`-v` mounts a folder of the workspace, or one of the Mac that you share with it.** The app
asks before it shares a new one. See [Folders of the Mac](#folders-of-the-mac).

**Limits** for memory, processors and processes (`-m`, `--cpus`,
`--pids-limit`) can be set, but do not count on them to protect the workspace: a
container with 64 MB copied a block of 200 MB without being stopped ✓. All
workspaces share the Mac's memory and processors.

## Who controls whom

- Whoever reaches **Docker's socket** is root in the workspace. It is
  `/var/run/docker.sock` there, and `docker.sock` in the workspace's folder on
  the Mac, which only your account can open.
- The **`kubeconfig.yaml`** of a workspace gives full control of the cluster,
  and so of the workspace. It is readable by your account only. The API listens
  on `127.0.0.1` with a new port at each start.
- **Docker and k3s share one containerd.** Docker's `docker rmi` can delete an
  image that a pod needs, and the other way round. Docker does not list k3s's
  pods, but both have the same power over the workspace, so neither protects
  itself from the other.

## Shared images

An image that `docker build` makes can run as a pod at once, without a push:

```sh
docker build -t app:1 .
kubectl run app --image=app:1 --image-pull-policy=Never
```

`IfNotPresent`, the default for tags other than `latest`, works as well.

Tools that must push and pull can use the **image registry**, which is off until
you install it in the Containers screen:

```sh
docker tag app:1 localhost:5000/app:1
docker push localhost:5000/app:1
kubectl run app --image=localhost:5000/app:1
```

It needs no login, because it listens inside the workspace only. Its images have
a volume of their own and survive removing Docker, k3s or both.

## Network

- Containers and pods leave through the workspace, so its **network rules
  apply to them**. Denied hosts are refused, also with `--network host` ✓.
- Rules for a **program** apply too, by the path *inside* the container: a rule
  for `/usr/bin/curl` also covers `/usr/bin/curl` in any container ✓. This is a
  convenience and not a boundary, as a program can be copied to another name.
  Use rules for hosts to keep something in.
- The pods, services and names of k3s (`10.42.0.0/16`, `10.43.0.0/16` and
  `cluster.local`) have **default rules that allow them**, so a cluster also works
  with "Deny" for everything without a rule. What it downloads still needs rules.
  You can change or delete the default ones.
- Ports of `docker run -p`, and every other port that opens in a workspace,
  appear on **all addresses of the Mac** if they are free there, also those that you give as
  `127.0.0.1:…`. So all programs on the Mac can use them, **other machines in your network** too, and
  other workspaces that may reach the Mac. On Windows and on a Linux server they open on `127.0.0.1` only.
- NodePort and LoadBalancer services do not open on the Mac. Use **Forward** in
  the Containers screen. If you enter a port there, it is kept: it opens with the workspace.
  `http://shop.localhost:8080` then works in the browsers of the Mac and in the browser tabs of the
  workspace. In its terminals it does not.
- For an ingress with a name for each app, forward its port once: `web.localhost:30080` and
  `login.localhost:30080` both lead there. Use the port that the apps have in their own addresses, or a
  login may lead to the wrong one.

The host name of a workspace is its ID and `.sandbox`, such as `shop.sandbox`. The node of its
cluster is called `gvx` in all workspaces: volumes belong to a node by its name, so a new name
would cut them off, for example in a duplicate of the workspace.

### The Mac from inside

`host.docker.internal` is the Mac: in the shells of a workspace, in containers and in pods, with no
`extra_hosts`. A server that listens on `127.0.0.1:11434` of the Mac is
`http://host.docker.internal:11434` there. The network rules of the workspace still apply; the
address behind the name is `10.0.2.2`.

The app adds the name to each container that is created with the `docker` command of the Mac, and
the cluster has an entry for it in the ConfigMap `coredns-custom`. Containers created in a shell of
the workspace ask the workspace's DNS server, which knows the name unless Tailscale or another
network replaced it: use `--add-host host.docker.internal:host-gateway` for those.

## Sandboxes inside pods

kagent runs its agents with Agent Substrate, which starts gVisor (`runsc`) in a pod: a
gVisor inside ours. That needs our fork of gvx, github.com/dimetron/gvx, branch
`consolidated`. Its changelog lists what was missing. If such an agent does not get
ready, look at the log of its worker pod: `kubectl logs -n kagent deploy/kagent-default`.
Several agents that start at once are slow, and may need a second try.

Substrate also asks every node for `net.ipv4.conf.all.proxy_arp=1`. k3s starts with it here, so
a cluster needs no step of its own. Its `proxy_ndp`, the same for IPv6, does not exist in gvx;
the cluster has IPv4 only.

Substrate's `atelet` downloads and unpacks the image of each agent once, into `/var/lib/ate`,
which is in the volume of k3s. It deletes all of them when the boot ID of the node has changed,
because a crash can leave its files incomplete. Each start of a workspace has a new boot ID, so
every agent had to download its image again. Therefore `addon halt` notes that all files are on
the disk, and at the next start `addon` gives atelet's cache the new ID. After a crash, or when
a snapshot of a running workspace is restored, there is no such note, and atelet starts anew.

## Who may use Docker and k3s

A new workspace lets nobody outside use its Docker and k3s, and does not run Tailscale (`Access`
in `workspaces.go`). Commands inside the workspace always work.

- **Docker:** the app serves `docker.sock` on the Mac. While access is off, each request gets an error that says so.
- **k3s:** the app serves the API on a port of 127.0.0.1, and writes the kubeconfig only while access is on. gvx
  offers every open port of the guest on the Mac unless there is a rule for it. So port 6443 always has
  one, to a socket in the app's private folder. Without it, "off" would open the API to the network.
  The ports that the parts of k3s use among themselves (6444, 10248 to 10259) have such rules too.
- **Tailscale:** the `addon` command does not start the service. This is a default, no wall: a program that is root
  in the workspace can start `tailscaled` by itself.
- Ports of containers and forwarded ports are not part of this.

## Tailscale

| Where | What it needs | Here |
|---|---|---|
| `tailscale up` in a workspace | `/dev/net/tun`, no strict `rp_filter` | the default |
| the same as exit node or subnet router | `net.ipv4.ip_forward=1`, `net.ipv6.conf.all.forwarding=1` | set when Tailscale starts |
| the Tailscale operator in k3s | the same two, in the pod; its proxies set them themselves | nothing to do |

Tailscale does not need `proxy_arp`, but the two can meet. With it, a node answers ARP requests for
each address that it routes to another link. So do not combine `tailscale set --accept-routes` with a
subnet router for a network that the workspace is in itself. The
workspace could then answer for other computers there. `--accept-routes` is off by default on Linux.

## Using them

In a terminal of the workspace, `docker`, `kubectl` (also as `k`), k9s and helm just work.
`oc`, the command line of OpenShift, is there too.
The app links `~/.kube/config` there to the cluster, unless you have such a file.

From the Mac, copy the lines from the Containers screen. For the first
workspace they are:

```sh
export DOCKER_HOST="unix://$HOME/Library/Caches/go-workspace/docker.sock"
export KUBECONFIG="$HOME/Library/Caches/go-workspace/kubeconfig.yaml"
```

The folder of any other one is `workspaces/ID` below that. Or switch on **Use
this workspace for docker and kubectl on this Mac**: while they run, all your
terminals use them, and your former settings come back when they stop.

## Folders of the Mac

`docker compose up` works in a folder of the Mac as it does with Docker Desktop:

1. Compose asks the workspace's Docker for a container that mounts `/Users/you/shop`.
2. If that folder is not shared yet, the app asks you. It offers the folder of the Compose project.
   After "Don't Share" the command fails and names the way to allow it.
3. The app mounts the folder in the workspace under the same path, and Docker starts the container.
4. `ports: ["127.0.0.1:4000:4000"]` answers on `http://localhost:4000/` of the Mac.

Changes are visible on both sides within a second, and programs that watch files are told. In the workspace each user owns the files, so a
container that runs as an ordinary user can write; on the Mac they stay yours. `chown` has no
effect there.

Every program in the workspace can use a shared folder, with the `.env` files in it. The settings
list the folders and make them read-only, as does the command line:

```sh
go-workspace workspace share main ~/shop [--read-only]
go-workspace workspace shares main
go-workspace workspace unshare main ~/shop
```

When you stop sharing a folder, running containers lose it at once.

The app refuses the home folder as a whole, its hidden folders and its Library, because of the
passwords and keys in them, and everything outside `/Users` and `/Volumes`. Other paths, such as
`/var/run/docker.sock`, are those of the workspace. Sockets do not work in a shared folder.

Docker starts containers with `restart: always` by itself. If a folder of one is not shared then,
the app asks after Docker has started, and starts the container again with the folder. The Start
button in the Containers screen asks as well. In a shell of the workspace nobody asks: only folders
that are shared already are there, and for others Docker makes an empty folder, as always on Linux.

If another program has a port on one address of the Mac, as `tailscale serve` does on the one of
the tailnet, the app offers the port of the container on `localhost` only, and logs that.

### What is fast

Microseconds for each of 6000 small files, on an M2 Max:

| | shared folder | the Mac itself | the workspace's disk or a volume |
|---|---|---|---|
| create | 204-245 | 197 | 21 |
| read | 109-249 | 50-73 | 21-23 |
| delete | 127-137 | 140 | 5 |

So share the source code, and put what has many small files or a database in a volume. For Node:

```yaml
volumes: [".:/app", "node_modules:/app/node_modules"]
```

The app does not copy read-only folders into the workspace. That would make reads faster, but a
container would no longer see what you change on the Mac, which is why most of them are mounted.

## When the Mac is busy

A cluster notices when the Mac has no CPU time left for it. Its API server then answers
in seconds instead of milliseconds. Controllers that cannot renew their lease within 5 to
10 seconds end on purpose ("leader election lost"), and probes fail with them. Inside, it
looks as if k3s or its database were slow: the load average is always 0 there, and
programs seem to use CPU time that they only waited for.

Large builds on the Mac are the usual cause. macOS shares the processors evenly among them
and the workspace. Run such a build in a lower class, and it gets what is left:

```sh
taskpolicy -c utility go test ./...
taskpolicy -c utility zsh            # and everything that you start in this shell
```

Measured on 12 cores with 24 busy threads: a workspace-like load kept 17-33% of its speed
beside a normal build, 92-99% beside one in this class. `nice`, or a higher priority for
the workspace, made no real difference. The other cause is memory: when macOS writes to
swap, everything stalls.

## What is kept

| | after a stop | after Remove | in a snapshot |
|---|---|---|---|
| Docker's images, containers, volumes | yes | no | yes |
| k3s's cluster and persistent volumes | yes | no | yes |
| Images shared by both | yes | with the second of the two | yes |
| Images that Substrate has unpacked for its agents | yes, not after a crash | no | if taken while stopped |
| Registry | yes | only with its own Remove | yes |
| `/projects` and the home folder `/root` | yes | yes | yes |
| Programs from `apk add` | installed again at the next start | | the list of them |
| Everything else, such as `/etc` | no | | no |

A stop gives containers up to 5 seconds to end, and tells PostgreSQL to close its files
at once. In a test it started again without a recovery.

A snapshot of a running workspace is like the state after a power failure:
databases recover from it, but stop the workspace first if you want to be sure.

## How to choose

| You want to | Do this |
|---|---|
| run code that you do not trust | a workspace of its own, network set to "Internet only" or "Nothing" |
| keep clients or credentials apart | one workspace for each |
| try something risky on a cluster | take a snapshot first, or duplicate the workspace |
| let a container build containers | mount `/var/run/docker.sock`, knowing that it then controls the workspace |
