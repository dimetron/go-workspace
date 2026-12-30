# ADR: Docker and k3s

Status: accepted, 2026-12-28

## Context

Both are useful in the guest, but they are large and not always wanted.

## Decisions

**Installed on demand** with Wolfi's packages, and k3s from its own release, by `/usr/local/bin/addon` in
the guest. The app only calls it, and it works in a terminal too.

**The state is read in Go, by `go-workspace-guest addons`** (`internal/addons`), and the script
only starts and stops. The app asks every 10 seconds while its window is visible.
The script ran docker, kubectl and jq eight times for that: 6.5 s and 2.9 s of CPU
time in a cluster of 76 pods. The Go code asks the sockets of all four at once:
0.08 s and 0.1 s. It reads the cluster with `resourceVersion=0`, which the API
server answers from memory. A service that stays and watches was not needed: it
would have to be started, restarted and kept in line, to save less than 1% of a core.

**Tailscale's service is known by its pid and its socket**, not by the name of its
process. Pods can have a `tailscaled` too. With one, ours was never started, and
switching Tailscale off would have ended the pod's.

**Four volumes keep the data**: Docker's, k3s's, the registry's and the package cache. Each
workspace has its own, in the folder described in [app/ADR.md](../app/ADR.md). After a restart, Start reinstalls
from the cache. Remove deletes the program and all its data.

**crun, not runc.** With Alpine's runc 1.6.1 every k3s pod failed with "change
mount propagation through procfd: invalid argument", which gVisor refuses. With
crun they run.

**k3s stays on `eth0`.** Its node address must not change when the iPhone takes over the default route.

**Docker's socket and the k3s API are for the Mac only.** The socket is forwarded to a Unix socket.
The k3s API gets a free port on `127.0.0.1`. Published container ports are
not: on a Mac they open on `0.0.0.0`, for the local network too (`PublishAddr`). The app shows the variables to set for `docker` and `kubectl`.

**A cluster port is forwarded by the app.** It listens on `127.0.0.1` and
carries each connection through the SOCKS proxy that the guest runs
for the browser, straight to the address of the service or pod. This needs no
`kubectl port-forward` process, and one failed connection does not end the
others. If the address does not answer, the app asks the cluster for it again
and keeps trying for about 8 seconds, so a forward survives a restarted pod.
Forwards end with k3s, the workspace or the app, unless they are kept.

**A kept forward belongs to the settings of the workspace.** It opens as soon as the
workspace runs, before the cluster does, and always with the same number. While
another program has that port, the app says so and tries again every 5 seconds. A resource in the
cluster was the other choice. It would end with a reset of the cluster, and whoever can change the
cluster could open ports of the Mac.

**A forward has the same address in a browser tab.** A tab uses the network of the workspace,
where the port does not exist. So connections of the tabs to `localhost`, and to any name under it, are
looked at first: those to the port of a forward go where it leads, all others to the workspace.
A name such as `shop.localhost` does not choose the target, only the port does. An ingress
behind the port can tell names apart.

**It never takes a port that is in use.** macOS lets a program listen on
`127.0.0.1` although another one has the same port on all addresses. The app
therefore tries to connect first. Without a chosen port it takes the same
number, or a free one if that is in use or reserved (below 1024).

**Autostart is per workspace** and off by default. The app starts the add-ons
after the boot, which does not wait for them: the registry, Docker, then k3s. It
starts only what is installed. A failure shows in the row of the add-on.

**Docker's daemon.json is edited in the app.** The app saves it with the
workspace, as `/etc` in the guest is new at each start, and writes it before
Docker starts, readable by root only. Before saving, it refuses the options that
belong to the add-on (sockets, data folders, runtimes, containerd), and dockerd
checks the rest once it is installed in the running guest. The last text with
which Docker has started is kept, to go back to. The client's `config.json` is
not shown or saved, as it holds logins.

**Docker and k3s share one containerd**, so `docker build -t app .` and then a
pod with `app` and `imagePullPolicy: Never` just works, and `docker images` shows
what k3s has pulled. Both already used the same containerd, snapshotter
(overlayfs) and image store, but each its own copy. `addon` now starts one with
the settings that k3s would write, and both use its namespace `k8s.io`.

- It belongs to neither. It runs while one of them does, so both start and stop
  in any order. Its data is in Docker's volume.
- `docker ps` does not list pods.
- The kubelet deletes no images, as they can be Docker's. Use
  `docker image prune`.
- Removing one keeps the images. They go with the second.
- Rejected: `docker save` into k3s's containerd (a second copy, by hand, after
  each build), a registry alone (a push after each build, and a second and third
  copy), and k3s's `--docker` (experimental).

**Existing data moves at the first start.** The images that k3s had are copied,
verified by digest and completeness, and only then is the old store deleted.
After an interruption or with a full disk, it stays and the next start tries
again. Docker's images move within its store. Containers cannot move: while
there are some from before, Docker keeps its own images (`shared` is `false` in
`addon status`). It shares after its next start once they are deleted.

**The registry is optional.** Docker and k3s share the images that Docker
builds, so they need none. It is for tools that push and pull, and for pods with
`imagePullPolicy: Always`. It answers at `localhost:5000` in the workspace, has a
volume of its own, and keeps its images when Docker or k3s is removed. It starts
before both.

**k3s has a choice of versions.** The list comes from k3s's channel server:
stable, latest, the last five minor versions, and those that the cluster can go
to. The app keeps it for a day, and longer when offline. Kubernetes supports
upgrades by one minor version and no downgrades, so the app does only the former
with the same cluster. Anything else needs a fresh cluster, which the user must
confirm, and the download is checked before the old cluster is deleted.

**One workspace can be the default of this Mac** ("Use this workspace for docker
and kubectl"). Off by default, and saved in `mac-default.json`.

- While Docker runs there, a Docker context `go-workspace` exists and is the
  current one. The `docker` command makes it, so the app does not edit
  Docker's files.
- While k3s runs there, `~/.kube/config`, or the one file in `KUBECONFIG`, has a
  cluster, user and context `go-workspace`. The app holds kubectl's lock, keeps
  all other entries and comments (the indentation can change), replaces the file in one step with mode 0600,
  and first copies it to `config.go-workspace-backup`.
- **When they stop, our entries go away and the previous context is back.** So
  a stopped workspace leaves no default that leads nowhere, and the API port,
  which is new at each start, is never out of date. What to put back is saved
  before each change: after a crash, the next start of the app does it. A
  context that the user has chosen in the meantime stays.
- `/var/run/docker.sock` belongs to root and to the Docker product that is
  installed. The app does not change it. Programs that ignore contexts need
  `DOCKER_HOST`, which the window shows to copy.
- An app does not see variables that are set in a terminal's profile. With a
  `DOCKER_HOST`, `DOCKER_CONFIG` or `KUBECONFIG` there, set the default by hand.

### The app stands in front of Docker's socket on the Mac

Docker does not say that a folder is missing: it makes an empty one and mounts that. So the app
listens on the socket of the Mac, looks at each request that creates or starts a container, and
shares the folders it needs before it passes the request on. All else goes through unchanged.
The alternative, to mount the whole home folder at the start as Docker Desktop does, would show
every program in the workspace the user's keys and passwords.

The folders are mounted with gvx's `perms=caller`, made for this in our fork: with the other modes,
an ordinary user of a container cannot write, or files arrive on the Mac with mode 0600.

## Consequences

- `docker image prune -a` keeps the images of Docker's containers, but not those
  of pods. Running pods go on. A new pod pulls again, and one with
  `imagePullPolicy: Never` needs a new build.
- After a rebuild, plain `docker image prune` does not free the old image if k3s
  has seen it: it has an entry `sha256:…` there. `docker rmi` with that name
  does.
- `docker images` shows such an entry for each image, twice.
- Only folders of the Mac that are shared with the workspace can be mounted. The app asks for a
  new one, see above. `docker build` needs none, as the command sends the files.
- Ports of `docker run -p` open on all addresses of the Mac by gvx's
  `--auto-publish`, at most 64 at a time. It does not open NodePort and
  LoadBalancer services (`TestLiveHostDefault` checks this): forward them
  instead.

- Every program on this Mac can use a forwarded port, as with `kubectl`.
- Only TCP can be forwarded. Headless services are not listed, their pods are.
- **Open** is offered for HTTP only: a browser tab refuses the certificates
  that a cluster signs itself.
- gvx publishes every port that opens in the guest, not only
  containers' ports. One that is taken on the Mac is skipped.
- The `kubeconfig.yaml` of a workspace gives full control of the cluster.
  Only the user can read it.
- Traefik and k3s's load balancer are off. Forward a service, or add an ingress
  of your own.
