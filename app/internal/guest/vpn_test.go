package guest

import (
	"net"
	"testing"
)

func TestTunnelAddress(t *testing.T) {
	for _, c := range []struct {
		addrs []string
		want  string
	}{
		{nil, ""},
		{[]string{"fe80::1/64"}, ""}, // a service of macOS
		{[]string{"fe80::1/64", "2001:db8::8/64", "10.0.0.8/32"}, "10.0.0.8"},
		{[]string{"fe80::1/64", "2001:db8::8/64"}, "2001:db8::8"},
	} {
		var addrs []net.Addr
		for _, a := range c.addrs {
			ip, n, err := net.ParseCIDR(a)
			if err != nil {
				t.Fatal(err)
			}
			addrs = append(addrs, &net.IPNet{IP: ip, Mask: n.Mask})
		}
		if got := tunnelAddress(addrs); got != c.want {
			t.Errorf("%v: %q, want %q", c.addrs, got, c.want)
		}
	}
	for name, want := range map[string]bool{"utun12": true, "ppp0": true, "ipsec0": true, "en0": false, "bridge100": false, "utun": false} {
		if tunnelName.MatchString(name) != want {
			t.Errorf("%s: want %v", name, want)
		}
	}
	if _, err := VPN(); err != nil {
		t.Error(err)
	}
}
