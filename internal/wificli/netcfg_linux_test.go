package wificli

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"testing"

	"go-workspace/internal/routing"
)

func TestParseLease(t *testing.T) {
	l, err := parseLease([]byte(`{"ip":"192.168.1.7","mask":"24","router":"192.168.1.1 192.168.1.2","dns":"9.9.9.9 evil;reboot 1.1.1.1"}`))
	if err != nil || l.Address.String() != "192.168.1.7/24" || l.Gateway != "192.168.1.1" || strings.Join(l.DNS, ",") != "9.9.9.9,1.1.1.1" {
		t.Errorf("%+v %v", l, err)
	}
	for _, bad := range []string{`{}`, `{"ip":"1.2.3.4","mask":"99"}`, `{"ip":"fe80::1","mask":"64"}`, `{"ip":"1.2.3.4 dev lo","mask":"24"}`, `x`} {
		if l, err := parseLease([]byte(bad)); err == nil {
			t.Errorf("%s: accepted as %+v", bad, l)
		}
	}
	if l, _ := parseLease([]byte(`{"ip":"10.0.0.2","mask":"8","router":"$(reboot)"}`)); l.Gateway != "" {
		t.Errorf("gateway %q", l.Gateway)
	}
}

// TestRoutes moves the real routes of a guest, between two of its links.
func TestRoutes(t *testing.T) {
	if _, err := ip("link show " + linkName); err != nil {
		tap, err := openTAP(linkName)
		if err != nil {
			t.Skip("needs a guest: ", err)
		}
		defer tap.Close()
		if err := setAddress(linkName, [6]byte{2, 0, 0, 0, 0, 9}); err != nil {
			t.Fatal(err)
		}
	}
	before, _ := ip("route show")
	h := &hostNetwork{paths: Paths{Plan: routing.Plan{Mac: "10.9.0.0/16", WiFi: "10.9.8.0/24 -x 10.9.8.7"}}}
	defer h.restore()
	l := lease{Address: netip.MustParsePrefix("192.0.2.10/24"), Gateway: "192.0.2.1", DNS: []string{"192.0.2.53"}}
	if problem, err := h.apply(l); err != nil || problem != "" {
		t.Fatal(problem, err)
	}
	has := func(want ...string) {
		t.Helper()
		out, _ := ip("route show")
		for _, w := range want {
			no, w := strings.HasPrefix(w, "!"), strings.TrimPrefix(w, "!")
			if strings.Contains(out, w) == no {
				t.Errorf("%q: %v in\n%s", w, no, out)
			}
		}
	}
	mac := len(h.routes) > 0
	has("default via 192.0.2.1 dev wlan0", "10.9.8.0/24 via 192.0.2.1 dev wlan0")
	if mac {
		has("10.9.0.0/16 via 10.0.2.2 dev eth0", "10.9.8.7 via 10.0.2.2 dev eth0")
	}
	if b, _ := os.ReadFile(resolvConf); string(b) != "nameserver 192.0.2.53\n" {
		t.Errorf("%q", b)
	}
	h.paths = Paths{Plan: routing.Plan{Rest: routing.Mac, WiFi: "198.51.100.0/24"}}
	if problem := h.route(); problem != "" {
		t.Error(problem)
	}
	has("198.51.100.0/24 via 192.0.2.1 dev wlan0", "!10.9.", "!default via 192.0.2.1")
	if mac {
		has("default via 10.0.2.2 dev eth0")
	}
	h.restore()
	ip("addr del 192.0.2.10/24 dev " + linkName)
	if after, _ := ip("route show"); after != before {
		t.Errorf("before:\n%safter:\n%s", before, after)
	}
}

func TestSOCKS(t *testing.T) {
	talk := func(request string, dial func(context.Context, string, string) (net.Conn, error)) (byte, net.Conn) {
		a, b := net.Pipe()
		go func() { socks(t.Context(), b, dial); b.Close() }()
		a.Write([]byte{5, 1, 0})
		io.ReadFull(a, make([]byte, 2))
		a.Write([]byte(request))
		reply := make([]byte, 10)
		io.ReadFull(a, reply)
		return reply[1], a
	}
	var asked string
	echo := func(_ context.Context, _, address string) (net.Conn, error) {
		asked = address
		c, s := net.Pipe()
		go io.Copy(s, s)
		return c, nil
	}
	code, c := talk("\x05\x01\x00\x03\x09portal.xy\x01\xbb", echo)
	if code != 0 || asked != "portal.xy:443" {
		t.Fatalf("code %d, asked for %q", code, asked)
	}
	go c.Write([]byte("hi"))
	got := make([]byte, 2)
	if io.ReadFull(c, got); string(got) != "hi" {
		t.Errorf("echo %q", got)
	}
	if code, _ := talk("\x05\x01\x00\x01\x01\x02\x03\x04\x00\x50", echo); code != 0 || asked != "1.2.3.4:80" {
		t.Errorf("code %d, asked for %q", code, asked)
	}
	if code, _ := talk("\x05\x02\x00\x01\x01\x02\x03\x04\x00\x50", echo); code != 7 {
		t.Errorf("listen request: code %d", code)
	}
	refuse := func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("no") }
	if code, _ := talk("\x05\x01\x00\x01\x01\x02\x03\x04\x00\x50", refuse); code != 4 {
		t.Errorf("unreachable: code %d", code)
	}
}

// TestWantedWithPhone checks the routes that the plan asks for, without
// touching the guest's.
func TestWantedWithPhone(t *testing.T) {
	phone := "via 10.0.3.2 dev phone0"
	mac := "via 10.0.2.2 dev eth0"
	for _, c := range []struct {
		name string
		h    hostNetwork
		want map[string]string
	}{
		{"phone only, the Mac's default stays", hostNetwork{paths: Paths{Plan: routing.Plan{Phone: "203.0.113.0/24"}}},
			map[string]string{"203.0.113.0/24": phone}},
		{"rest is the phone", hostNetwork{moved: true, routes: []string{"default via 10.0.2.2 dev eth0"}, paths: Paths{Plan: routing.Plan{Rest: routing.Phone, Mac: "192.168.1.0/24"}}},
			map[string]string{"default": phone, "192.168.1.0/24": mac}},
		{"WiFi, without a lease, is the Mac", hostNetwork{moved: true, routes: []string{"x"}, paths: Paths{Plan: routing.Plan{Rest: routing.Phone, WiFi: "198.51.100.0/24"}}},
			map[string]string{"default": phone, "198.51.100.0/24": mac}},
		{"WiFi and the phone", hostNetwork{moved: true, wifi: true, routes: []string{"x"}, current: lease{Gateway: "192.0.2.1"}, paths: Paths{Plan: routing.Plan{Phone: "203.0.113.0/24"}}},
			map[string]string{"default": "via 192.0.2.1 dev wlan0", "203.0.113.0/24": phone}},
		{"no Mac network", hostNetwork{moved: true, wifi: true, paths: Paths{Plan: routing.Plan{Mac: "192.168.1.0/24"}}},
			map[string]string{"default": "dev wlan0"}},
	} {
		got, err := c.h.wanted()
		if err != nil {
			t.Fatal(c.name, err)
		}
		if len(got) != len(c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
			continue
		}
		for k, v := range c.want {
			if got[k] != v {
				t.Errorf("%s: %s is %q, want %q", c.name, k, got[k], v)
			}
		}
	}
}
