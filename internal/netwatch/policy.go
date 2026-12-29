// Package netwatch records which programs of a guest talk to which hosts, and
// decides which of those connections may go ahead.
package netwatch

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

// Rule allows or denies connections of one program, or of all, to one host, or
// to all.
type Rule struct {
	// App is a program as Record names it, or empty for every program.
	App string `json:"app"`
	// Host is a name, which includes the names below it, an address, a subnet,
	// or empty for every host.
	Host  string `json:"host"`
	Allow bool   `json:"allow"`
}

// Policy is what may connect where. The most specific rule decides.
type Policy struct {
	// Deny refuses everything that no rule allows.
	Deny  bool   `json:"deny"`
	Rules []Rule `json:"rules"`
	// Cluster is true once AllowCluster has added its rules, so that they stay
	// away if somebody deletes them.
	Cluster bool `json:"cluster,omitempty"`
}

// clusterHosts are the pods, the services and the names of k3s. Its traffic
// stays in the guest, but some of it also gets to the gateway: while k3s
// starts, services have no addresses of their own yet.
var clusterHosts = []string{"10.42.0.0/16", "10.43.0.0/16", "cluster.local"}

// AllowCluster adds the default rules, once.
func (p *Policy) AllowCluster() {
	if p.Cluster {
		return
	}
	p.Cluster = true
	for _, host := range clusterHosts {
		if !slices.ContainsFunc(p.Rules, func(r Rule) bool { return r.App == "" && r.Host == host }) {
			p.Rules = append(p.Rules, Rule{Host: host, Allow: true})
		}
	}
}

const maxRules = 1000

// Normalize checks a policy and brings its hosts into one form.
func (p Policy) Normalize() (Policy, error) {
	if len(p.Rules) > maxRules {
		return p, fmt.Errorf("more than %d rules", maxRules)
	}
	rules := make([]Rule, 0, len(p.Rules))
	for _, r := range p.Rules {
		r.App = strings.TrimSpace(r.App)
		host, err := normalizeHost(r.Host)
		if err != nil {
			return p, err
		}
		if r.Host = host; r.App == "" && r.Host == "" {
			return p, errors.New("a rule needs a program or a host")
		}
		for i := range rules { // the later of two rules for the same thing counts
			if rules[i].App == r.App && rules[i].Host == r.Host {
				rules = append(rules[:i], rules[i+1:]...)
				break
			}
		}
		rules = append(rules, r)
	}
	p.Rules = rules
	return p, nil
}

func normalizeHost(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return "", nil
	}
	if a, err := netip.ParseAddr(s); err == nil {
		return a.Unmap().String(), nil
	}
	if p, err := netip.ParsePrefix(s); err == nil {
		return p.Masked().String(), nil
	}
	s = strings.TrimSuffix(strings.TrimPrefix(s, "*."), ".")
	if !validName(s) {
		return "", fmt.Errorf("%q is not a host name, an address or a subnet", s)
	}
	return s, nil
}

func validName(s string) bool {
	if s == "" || len(s) > 253 {
		return false
	}
	for label := range strings.SplitSeq(s, ".") {
		if label == "" || len(label) > 63 {
			return false
		}
		for _, c := range []byte(label) {
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' && c != '_' {
				return false
			}
		}
	}
	return true
}

// Allows decides about one connection. name may be empty if it is unknown, and
// addr may be invalid if only the name is known yet.
func (p Policy) Allows(app, name string, addr netip.Addr) bool {
	best, allow := 0, !p.Deny
	for _, r := range p.Rules {
		if r.App != "" && r.App != app {
			continue
		}
		score := 1 // of a rule for every host
		if r.Host != "" {
			n, ok := matches(r.Host, name, addr)
			if !ok {
				continue
			}
			score = 2 * (1 + n)
		}
		// Among rules for the same host, one for the program is more specific.
		score *= 2
		if r.App != "" {
			score++
		}
		if score > best || score == best && !r.Allow {
			best, allow = score, r.Allow
		}
	}
	return allow
}

// matches reports whether a rule's host covers a connection, and how closely:
// a longer name and a smaller subnet are closer.
func matches(host, name string, addr netip.Addr) (int, bool) {
	if p, err := netip.ParsePrefix(host); err == nil {
		return p.Bits(), addr.IsValid() && p.Contains(addr.Unmap())
	}
	if a, err := netip.ParseAddr(host); err == nil {
		return 1000, addr.IsValid() && a == addr.Unmap()
	}
	return len(host) + 200, name == host || strings.HasSuffix(name, "."+host)
}

// someAppMay reports whether at least one program may make a connection. It is
// for the moments when the program is not known yet.
func (p Policy) someAppMay(name string, addr netip.Addr) bool {
	if p.Allows("", name, addr) {
		return true
	}
	for _, r := range p.Rules {
		if r.App != "" && r.Allow && p.Allows(r.App, name, addr) {
			return true
		}
	}
	return false
}

// mayLookUp reports whether a name may be sent to a DNS server. Rules for
// addresses need the answer first, so any of those permits it. The subnets of
// the cluster do not: no name outside of it leads there.
func (p Policy) mayLookUp(name string) bool {
	if p.someAppMay(name, netip.Addr{}) {
		return true
	}
	for _, r := range p.Rules {
		if slices.Contains(clusterHosts, r.Host) {
			continue
		}
		if r.Allow && r.Host != "" && strings.ContainsAny(r.Host, ":/") || r.Allow && isAddress(r.Host) {
			return !p.denies(name)
		}
	}
	return false
}

// denies reports whether a rule names a host or a domain above it.
func (p Policy) denies(name string) bool {
	for _, r := range p.Rules {
		if _, ok := matches(r.Host, name, netip.Addr{}); ok && r.Host != "" && r.App == "" && !r.Allow {
			return true
		}
	}
	return false
}

func isAddress(s string) bool {
	_, err := netip.ParseAddr(s)
	return err == nil
}
