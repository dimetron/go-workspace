package addons

import (
	"cmp"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
)

type port struct {
	IP                      string
	PrivatePort, PublicPort int
	Type                    string
}

// showPorts writes ports as `docker ps` does: neighbours with the same address
// are one range, and ports that have another number outside come last.
func showPorts(ports []port) string {
	type span struct {
		ip, kind    string
		first, last int
	}
	var spans []span
	var moved []string
	ports = slices.Clone(ports)
	slices.SortFunc(ports, func(a, b port) int {
		return cmp.Or(cmp.Compare(a.PrivatePort, b.PrivatePort), cmp.Compare(a.IP, b.IP), cmp.Compare(a.PublicPort, b.PublicPort), cmp.Compare(a.Type, b.Type))
	})
	for _, p := range ports {
		if p.IP != "" && p.PublicPort != p.PrivatePort {
			moved = append(moved, fmt.Sprintf("%s->%d/%s", net.JoinHostPort(p.IP, strconv.Itoa(p.PublicPort)), p.PrivatePort, p.Type))
			continue
		}
		i := slices.IndexFunc(spans, func(s span) bool { return s.ip == p.IP && s.kind == p.Type && s.last+1 == p.PrivatePort })
		if i >= 0 {
			spans[i].last++
		} else {
			spans = append(spans, span{p.IP, p.Type, p.PrivatePort, p.PrivatePort})
		}
	}
	var out []string
	for _, s := range spans {
		text := strconv.Itoa(s.first)
		if s.last > s.first {
			text += "-" + strconv.Itoa(s.last)
		}
		if s.ip != "" {
			text = net.JoinHostPort(s.ip, text) + "->" + text
		}
		out = append(out, text+"/"+s.kind)
	}
	return strings.Join(append(out, moved...), ", ")
}
