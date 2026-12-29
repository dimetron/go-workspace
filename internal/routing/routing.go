// Package routing decides which of a guest's three ways out carries which
// addresses: the Mac's network, the WiFi adapter, or the iPhone that is plugged
// into the Mac.
package routing

import (
	"cmp"
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

// Way is one way out of the guest.
type Way string

const (
	Mac   Way = "mac"
	WiFi  Way = "wifi"
	Phone Way = "phone"
)

// The link to the phone: the guest has phone0 with PhoneGuest, and the Mac's
// side of the cable answers as PhoneGateway.
const (
	PhoneLink    = "phone0"
	PhoneGuest   = "10.0.3.15"
	PhoneGateway = "10.0.3.2"
	PhoneSubnet  = "10.0.3.0/24"
)

// other is where an exclusion goes: out of the Mac's list to WiFi, and out of
// any other list to the Mac.
func (w Way) other() Way {
	if w == Mac {
		return WiFi
	}
	return Mac
}

// Plan is the user's choice. The lists are text, as Parse reads it.
type Plan struct {
	// Rest carries everything that the lists do not mention, while WiFi is
	// connected or Phone is chosen. Empty means WiFi.
	Rest  Way    `json:"rest"`
	Mac   string `json:"mac"`
	WiFi  string `json:"wifi"`
	Phone string `json:"phone"`
}

// Route sends a subnet one way.
type Route struct {
	Prefix netip.Prefix `json:"prefix"`
	Way    Way          `json:"way"`
}

// List is what Parse found: subnets that go one way, except some.
type List struct{ Include, Exclude []netip.Prefix }

// Parse reads addresses and subnets, separated by spaces, commas or line ends.
// One with -x in front is excluded. It also accepts a whole sshuttle command,
// of which it ignores the other options, and comments after a #.
func Parse(text string) (List, error) {
	var l List
	exclude, skip := false, false
	for line := range strings.Lines(text) {
		line, _, _ = strings.Cut(line, "#")
		for _, f := range strings.FieldsFunc(line, func(r rune) bool { return strings.ContainsRune(" \t\r\n,;\\", r) }) {
			switch {
			case skip:
				skip = false
				continue
			case f == "sshuttle" || f == "sudo":
				continue
			case f == "-x" || f == "--exclude":
				exclude = true
				continue
			case slices.Contains([]string{"-l", "--listen", "-r", "--remote", "-e", "--ssh-cmd", "--method", "--dns-ip", "--to-ns", "--ns-hosts", "--python"}, f):
				skip = true
				continue
			case strings.HasPrefix(f, "-x"):
				exclude, f = true, f[2:]
			case strings.HasPrefix(f, "-"):
				continue
			}
			p, err := parsePrefix(f)
			if err != nil {
				return List{}, err
			}
			if list := &l.Include; !exclude && !slices.Contains(*list, p) {
				*list = append(*list, p)
			} else if list := &l.Exclude; exclude && !slices.Contains(*list, p) {
				*list = append(*list, p)
			}
			exclude = false
		}
	}
	if exclude {
		return List{}, fmt.Errorf("an address is missing after -x")
	}
	return l, nil
}

func parsePrefix(s string) (netip.Prefix, error) {
	p, err := netip.ParsePrefix(s)
	if a, addrErr := netip.ParseAddr(s); addrErr == nil {
		p, err = netip.PrefixFrom(a, a.BitLen()), nil
	}
	if err != nil || !p.Addr().Is4() {
		return p, fmt.Errorf("%q is not an IPv4 address or a subnet such as 192.168.1.0/24", s)
	}
	return p.Masked(), nil
}

// own reports whether a subnet belongs to the guest itself or to the link to
// the Mac, so that no route may change it.
func own(p netip.Prefix) bool {
	for _, s := range []string{"127.0.0.0/8", "224.0.0.0/4", "10.0.2.0/24", PhoneSubnet} {
		if o := netip.MustParsePrefix(s); o.Bits() <= p.Bits() && o.Overlaps(p) {
			return true
		}
	}
	return false
}

// Routes turns a plan into routes. The most specific one applies, and one for
// everything is always among them.
func (p Plan) Routes() ([]Route, error) {
	rest := cmp.Or(p.Rest, WiFi)
	if rest != Mac && rest != WiFi && rest != Phone {
		return nil, fmt.Errorf("unknown way %q", rest)
	}
	routes := map[netip.Prefix]Way{}
	var excluded []Route
	for _, side := range []struct {
		way  Way
		text string
	}{{Mac, p.Mac}, {WiFi, p.WiFi}, {Phone, p.Phone}} {
		l, err := Parse(side.text)
		if err != nil {
			return nil, err
		}
		for _, i := range l.Include {
			if slices.Contains(l.Exclude, i) {
				continue
			}
			if i.Bits() == 0 {
				rest = side.way
				continue
			}
			if way, taken := routes[i]; taken && way != side.way {
				return nil, fmt.Errorf("%s is in both lists", i)
			}
			routes[i] = side.way
		}
		for _, x := range l.Exclude {
			excluded = append(excluded, Route{x, side.way.other()})
		}
	}
	// An exclusion only matters where its own list would apply.
	for _, x := range excluded {
		if _, taken := routes[x.Prefix]; taken || x.Prefix.Bits() == 0 {
			continue
		}
		way, bits := rest, -1
		for p, w := range routes {
			if p.Bits() < x.Prefix.Bits() && p.Bits() > bits && p.Overlaps(x.Prefix) {
				way, bits = w, p.Bits()
			}
		}
		if way != x.Way {
			routes[x.Prefix] = x.Way
		}
	}
	out := []Route{{netip.PrefixFrom(netip.IPv4Unspecified(), 0), rest}}
	for p, w := range routes {
		if own(p) {
			continue
		}
		out = append(out, Route{p, w})
	}
	slices.SortFunc(out, func(a, b Route) int {
		return cmp.Or(a.Prefix.Addr().Compare(b.Prefix.Addr()), cmp.Compare(a.Prefix.Bits(), b.Prefix.Bits()))
	})
	return out, nil
}
