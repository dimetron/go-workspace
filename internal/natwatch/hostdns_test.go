package natwatch

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"go-workspace/internal/netwatch"
)

// dnsServer knows some names, and answers "no such name" for all others.
func dnsServer(t *testing.T, names map[string]string) (address string, asked *atomic.Int32) {
	t.Helper()
	s, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	asked = new(atomic.Int32)
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := s.ReadFrom(buf)
			if err != nil {
				return
			}
			var q dnsmessage.Message
			if q.Unpack(buf[:n]) != nil {
				continue
			}
			asked.Add(1)
			m := dnsmessage.Message{Header: dnsmessage.Header{ID: q.ID, Response: true, RecursionAvailable: true}, Questions: q.Questions}
			name := q.Questions[0].Name
			if a, ok := names[name.String()]; !ok {
				m.RCode = dnsmessage.RCodeNameError
			} else if q.Questions[0].Type == dnsmessage.TypeA {
				m.Answers = []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: name, Class: dnsmessage.ClassINET, TTL: 1},
					Body: &dnsmessage.AResource{A: netip.MustParseAddr(a).As4()}}}
			}
			b, _ := m.Pack()
			s.WriteTo(b, from)
		}
	}()
	return s.LocalAddr().String(), asked
}

// A VPN connects while the guest runs, and ends again.
func TestHostDNSChanges(t *testing.T) {
	router, _ := dnsServer(t, map[string]string{"example.org.": "192.0.2.1"})
	company, asked := dnsServer(t, map[string]string{"wiki.corp.example.": "10.1.2.3"})
	silent, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()

	watch := netwatch.New()
	h := &hooks{watch: watch, resolver: &macResolver{watch, []string{router}}, network: "ip"}
	expect := func(when, name, want string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		addrs, err := h.lookUp(ctx, name)
		if want == "" && err == nil || want != "" && !slices.Equal(addrs, []netip.Addr{netip.MustParseAddr(want)}) {
			t.Errorf("%s: %s is %v, %v; want %q", when, name, addrs, err, want)
		}
	}
	configure := func(c netwatch.Config) {
		t.Helper()
		c, err := c.Normalize()
		if err != nil {
			t.Fatal(err)
		}
		watch.Configure(c)
	}

	expect("before", "example.org", "192.0.2.1")
	expect("before", "wiki.corp.example", "")

	vpn := netwatch.HostDNS{Servers: []string{router}, Search: []string{"corp.example"},
		Domains: []netwatch.DomainDNS{{Domain: "corp.example", Servers: []string{silent.LocalAddr().String(), company}}}}
	configure(netwatch.Config{Host: vpn})
	expect("with the VPN", "wiki.corp.example", "10.1.2.3") // from the second server, as the first is silent
	expect("with the VPN", "wiki", "10.1.2.3")
	was := asked.Load()
	expect("with the VPN", "example.org", "192.0.2.1")
	if asked.Load() != was {
		t.Error("the company was asked for a name that is not its own")
	}

	configure(netwatch.Config{Host: vpn, Names: []netwatch.Name{{Name: "wiki", Address: "192.0.2.9"}}})
	expect("pinned by the user", "wiki", "192.0.2.9")

	// A short name is the full name for the rules.
	configure(netwatch.Config{Host: vpn, Policy: netwatch.Policy{Rules: []netwatch.Rule{{Host: "wiki.corp.example"}}}})
	if addrs, err := h.lookUp(t.Context(), "wiki"); err != nil || len(addrs) != 1 || addrs[0] == netip.MustParseAddr("10.1.2.3") {
		t.Error("a denied name was looked up by its short form:", addrs, err)
	}

	configure(netwatch.Config{Host: netwatch.HostDNS{Servers: []string{router}}})
	expect("after", "wiki.corp.example", "")
	expect("after", "example.org", "192.0.2.1")
}
