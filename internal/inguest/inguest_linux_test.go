package inguest

import (
	"context"
	"errors"
	"io"
	"maps"
	"net"
	"os"
	"strings"
	"testing"

	"go-workspace/internal/routing"
)

// TestRoutes moves the real routes of a guest between two of its links.
func TestRoutes(t *testing.T) {
	if _, err := ip("link show " + routing.PhoneLink); err != nil {
		if _, err := ip("link add " + routing.PhoneLink + " type veth peer name phone1"); err != nil {
			t.Skip("needs a guest: ", err)
		}
		defer ip("link del " + routing.PhoneLink)
		ip("link set phone1 up")
	}
	h := &hostNetwork{plan: routing.Plan{Rest: routing.Phone, Mac: "10.9.0.0/16", Phone: "10.9.8.0/24 -x 10.9.8.7"}}
	if err := h.startPhone(); err != nil {
		t.Fatal(err)
	}
	before, _ := ip("route show")
	resolv, _ := os.ReadFile(resolvConf)
	defer h.restore()
	if problem := h.route(); problem != "" {
		t.Fatal(problem)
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
	has("default via 10.0.3.2 dev phone0", "10.9.8.0/24 via 10.0.3.2 dev phone0")
	if mac {
		has("10.9.0.0/16 via 10.0.2.2 dev eth0", "10.9.8.7 via 10.0.2.2 dev eth0")
	}
	if b, _ := os.ReadFile(resolvConf); string(b) != "nameserver 10.0.3.2\n" {
		t.Errorf("%q", b)
	}
	h.plan = routing.Plan{Phone: "198.51.100.0/24"}
	if problem := h.route(); problem != "" {
		t.Error(problem)
	}
	has("198.51.100.0/24 via 10.0.3.2 dev phone0", "!10.9.", "!default via 10.0.3.2")
	if mac {
		has("default via 10.0.2.2 dev eth0")
	}
	if b, _ := os.ReadFile(resolvConf); string(b) != string(resolv) {
		t.Errorf("the resolver was %q and is %q", resolv, b)
	}
	h.restore()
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

// TestWanted checks the routes that a plan asks for, without touching the
// guest's.
func TestWanted(t *testing.T) {
	phone := "via 10.0.3.2 dev phone0"
	mac := "via 10.0.2.2 dev eth0"
	for _, c := range []struct {
		name string
		h    hostNetwork
		plan routing.Plan
		want map[string]string
	}{
		{"phone only, the Mac's default stays", hostNetwork{}, routing.Plan{Phone: "203.0.113.0/24"},
			map[string]string{"203.0.113.0/24": phone}},
		{"rest is the phone", hostNetwork{moved: true, routes: []string{"default via 10.0.2.2 dev eth0"}}, routing.Plan{Rest: routing.Phone, Mac: "192.168.1.0/24"},
			map[string]string{"default": phone, "192.168.1.0/24": mac}},
		{"rest is the Mac again", hostNetwork{moved: true, routes: []string{"x"}}, routing.Plan{Phone: "203.0.113.0/24"},
			map[string]string{"default": mac, "203.0.113.0/24": phone}},
		{"no Mac network", hostNetwork{moved: true}, routing.Plan{Rest: routing.Phone, Mac: "192.168.1.0/24"},
			map[string]string{"default": phone}},
	} {
		routes, err := c.plan.Routes()
		if err != nil {
			t.Fatal(c.name, err)
		}
		if got := c.h.wanted(routes); !maps.Equal(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}
