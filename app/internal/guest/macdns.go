package guest

import (
	"context"
	"net/netip"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"go-workspace/internal/netwatch"
)

// A VPN can connect while a workspace runs. Its routes apply at once, as the
// connections of a workspace are ordinary ones of the Mac. Its DNS servers do not:
// the helper reads /etc/resolv.conf only when it starts, and may not later. That
// file also lacks which server is for which domain. So the app asks macOS.

var dnsField = regexp.MustCompile(`^\s+([a-z ]+?)\s*(?:\[\d+\])?\s*: (.*)$`)

// parseDNS reads the output of scutil --dns. The first part has the resolvers for
// everyone; the second has those for programs that chose an interface.
func parseDNS(out string) netwatch.HostDNS {
	out, _, _ = strings.Cut(out, "DNS configuration (for scoped queries)")
	var d netwatch.HostDNS
	for _, block := range strings.Split(out, "\nresolver #")[1:] {
		var domain, port string
		var addrs, search []string
		multicast := false
		for line := range strings.Lines(block) {
			f := dnsField.FindStringSubmatch(strings.TrimRight(line, "\n"))
			if f == nil {
				continue
			}
			switch value := strings.TrimSpace(f[2]); f[1] {
			case "domain":
				domain = value
			case "search domain":
				search = append(search, value)
			case "nameserver":
				addrs = append(addrs, value)
			case "port":
				port = value
			case "options":
				multicast = strings.Contains(value, "mdns")
			}
		}
		if port == "" {
			port = "53"
		}
		var servers []string
		for _, a := range addrs {
			ip, err := netip.ParseAddr(a)
			if err != nil || ip.Zone() != "" { // the helper cannot look an interface up
				continue
			}
			if s, err := netip.ParseAddrPort(joinPort(ip, port)); err == nil {
				servers = append(servers, s.String())
			}
		}
		switch {
		case multicast || len(servers) == 0:
		case domain != "":
			d.Domains = append(d.Domains, netwatch.DomainDNS{Domain: domain, Servers: servers})
		default:
			// The first one is what macOS asks; the others help if it is silent.
			for _, s := range servers {
				if !slices.Contains(d.Servers, s) {
					d.Servers = append(d.Servers, s)
				}
			}
			if d.Search == nil {
				d.Search = search
			}
		}
	}
	return d
}

func joinPort(a netip.Addr, port string) string {
	if a.Is6() {
		return "[" + a.String() + "]:" + port
	}
	return a.String() + ":" + port
}

// Starting a program again and again is wasteful, so scutil runs once, and then only
// when macOS says that something changed.
const (
	// dnsPause is the least time between two runs. Where macOS does not tell of
	// changes, it is also the most.
	dnsPause = time.Minute
	// dnsQuiet is how long nothing may change before a run: a VPN takes several
	// steps to connect, and what is read between them would stay for dnsPause.
	dnsQuiet = 5 * time.Second
)

// dnsDue reports whether it is time to ask again. m.mu is held.
func (m *MacNet) dnsDue() bool {
	return m.dueAfter(dnsChanged())
}

func (m *MacNet) dueAfter(changed, told bool) bool {
	if changed {
		m.dnsChange = time.Now()
	}
	if m.dnsAt.IsZero() {
		return true
	}
	waiting := m.dnsChange.After(m.dnsAt) && time.Since(m.dnsChange) >= dnsQuiet
	return time.Since(m.dnsAt) >= dnsPause && (waiting || !told)
}

// DNS says how the Mac finds names now. Elsewhere it is empty, and the helper uses
// the servers that it found when it started.
func (m *MacNet) DNS(ctx context.Context) netwatch.HostDNS {
	if runtime.GOOS != "darwin" {
		return netwatch.HostDNS{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.dnsDue() {
		return m.dns
	}
	m.dnsAt = time.Now() // before the run, so that a change during it counts
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "/usr/sbin/scutil", "--dns").Output(); err == nil {
		// Between two networks there is no server at all. The last ones stay, as
		// they are no worse than those of the start.
		if d := parseDNS(string(out)); len(d.Servers) > 0 {
			m.dns = d
		}
	}
	return m.dns
}
