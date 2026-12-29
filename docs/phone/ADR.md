# ADR: Phone link

Status: accepted, 2026-12-28

## Context

A workspace should be able to reach the internet through the iPhone's USB
tethering, while `eth0` keeps using the Mac's normal network and `wlan0` the
USB WiFi adapter. The default route of the Mac is its WiFi, so a program that
opens a socket does not choose the interface by itself. Mobile data costs
money, so nothing may reach the phone by accident, and nothing meant for the
phone may leave through another network.

## Decisions

**A third interface, `phone0`, with an address of its own.** The guest sees
`10.0.3.15/24`, the Mac's end is `10.0.3.2`, which is also its DNS. `eth0` is not
touched: it keeps `10.0.2.15`, and k3s does not notice. The interface exists
while the switch is on, also when WiFi is not connected.

**gvx `ExtraLinks`, not a TUN device and a program in the guest.** gvx can
attach more packet links next to the NAT. It takes one stream connection that
carries a 4-byte length and an IP packet each way. The app makes a socket pair,
hands one end to gvx before the sandbox is locked, and serves the other. Nothing
runs in the guest for the data path.

**The Mac side is a small netstack (`internal/phonelink`).** It takes every
packet of `phone0`, accepts every TCP connection and UDP flow with a forwarder,
and asks the same hooks as the NAT path (`internal/natwatch`): the rule for the
program and host, the traffic list, pinned names and limits. A denied
connection is refused before anything is dialled. The Mac's connection is made
first and the guest's is completed after, so a failed dial is a refusal.

**The dial is bound to the interface and never falls back.** The socket gets
`IP_BOUND_IF` of the chosen interface (`internal/natwatch/bind_darwin.go`). If
the interface is not there, the dial fails: a missing name is not replaced by
the Mac's default route, and a stale number is not used for a name that has
gone. As a second check, the address must be an IP and the local address of the
socket must lie in the interface's subnet. This is tested with an interface
that does not exist (`en98`): the guest's connection fails and the Mac opens no
socket (`TestPhoneLink`, `TestLivePhone`).

**Names go through the phone too.** Questions for A and AAAA to `10.0.3.2:53`
(UDP and TCP) go to the same name rules as on `eth0`, and are asked of the
phone's own DNS servers (or the servers chosen under Names) through the bound
dialer. Only IPv4 addresses are answered; AAAA gets an empty answer. Other
types are forwarded raw, as on the existing path.

**Only public addresses, and the phone's own subnet.** The Mac refuses private,
loopback, link-local, multicast and carrier-grade (100.64/10) addresses, and
the gateway except for DNS. The phone's subnet (172.20.10.0/28 for an iPhone)
is allowed only while Access lets this workspace reach the local network.

**Routing has a third list.** `internal/routing.Plan` gets `phone`, an address
list like `mac` and `wifi`, and `rest` may name it. It is applied live by
`wifi phone` (a guest command that reads plan lines on stdin) when WiFi is not
connected, and by `wifi connect` while it runs. `phone0` is also in the
list of own subnets, so a list cannot take `10.0.3.0/24` away.

**The app decides what is plugged in.** Every 2 seconds it looks at the Mac's
`en*` interfaces that are up and have an IPv4 address, finds the iPhone by the
port name "iPhone USB" from `networksetup`, and sends the guest its name, index,
subnet and DNS. The locked process may not be able to look names up, so the app
also passes the index. The switch is saved per workspace (`net.iphone`) and is
off by default. Another interface of the Mac can be chosen instead, which costs
nothing extra.

## Consequences

- The first connection over the phone can take 7 to 18 seconds, as the phone
  wakes its modem. Timeouts are long, and a first failed fetch is not a fault.
- When `wifi connect` starts or ends there is a short gap while the routes are
  handed over; connections made in it fail instead of taking another way.
- IPv4 only. ICMP does not go through the phone (no ping), as on `eth0`.
- A Mac whose security software drops port 53 of programs that Apple did not
  sign cannot ask the phone's DNS. The question is still seen leaving through
  the interface, and no other path answers it.
- The phone's data plan is the user's cost. The Network screen says so next to
  the switch.

## Together with WiFi

`TestHardwareWiFiAndPhone` runs one workspace with the USB WiFi adapter, the iPhone and the Mac
at the same time. On 2026-12-28 all three answered at once, and WiFi and the iPhone left from
different public addresses. The iPhone goes on when WiFi is disconnected. Each destination uses
one way: there is no bonding, and no switch to the iPhone when WiFi fails.

The status bar shows an iPhone icon while an iPhone shares its connection, on every screen.
