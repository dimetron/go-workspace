package wificli

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"

	"go-workspace/internal/routing"
)

// openTAP creates an Ethernet interface whose other end is the returned file.
func openTAP(name string) (*os.File, error) {
	fd, err := unix.Open("/dev/net/tun", unix.O_RDWR|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", name, err)
	}
	req, err := unix.NewIfreq(name)
	if err == nil {
		req.SetUint16(unix.IFF_TAP | unix.IFF_NO_PI)
		err = unix.IoctlIfreq(fd, unix.TUNSETIFF, req)
	}
	if err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("create %s: %w", name, err)
	}
	return os.NewFile(uintptr(fd), name), nil
}

// setAddress gives the interface the radio's hardware address. It uses
// netlink, because the guest kernel does not have the older ioctl.
func setAddress(name string, mac [6]byte) error {
	req, err := unix.NewIfreq(name)
	if err != nil {
		return err
	}
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_ROUTE)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	inet, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(inet)
	if err := unix.IoctlIfreq(inet, unix.SIOCGIFINDEX, req); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}

	type message struct {
		unix.NlMsghdr
		unix.IfInfomsg
		unix.RtAttr
		mac [6]byte
		_   [2]byte
	}
	m := message{
		NlMsghdr:  unix.NlMsghdr{Len: uint32(unsafe.Sizeof(message{})), Type: unix.RTM_NEWLINK, Flags: unix.NLM_F_REQUEST | unix.NLM_F_ACK, Seq: 1},
		IfInfomsg: unix.IfInfomsg{Index: int32(req.Uint32()), Flags: unix.IFF_UP, Change: unix.IFF_UP},
		RtAttr:    unix.RtAttr{Len: 10, Type: unix.IFLA_ADDRESS},
		mac:       mac,
	}
	b := unsafe.Slice((*byte)(unsafe.Pointer(&m)), unsafe.Sizeof(m))
	if err := unix.Sendto(fd, b, 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return err
	}
	var reply [1024]byte
	n, _, err := unix.Recvfrom(fd, reply[:], 0)
	if err != nil {
		return err
	}
	if n >= 20 {
		if code := int32(le32(reply[16:])); code != 0 {
			return fmt.Errorf("set the address of %s: %w", name, unix.Errno(-code))
		}
	}
	return nil
}

func le32(b []byte) uint32 {
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24
}

// lease is what the DHCP server assigned.
type lease struct {
	Address netip.Prefix
	Gateway string
	DNS     []string
}

// leaseEvent handles a call from udhcpc, which runs this program as its
// script. It passes the lease on through standard output, which is a pipe to
// the program that started udhcpc.
func leaseEvent(args []string, stdout io.Writer) bool {
	if len(args) == 0 || os.Getenv("interface") != linkName {
		return false
	}
	switch args[0] {
	case "bound", "renew":
		json.NewEncoder(stdout).Encode(map[string]string{
			"ip": os.Getenv("ip"), "mask": os.Getenv("mask"), "router": os.Getenv("router"), "dns": os.Getenv("dns"),
		})
	case "deconfig", "leasefail", "nak":
	default:
		return false
	}
	return true
}

// parseLease checks the server's answer: it comes from the network, and parts
// of it end up in commands and in resolv.conf.
func parseLease(line []byte) (lease, error) {
	var raw struct{ IP, Mask, Router, DNS string }
	if err := json.Unmarshal(line, &raw); err != nil {
		return lease{}, err
	}
	p, err := netip.ParsePrefix(raw.IP + "/" + raw.Mask)
	if err != nil || !p.Addr().Is4() {
		return lease{}, fmt.Errorf("the network assigned an unusable address %q/%q", raw.IP, raw.Mask)
	}
	l := lease{Address: p}
	if f := strings.Fields(raw.Router); len(f) > 0 {
		if a, err := netip.ParseAddr(f[0]); err == nil {
			l.Gateway = a.String()
		}
	}
	for _, f := range strings.Fields(raw.DNS) {
		if a, err := netip.ParseAddr(f); err == nil && len(l.DNS) < 3 {
			l.DNS = append(l.DNS, a.String())
		}
	}
	return l, nil
}

// requestLease runs the DHCP client until ctx ends.
func requestLease(ctx context.Context) (<-chan lease, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "udhcpc", "-f", "-i", linkName, "-s", self, "-t", "10", "-T", "2", "-A", "3")
	out, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		return nil, fmt.Errorf("DHCP client: %w", err)
	}
	leases := make(chan lease)
	go func() {
		defer close(leases)
		defer cmd.Wait()
		for s := bufio.NewScanner(out); s.Scan(); {
			if l, err := parseLease(s.Bytes()); err == nil {
				select {
				case leases <- l:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return leases, nil
}

// hostNetwork spreads the guest's traffic over the WiFi link, the phone and the
// Mac's network, and moves everything back at the end. It works without WiFi
// too: then there is no lease, and what would go through WiFi stays with the Mac.
type hostNetwork struct {
	paths     Paths
	moved     bool // the default routes and the resolver are replaced
	wifi      bool // current is a lease
	phoneUp   bool // phone0 has its address
	current   lease
	routes    []string          // the default routes that apply replaced
	resolv    []byte            // the resolver configuration that it replaced
	installed map[string]string // destination to the rest of the route
}

const (
	resolvConf = "/etc/resolv.conf"
	macLink    = "eth0"
	macGateway = "10.0.2.2"
	macSubnet  = "10.0.2.0/24"
)

func ip(args string) (string, error) {
	out, err := exec.Command("ip", strings.Fields(args)...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("ip %s: %s", args, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// apply uses a new address. problem says which routes failed.
func (h *hostNetwork) apply(l lease) (problem string, err error) {
	if h.wifi && h.current.Address == l.Address && h.current.Gateway == l.Gateway {
		return "", nil // a renewal
	}
	if h.wifi {
		ip("addr del " + h.current.Address.String() + " dev " + linkName)
		h.installed = nil // they went with the address
	}
	if _, err := ip("addr add " + l.Address.String() + " dev " + linkName); err != nil {
		return "", err
	}
	h.current, h.wifi = l, true
	return h.route(), nil
}

// takeOver replaces the default routes, which the guest got at the start, with
// those of the plan. It remembers them for restore.
func (h *hostNetwork) takeOver() {
	if h.moved {
		return
	}
	h.moved = true
	h.resolv, _ = os.ReadFile(resolvConf)
	out, _ := ip("route show default")
	for line := range strings.Lines(out) {
		h.routes = append(h.routes, strings.TrimSpace(line))
		ip("route del " + strings.TrimSpace(line))
	}
	if len(h.routes) > 0 { // there is a Mac network to fall back on
		ip("route add " + macSubnet + " dev " + macLink)
	}
}

// startPhone gives phone0 its address, once.
func (h *hostNetwork) startPhone() error {
	if h.phoneUp {
		return nil
	}
	if _, err := ip("addr replace " + routing.PhoneGuest + "/24 dev " + routing.PhoneLink); err != nil {
		return err
	}
	if _, err := ip("link set " + routing.PhoneLink + " up"); err != nil {
		return err
	}
	h.phoneUp = true
	return nil
}

// usesPhone reports whether any route of the plan leads to the phone.
func usesPhone(routes []routing.Route) bool {
	return slices.ContainsFunc(routes, func(r routing.Route) bool { return r.Way == routing.Phone })
}

// wanted returns the routes for the current paths: a destination and the rest.
func (h *hostNetwork) wanted() (map[string]string, error) {
	plan, err := h.paths.Routes()
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, r := range plan {
		if r.Way == routing.WiFi && !h.wifi {
			r.Way = routing.Mac
		}
		var way string
		switch r.Way {
		case routing.WiFi:
			way = "dev " + linkName
			if h.current.Gateway != "" {
				way = "via " + h.current.Gateway + " " + way
			}
		case routing.Phone:
			way = "via " + routing.PhoneGateway + " dev " + routing.PhoneLink
		default:
			if r.Prefix.Bits() == 0 && !h.moved {
				continue // the default route is the Mac's already
			}
			if h.moved && len(h.routes) == 0 {
				continue // the Mac's network is switched off
			}
			way = "via " + macGateway + " dev " + macLink
		}
		if r.Prefix.Bits() == 0 {
			out["default"] = way
		} else {
			out[r.Prefix.String()] = way
		}
	}
	return out, nil
}

// route brings the routes and the resolver in line with the paths.
func (h *hostNetwork) route() (problem string) {
	var problems []string
	plan, err := h.paths.Routes()
	if err != nil {
		return err.Error()
	}
	if usesPhone(plan) {
		if err := h.startPhone(); err != nil {
			problems = append(problems, err.Error())
		}
	}
	// Taking the defaults over is not needed while the Mac's stay the ones to use.
	if h.wifi || slices.ContainsFunc(plan, func(r routing.Route) bool { return r.Prefix.Bits() == 0 && r.Way == routing.Phone }) {
		h.takeOver()
	}
	want, err := h.wanted()
	if err != nil {
		return err.Error()
	}
	if !h.moved {
		delete(want, "default")
	}
	for to, way := range h.installed {
		if want[to] != way {
			ip("route del " + to + " " + way)
			delete(h.installed, to)
		}
	}
	if h.installed == nil {
		h.installed = map[string]string{}
	}
	for to, way := range want {
		if h.installed[to] == way {
			continue
		}
		if _, err := ip("route add " + to + " " + way); err != nil {
			problems = append(problems, err.Error())
			continue
		}
		h.installed[to] = way
	}

	servers := h.paths.DNS
	if len(servers) == 0 {
		servers = h.current.DNS
	}
	resolv := h.resolv
	if strings.Contains(want["default"], routing.PhoneLink) {
		// The Mac asks the phone's servers, or the chosen ones, over the phone.
		resolv = []byte("nameserver " + routing.PhoneGateway + "\n")
	} else if strings.Contains(want["default"], linkName) && len(servers) > 0 {
		var b strings.Builder
		for _, s := range servers {
			if a, err := netip.ParseAddr(s); err == nil {
				fmt.Fprintf(&b, "nameserver %s\n", a)
			}
		}
		resolv = []byte(b.String())
	} // else names are the business of the Mac's network, like all the rest
	if resolv != nil {
		if err := os.WriteFile(resolvConf, resolv, 0o644); err != nil {
			problems = append(problems, err.Error())
		}
	}
	slices.Sort(problems)
	return strings.Join(problems, "; ")
}

func (h *hostNetwork) restore() {
	for to, way := range h.installed {
		ip("route del " + to + " " + way)
	}
	h.installed = nil
	if !h.moved {
		return
	}
	h.moved = false
	if len(h.routes) > 0 {
		for _, r := range h.routes {
			ip("route add " + r)
		}
		ip("route del " + macSubnet + " dev " + macLink) // covered by the default route again
	}
	if h.resolv != nil {
		os.WriteFile(resolvConf, h.resolv, 0o644)
	}
}
