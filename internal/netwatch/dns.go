package netwatch

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

// HostDNS is how the computer finds names at this moment. A VPN changes it: it
// brings servers of its own, often for the names of one company only.
type HostDNS struct {
	// Servers are asked for every name without servers of its own, in this order,
	// each as an address and a port.
	Servers []string `json:"servers,omitempty"`
	// Domains have servers of their own.
	Domains []DomainDNS `json:"domains,omitempty"`
	// Search has the domains to try for a name without a dot.
	Search []string `json:"search,omitempty"`
}

type DomainDNS struct {
	Domain  string   `json:"domain"`
	Servers []string `json:"servers"`
}

const maxDomains = 200

func (d HostDNS) normalize() (HostDNS, error) {
	servers := func(list []string) ([]string, error) {
		var out []string
		for _, s := range list {
			a, err := netip.ParseAddrPort(s)
			if err != nil || a.Port() == 0 {
				return nil, fmt.Errorf("%q is not the address and port of a DNS server", s)
			}
			if s = a.String(); !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
		return out, nil
	}
	if len(d.Domains) > maxDomains || len(d.Search) > maxDomains {
		return d, fmt.Errorf("more than %d domains with DNS servers", maxDomains)
	}
	out, err := HostDNS{}, error(nil)
	if out.Servers, err = servers(d.Servers); err != nil {
		return d, err
	}
	for _, one := range d.Domains {
		one.Domain = tidyName(one.Domain)
		if one.Servers, err = servers(one.Servers); err != nil {
			return d, err
		}
		if one.Domain != "" && len(one.Servers) > 0 {
			out.Domains = append(out.Domains, one)
		}
	}
	for _, s := range d.Search {
		if s = tidyName(s); s != "" && !slices.Contains(out.Search, s) {
			out.Search = append(out.Search, s)
		}
	}
	return out, nil
}

func tidyName(s string) string { return strings.ToLower(strings.Trim(strings.TrimSpace(s), ".")) }

// For returns the servers to ask for a name: those of the longest domain that it
// is in, or else the ones for all names.
func (d HostDNS) For(name string) []string {
	name = tidyName(name)
	best, servers := "", d.Servers
	for _, one := range d.Domains {
		switch {
		case name != one.Domain && !strings.HasSuffix(name, "."+one.Domain):
		case len(one.Domain) > len(best):
			best, servers = one.Domain, one.Servers
		case one.Domain == best: // two entries for one domain, as from two VPNs
			servers = slices.Concat(servers, one.Servers)
		}
	}
	return servers
}
