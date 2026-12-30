package netwatch

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

// Config is everything that the Mac's side of a guest's network needs to know.
type Config struct {
	Policy Policy `json:"policy"`
	// Names have a fixed address, whatever a DNS server says.
	Names []Name `json:"names"`
	// DNS servers to ask instead of the network's own.
	DNS []string `json:"dns"`
	// Phone is the Mac interface that the guest's phone0 leaves through. Empty
	// means that phone0 leads nowhere.
	Phone Phone `json:"phone"`
	// Host is how the computer finds names now. The app keeps it up to date.
	Host HostDNS `json:"host,omitzero"`
}

// Phone names a Mac interface, such as the iPhone's USB tethering. Index is the
// number that the app saw for it, in case the process cannot look names up.
type Phone struct {
	Interface string   `json:"interface"`
	Index     int      `json:"index,omitempty"`
	Subnet    string   `json:"subnet,omitempty"` // that interface's own IPv4 network, which the guest may reach
	DNS       []string `json:"dns,omitempty"`    // that interface's own DNS servers
}

func (p Phone) normalize() (Phone, error) {
	p.Interface = strings.TrimSpace(p.Interface)
	if p.Interface == "" {
		return Phone{}, nil
	}
	if len(p.Interface) > 15 || strings.ContainsAny(p.Interface, " /:%\x00") || p.Index < 0 {
		return p, fmt.Errorf("%q is not the name of an interface", p.Interface)
	}
	servers := []string{}
	for _, s := range p.DNS {
		a, err := netip.ParseAddr(strings.TrimSpace(s))
		if err != nil || a.Zone() != "" || !a.Unmap().Is4() {
			return p, fmt.Errorf("%q is not the IPv4 address of a DNS server", s)
		}
		servers = append(servers, a.Unmap().String())
	}
	p.DNS = servers[:min(len(servers), 3)]
	if p.Subnet != "" {
		n, err := netip.ParsePrefix(strings.TrimSpace(p.Subnet))
		if err != nil || !n.Addr().Is4() || n.Bits() < 16 {
			return p, fmt.Errorf("%q is not a subnet such as 172.20.10.0/28", p.Subnet)
		}
		p.Subnet = n.Masked().String()
	}
	return p, nil
}

// Name is a host name with a fixed address.
type Name struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

// Normalize checks a configuration and brings it into one form.
func (c Config) Normalize() (Config, error) {
	var err error
	if c.Policy, err = c.Policy.Normalize(); err != nil {
		return c, err
	}
	if len(c.Names) > maxRules {
		return c, fmt.Errorf("more than %d fixed names", maxRules)
	}
	names := []Name{}
	for _, n := range c.Names {
		name := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(n.Name)), ".")
		if _, err := netip.ParseAddr(name); err == nil || !validName(name) {
			return c, fmt.Errorf("%q is not a host name", n.Name)
		}
		a, err := netip.ParseAddr(strings.TrimSpace(n.Address))
		if err != nil || a.Zone() != "" {
			return c, fmt.Errorf("%q is not an IP address", n.Address)
		}
		if n = (Name{name, a.Unmap().String()}); !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	servers := []string{}
	for _, s := range c.DNS {
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		a, err := netip.ParseAddr(s)
		if err != nil || a.Zone() != "" {
			return c, fmt.Errorf("%q is not the IP address of a DNS server", s)
		}
		servers = append(servers, a.Unmap().String())
	}
	c.Names, c.DNS = names, servers
	if c.Phone, err = c.Phone.normalize(); err != nil {
		return c, err
	}
	c.Host, err = c.Host.normalize()
	return c, err
}
