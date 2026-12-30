package guest

import (
	"net"
	"net/netip"
	"regexp"
	"runtime"
	"slices"
)

// VPNState says whether a VPN of this Mac is connected, whoever makes it.
type VPNState struct {
	Known   bool     `json:"known"` // this system can tell
	Tunnels []Tunnel `json:"tunnels"`
}

type Tunnel struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

var tunnelName = regexp.MustCompile(`^(utun|ppp|ipsec|tun|tap)[0-9]+$`)

// VPN looks at the interfaces, which starts no program.
func VPN() (VPNState, error) {
	st := VPNState{Known: runtime.GOOS == "darwin", Tunnels: []Tunnel{}}
	if !st.Known {
		return st, nil
	}
	all, err := net.Interfaces()
	if err != nil {
		return st, err
	}
	for _, i := range all {
		if !tunnelName.MatchString(i.Name) || i.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, _ := i.Addrs()
		if a := tunnelAddress(addrs); a != "" {
			st.Tunnels = append(st.Tunnels, Tunnel{i.Name, a})
		}
	}
	return st, nil
}

// tunnelAddress returns the address that a VPN gave a tunnel, IPv4 if it has one.
// macOS keeps tunnels for its own services, which have link-local addresses only.
func tunnelAddress(addrs []net.Addr) string {
	var found []netip.Addr
	for _, a := range addrs {
		if p, err := netip.ParsePrefix(a.String()); err == nil && p.Addr().IsGlobalUnicast() {
			found = append(found, p.Addr())
		}
	}
	if len(found) == 0 {
		return ""
	}
	return slices.MinFunc(found, func(a, b netip.Addr) int { return a.BitLen() - b.BitLen() }).String()
}
