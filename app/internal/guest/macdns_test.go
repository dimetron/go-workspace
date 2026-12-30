package guest

import (
	"reflect"
	"testing"
	"time"

	"go-workspace/internal/netwatch"
)

const wifiDNS = `
resolver #2
  nameserver[0] : 192.0.2.1
  nameserver[1] : fe80::1%en0
  if_index : 15 (en0)
  flags    : Request A records
  order    : 200

resolver #3
  domain   : local
  options  : mdns
  timeout  : 5
  order    : 300
`

const scopedDNS = `
DNS configuration (for scoped queries)

resolver #1
  nameserver[0] : 198.51.100.99
  if_index : 15 (en0)
  flags    : Scoped, Request A records
`

// VPNs set DNS in different ways. None of this is about one product.
func TestParseDNS(t *testing.T) {
	for _, c := range []struct {
		name, out string
		want      netwatch.HostDNS
	}{
		{"no DNS", "No DNS configuration available\n", netwatch.HostDNS{}},
		{"no VPN", "DNS configuration\n" + wifiDNS + scopedDNS, netwatch.HostDNS{Servers: []string{"192.0.2.1:53"}}},
		{"for one domain only", "DNS configuration\n" + wifiDNS + `
resolver #4
  domain   : corp.example.
  nameserver[0] : 198.51.100.1
  nameserver[1] : 2001:db8::53
  flags    : Supplemental, Request A records, Request AAAA records
  order    : 100
` + scopedDNS, netwatch.HostDNS{Servers: []string{"192.0.2.1:53"},
			Domains: []netwatch.DomainDNS{{Domain: "corp.example.", Servers: []string{"198.51.100.1:53", "[2001:db8::53]:53"}}}}},
		{"for all names", `DNS configuration

resolver #1
  search domain[0] : corp.example
  search domain[1] : lab.example
  nameserver[0] : 198.51.100.1
  flags    : Request A records
` + wifiDNS + scopedDNS, netwatch.HostDNS{Servers: []string{"198.51.100.1:53", "192.0.2.1:53"}, Search: []string{"corp.example", "lab.example"}}},
		{"a program on the Mac answers", "DNS configuration\n" + wifiDNS + `
resolver #4
  domain   : corp.example
  nameserver[0] : 127.0.0.1
  port     : 5353
` + scopedDNS, netwatch.HostDNS{Servers: []string{"192.0.2.1:53"},
			Domains: []netwatch.DomainDNS{{Domain: "corp.example", Servers: []string{"127.0.0.1:5353"}}}}},
	} {
		if got := parseDNS(c.out); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\ngot  %+v\nwant %+v", c.name, got, c.want)
		}
	}
}

// Each run of scutil needs a reason, and a minute since the last one.
func TestDNSDue(t *testing.T) {
	const never = -1
	for _, c := range []struct {
		name          string
		asked, change time.Duration // ago
		changed, told bool
		want          bool
	}{
		{"the first time", never, never, false, true, true},
		{"nothing changed", 24 * time.Hour, never, false, true, false},
		{"an old change that was read", 2 * time.Minute, time.Hour, false, true, false},
		{"a change right now", time.Hour, never, true, true, false},
		{"still changing", time.Hour, 2 * time.Second, false, true, false},
		{"quiet again", time.Hour, dnsQuiet, false, true, true},
		{"quiet, but within the minute", 50 * time.Second, 10 * time.Second, false, true, false},
		{"a change that waited for the minute", dnsPause, 50 * time.Second, false, true, true},
		{"no events, within the minute", 50 * time.Second, never, false, false, false},
		{"no events, after a minute", dnsPause, never, false, false, true},
	} {
		m := &MacNet{}
		if c.asked != never {
			m.dnsAt = time.Now().Add(-c.asked)
		}
		if c.change != never {
			m.dnsChange = time.Now().Add(-c.change)
		}
		if got := m.dueAfter(c.changed, c.told); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
