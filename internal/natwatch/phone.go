package natwatch

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"syscall"

	"z.gfire.dev/gvx/pkg/gvx"

	"go-workspace/internal/netwatch"
	"go-workspace/internal/phonelink"
	"go-workspace/internal/routing"
)

// phoneVia names the way out in the reports.
const phoneVia = "phone"

const phoneMTU = 1400

// phone connects the guest's phone0 to one interface of the Mac. Every
// connection that it opens is bound to that interface, and there is no other
// way to open one.
type phone struct {
	watch   *netwatch.Watcher
	turn    atomic.Uint32
	dnsPort uint16                // 53, but for tests
	reach   func(netip.Addr) bool // nil: public addresses, and the phone's own subnet
	aim     func(string) string   // nil: the address that the guest asked for
}

// newPhone creates the link, which is served from now on, and returns the NIC
// for the guest's side of it. Without an interface in the configuration
// nothing goes through it.
func newPhone(watch *netwatch.Watcher, owners *owners) (gvx.LinkNIC, error) {
	guestEnd, macEnd, err := socketPair()
	if err != nil {
		return gvx.LinkNIC{}, err
	}
	p := &phone{watch: watch, dnsPort: 53}
	if _, err := p.serve(macEnd, owners); err != nil {
		guestEnd.Close()
		return gvx.LinkNIC{}, err
	}
	return gvx.LinkNIC{Name: routing.PhoneLink, Conn: guestEnd, MTU: phoneMTU}, nil
}

// serve answers on the Mac's end of the link, with the same rules as the
// guest's other way out.
func (p *phone) serve(conn net.Conn, owners *owners) (*phonelink.Link, error) {
	watch := p.watch
	h := &hooks{watch: watch, owners: owners, via: phoneVia, network: "ip4", udp: map[netip.AddrPort]*udpOwner{}}
	h.resolver = lookupBy(func(ctx context.Context, network, _ string) (net.Conn, error) {
		servers := p.servers()
		if len(servers) == 0 {
			return nil, errors.New("the phone has no DNS server")
		}
		return p.dnsDial(ctx, network, netip.AddrPortFrom(servers[int(p.turn.Add(1)-1)%len(servers)], p.dnsPort).String())
	})
	return phonelink.New(conn, phoneMTU, phonelink.Hooks{
		Dial: p.dial,
		Reach: func(a netip.Addr) bool {
			if p.reach != nil {
				return p.reach(a)
			}
			subnet, _ := netip.ParsePrefix(watch.Phone().Subnet)
			return phonelink.Within(subnet)(a)
		},
		TCP:    h.tcp,
		UDP:    h.datagram,
		Relay:  h.relay,
		LookUp: h.lookUp,
		Exchange: func(ctx context.Context, query []byte) ([]byte, error) {
			return phonelink.Ask(ctx, p.dnsDial, p.servers(), p.dnsPort, query)
		},
	})
}

// servers returns the DNS servers to ask: the ones that the user chose, or the
// phone's own.
func (p *phone) servers() []netip.Addr {
	if chosen := p.watch.Servers(); len(chosen) > 0 {
		return chosen
	}
	var out []netip.Addr
	for _, s := range p.watch.Phone().DNS {
		if a, err := netip.ParseAddr(s); err == nil {
			out = append(out, a)
		}
	}
	return out
}

var (
	errOff  = errors.New("the phone link is switched off")
	errGone = errors.New("the phone's interface is not there")
)

// bound finds the interface that the configuration names, now. A name that is
// not there is final: nothing else takes its place.
func (p *phone) bound() (netwatch.Phone, int, error) {
	c := p.watch.Phone()
	if c.Interface == "" {
		return c, 0, errOff
	}
	ifi, err := net.InterfaceByName(c.Interface)
	switch {
	case err == nil:
		if ifi.Flags&net.FlagUp == 0 {
			return c, 0, fmt.Errorf("%w: %s is down", errGone, c.Interface)
		}
		return c, ifi.Index, nil
	case c.Index > 0 && !strings.Contains(err.Error(), "no such network interface"):
		// The process may be unable to look names up. The app's number is then
		// the best that there is, and the app sends a new one when it changes.
		return c, c.Index, nil
	}
	return c, 0, fmt.Errorf("%w: %s", errGone, c.Interface)
}

// dial opens a connection to an IP address, bound to the phone's interface.
func (p *phone) dial(ctx context.Context, network, address string) (net.Conn, error) {
	c, index, err := p.bound()
	if err != nil {
		return nil, err
	}
	if p.aim != nil {
		address = p.aim(address)
	}
	to, err := netip.ParseAddrPort(address)
	if err != nil || !to.Addr().Is4() { // a name would be looked up by the Mac's own resolver
		return nil, fmt.Errorf("%q is not an IPv4 address and a port", address)
	}
	switch network {
	case "tcp", "tcp4":
		network = "tcp4"
	case "udp", "udp4":
		network = "udp4"
	default:
		return nil, fmt.Errorf("unsupported network %q", network)
	}
	d := net.Dialer{Control: func(_, _ string, raw syscall.RawConn) error { return bindToInterface(raw, index) }}
	conn, err := d.DialContext(ctx, network, to.String())
	if err != nil {
		return nil, err
	}
	// Whatever the system did, the socket must have the phone's address.
	if subnet, err := netip.ParsePrefix(c.Subnet); err == nil {
		if from, err := netip.ParseAddrPort(conn.LocalAddr().String()); err != nil || !subnet.Contains(from.Addr()) {
			conn.Close()
			return nil, fmt.Errorf("the connection did not leave through %s", c.Interface)
		}
	}
	return conn, nil
}

// dnsDial is dial for the Mac's own questions, which are listed as traffic.
func (p *phone) dnsDial(ctx context.Context, network, address string) (net.Conn, error) {
	conn, err := p.dial(ctx, network, address)
	if err != nil {
		return nil, err
	}
	var local string
	if a, err := netip.ParseAddrPort(conn.LocalAddr().String()); err == nil {
		local = a.Addr().String()
	}
	protocol := "udp"
	if strings.HasPrefix(network, "tcp") {
		protocol = "tcp"
	}
	to, _ := netip.ParseAddrPort(address)
	p.watch.Seen(phoneVia, local, protocol, to, 0, 0)
	return conn, nil
}
