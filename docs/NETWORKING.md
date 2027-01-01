# Networking

The guest has two ways out:

- **`eth0`** reaches the outside through the Mac's connection, whatever that is.
- **`phone0`** leaves through an iPhone on the Mac's USB port. It is off by default, see
  [Through the iPhone](#through-the-iphone).

```
 guest program
     │ socket
 gVisor network stack ── lo 127.0.0.1, eth0 10.0.2.15
     │ packets, in memory
 gvx NAT ── 10.0.2.2 the Mac, 10.0.2.3 DNS
     │ ordinary macOS sockets
 macOS routing table ── Wi-Fi, Ethernet, VPN
     │
 LAN and internet
```

## Inside the guest

| Address | What it is |
|---|---|
| `10.0.2.15/24` | the guest, on `eth0` (MTU 1500) |
| `10.0.2.2` | the gateway. Connections to it arrive at `127.0.0.1` on the Mac. Also named `host.docker.internal` |
| `10.0.2.3` | DNS. The Mac's DNS servers answer, see [below](#when-a-vpn-connects) |
| `127.0.0.1` | the guest's own loopback, not the Mac's |

Every guest has the same addresses, and guests cannot see each other. The
network stack is gVisor's, written in Go, and no interface is created on macOS.

Containers inside the guest get the usual second layer: `dockerd` creates a
bridge and its own NAT behind `eth0`, and k3s creates pod networks. Workspaces
have nftables, with a few features missing. In a guest that you start with
`go-workspace run`, give `--nftables`, or use the legacy iptables commands, as our
own image does.

## Going out

gvx ends each guest connection itself and opens a normal macOS socket to the
same destination. That has some effects:

- The LAN and the internet see the Mac, not the guest.
- The Mac's routes decide the path, so VPN routes on the Mac apply.
- A guest's connection is accepted only once the Mac's has succeeded, so
  refused ports and timeouts look right in the guest.
- TCP, UDP and DNS work. `ping` gets no reply, so do not use it to
  judge whether the network is up.

## When a VPN connects

The status bar says **VPN on** or **VPN off** for this Mac, or how many are on, and its tooltip names the tunnels. It
counts tunnel interfaces with an address of their own, so an overlay network such as a mesh VPN
is also one, and a VPN that makes no such interface is not seen.

A VPN on the Mac can connect and end while a workspace runs. No restart is needed:

- **Routes** apply to new connections, as those are ordinary connections of the Mac.
- **DNS servers** come from macOS, as `scutil --dns` shows them. A name goes to the servers
  of the longest domain that it is in, such as `corp.example`, if a VPN has servers for that domain only, and every
  other name to the general servers. If one is silent for 2 seconds, the next one is asked.
- **Short names** are also tried with the search domains that the VPN brought.

macOS posts an event when its DNS configuration changes (`notify(3)`). The app checks for it
every 2 seconds, which reads a word of memory. It runs `scutil` only after an event, once nothing has changed
for 5 seconds, and at most once a minute. So a second change within a minute, such as a VPN
that connects right after another one ended, can take that long to arrive.

Limits:

- DNS servers that you chose for the workspace are asked for all names, also those of a VPN.
- Records other than addresses, such as SRV and MX, still come from the servers that the Mac
  had when the workspace started. So do all names in a guest of `go-workspace run`.
- A network inside the guest hides the same addresses behind a VPN. k3s uses `10.42.0.0/16`
  and `10.43.0.0/16`.

## Choosing which local subnets work

By default a guest can reach **every** private subnet that the Mac can, and
services on the Mac that listen only on loopback. To name the ones it may use:

```sh
go-workspace shell --local-subnet 192.168.1.0/24
go-workspace run --local-subnet 192.168.1.0/24,10.20.0.0/16 alpine sh
go-workspace run --local-subnet 192.168.1.10 alpine sh     # one address
```

| Destination | default | with `--local-subnet` |
|---|---|---|
| internet | open | open |
| named subnets | open | open |
| other private subnets (`10/8`, `172.16/12`, `192.168/16`, `fc00::/7`) | open | closed |
| the Mac, through `10.0.2.2` | open | closed |
| link-local and multicast | open | closed |

Notes:

- The Mac's routing table still picks the interface. The flag decides what is
  allowed, not which way it goes.
- Write the network address: `192.168.1.0/24`, not `192.168.1.5/24`.
- Subnets must be private and must not contain the guest's `10.0.2.0/24`, so
  `10.0.0.0/8` is refused. A LAN that itself uses `10.0.2.0/24` is not
  reachable from the guest.
- Tailscale addresses (`100.64.0.0/10`) do not count as private here and stay
  open. Subnets that Tailscale routes to, such as another `192.168.x.0/24`, do.
- To close everything local, use `--net=nat,isolate-lan`. To close everything,
  use `--net=none`, which leaves only loopback.

## Coming in

Nothing on the Mac or the LAN can connect to a guest unless a port is
published when it starts:

```sh
go-workspace run -p 127.0.0.1:8080:80 nginx:alpine    # this Mac only
go-workspace run -p 8080:80 nginx:alpine              # check the address it prints
go-workspace run --auto-publish docker:dind dockerd   # publish ports as they open
```

Ports cannot be added with `-p` later, because gvx gives up the right to open
them before the guest starts. `--auto-publish` uses `127.0.0.1`, or the address in `--auto-publish-addr`; the app sets `0.0.0.0`.

## Modes

| `--net` | Outside access | Used by |
|---|---|---|
| `nat` | through the Mac, as above | default, `go-workspace shell` |
| `none` | none | Access set to "Nothing" |
| `wg` | only through a WireGuard tunnel | gvx feature, not tested here |

## Which way addresses go

The app's **Network** screen has a list for the Mac and one for the iPhone. Each takes one address or
subnet per line, `-x` to leave one out, comments after `#`, or a whole `sshuttle` command, of
which it uses the subnets. The more exact entry wins. Everything else goes through the Mac, or
through the iPhone if you say so. Changes apply at once. The screen also shows each interface with
its addresses and counters, the routes, fixed names with their addresses, and which way a name goes.

Containers and pods follow the same routes, because their traffic leaves through the guest's.

## Browser tabs

```
browser tab → 127.0.0.1:random port, password → Unix socket → SOCKS5 in the guest → the guest's routes
```

The Mac's own network is not involved, also not for DNS. The proxy in the guest starts with the first
browser tab or forwarded port. `localhost`, and any name under it such as `shop.localhost`, is the
workspace, except for the port of a forward, which leads to the cluster as it does on the Mac.

Tabs that programs open with the command `browser` go the same way. In Traffic and the rules they are "Browser tabs" too, not
the program that asked ([why it matters](app/ADR.md)).

## Other programs through a workspace

Programs of this computer can use the network of a workspace, here or on another computer, with
the rules of that workspace. The window has this under Network, Proxy.

```sh
go-workspace proxy main                   # SOCKS 5 and HTTP on one port of 127.0.0.1
go-workspace proxy main --off
ssh -o ProxyCommand='go-workspace proxy work:main %h %p' host   # the workspace as a jump host
```

`work:main` is the workspace `main` of the computer `work`. The port stays the same and opens again
with the app. While it is open, any program of this computer can use it. The proxy for ssh needs no
port. The keys stay with the ssh here: the workspace sees only what ssh has encrypted.

## Through the iPhone

A second interface, `phone0`, leaves through the iPhone's USB tethering. It is
off by default and saved per workspace: switch it on under Network, Interfaces,
iPhone. This uses the mobile data of the phone, which may cost money.

```
 guest program
     │
 gVisor network stack ── phone0 10.0.3.15, gateway and DNS 10.0.3.2
     │ packets, in memory (gvx ExtraLinks)
 phonelink ── same rules as eth0: program, host, traffic list, pinned names
     │ sockets bound to the Mac's interface (IP_BOUND_IF)
 the iPhone's interface, such as en10 ── mobile network
```

| Address | What it is |
|---|---|
| `10.0.3.15/24` | the guest, on `phone0` (MTU 1400) |
| `10.0.3.2` | the Mac's end. It answers DNS only, and asks the phone's servers |

`eth0` keeps `10.0.2.15`, so k3s does not notice. Name
the addresses that should go through the phone in "Always through the iPhone",
in the same notation as the other lists, or pick the iPhone for everything that
is not listed. A change applies at once.

Rules to know:

- **Nothing falls back.** If the interface is not there, connections through
  `phone0` fail. They never leave through Wi-Fi or Ethernet, and names are not
  answered by the Mac's own DNS either.
- **The rules still apply.** A deny rule for a program or host stops the
  connection before it is made. The traffic list shows these with "phone" after
  the port.
- **Only public IPv4 addresses**, and the phone's own subnet (172.20.10.0/28)
  when Access allows the local network. No ping.
- **Another interface** can be chosen instead of the iPhone's, for example a
  second Ethernet adapter.
- The first connection can take 7 to 18 seconds while the phone starts its modem.
