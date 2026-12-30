package netwatch

import (
	"crypto/tls"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"
)

func TestAllows(t *testing.T) {
	ip := netip.MustParseAddr("192.0.2.7")
	rules := []Rule{
		{Host: "Example.com.", Allow: true},
		{Host: "ads.example.com"},
		{App: "/usr/bin/git", Host: "ads.example.com", Allow: true},
		{App: "/usr/bin/curl"},
		{App: "/usr/bin/curl", Host: "*.good.test", Allow: true},
		{Host: "192.0.2.0/24"},
		{Host: "192.0.2.7", Allow: true},
	}
	p, err := Policy{Deny: true, Rules: rules}.Normalize()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		app, name string
		addr      netip.Addr
		want      bool
	}{
		{"", "example.com", netip.Addr{}, true},
		{"", "www.example.com", netip.Addr{}, true},
		{"", "badexample.com", netip.Addr{}, false},
		{"", "x.ads.example.com", netip.Addr{}, false},
		{"/usr/bin/git", "x.ads.example.com", netip.Addr{}, true},
		{"/usr/bin/curl", "api.good.test", netip.Addr{}, true},
		{"/usr/bin/curl", "other.test", netip.Addr{}, false},
		{"", "", ip, true},
		{"", "", ip.Next(), false},
		{"", "", netip.MustParseAddr("::ffff:192.0.2.7"), true},
		{"", "unknown.test", netip.Addr{}, false},
	} {
		if got := p.Allows(c.app, c.name, c.addr); got != c.want {
			t.Errorf("Allows(%q, %q, %v) = %v", c.app, c.name, c.addr, got)
		}
	}
	if !p.mayLookUp("git-only.ads.example.com") || p.denies("unknown.test") {
		t.Error("a program may need this name")
	}
	for _, bad := range []string{"a b", "http://x", "-/8", "x..y"} {
		if _, err := (Policy{Rules: []Rule{{Host: bad}}}).Normalize(); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	again, _ := Policy{Rules: []Rule{{Host: "a.test", Allow: true}, {Host: "A.test"}}}.Normalize()
	if len(again.Rules) != 1 || again.Rules[0].Allow {
		t.Errorf("the later rule must win: %+v", again.Rules)
	}
}

func TestWatcher(t *testing.T) {
	w := New()
	good, shared := netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2")
	w.Configure(Config{Policy: Policy{Deny: true, Rules: []Rule{{Host: "good.test", Allow: true}, {Host: "cdn.test", Allow: true}}}})
	if _, ok := w.LookUp("good.test"); !ok {
		t.Error("may not look up an allowed name")
	}
	fakes, ok := w.LookUp("bad.test")
	if ok || len(fakes) != 1 || w.MayConnect(fakes[0]) {
		t.Error("a denied name leads somewhere")
	}
	w.Refused("", &Process{App: "/bin/x"}, "tcp", netip.AddrPortFrom(fakes[0], 443))
	if r := w.Take(); len(r) != 1 || r[0].Host != "bad.test" || r[0].App != "/bin/x" || r[0].Denied != 1 {
		t.Errorf("%+v", r)
	}
	w.Learn("good.test", []netip.Addr{good})
	w.Learn("cdn.test", []netip.Addr{shared})
	w.Learn("tracker.test", []netip.Addr{shared})
	if !w.MayConnect(good) || w.MayConnect(netip.MustParseAddr("192.0.2.3")) {
		t.Error("addresses do not follow names")
	}

	// Two names on one address: the name in the connection decides.
	ended := 0
	f := w.Open("", "", &Process{App: "/bin/x"}, "tcp", netip.AddrPortFrom(shared, 443), func() { ended++ })
	if f == nil || f.Identify("tracker.test") || ended != 1 {
		t.Error("a denied name got through behind a shared address")
	}
	f.Transferred(5, 5)
	f.Close()
	if r := w.Take(); len(r) != 1 || r[0].Host != "tracker.test" || r[0].Denied != 1 || r[0].Allowed != 0 || r[0].Sent != 0 {
		t.Errorf("%+v", r)
	}

	f = w.Open("", "", &Process{App: "/bin/x"}, "tcp", netip.AddrPortFrom(good, 443), func() { ended++ })
	if !f.Identify("") {
		t.Error("denied")
	}
	f.Transferred(10, 20)
	w.Configure(Config{Policy: Policy{Rules: []Rule{{Host: "good.test"}}}})
	if ended != 2 {
		t.Error("a new policy does not end connections")
	}
	if r := w.Take(); len(r) != 1 || r[0].Allowed != 1 || r[0].Denied != 1 || r[0].Received != 20 {
		t.Errorf("%+v", r)
	}
}

func TestHostOf(t *testing.T) {
	client, server := net.Pipe()
	go tls.Client(client, &tls.Config{ServerName: "Www.Example.com"}).Handshake()
	hello := make([]byte, 16<<10)
	server.SetReadDeadline(time.Now().Add(5 * time.Second))
	n, err := io.ReadAtLeast(server, hello, 100)
	if err != nil {
		t.Fatal(err)
	}
	hello = hello[:n]
	if name, more := HostOf(hello); name != "www.example.com" || more {
		t.Errorf("%q %v", name, more)
	}
	for i := 1; i < len(hello); i++ {
		if name, more := HostOf(hello[:i]); name != "" || !more {
			t.Fatalf("%d bytes: %q %v", i, name, more)
		}
	}
	for in, want := range map[string]string{
		"GET / HTTP/1.1\r\nUser-Agent: x\r\nHOST: A.test:8080\r\n\r\n": "a.test",
		"GET / HTTP/1.1\r\nHost: 192.0.2.1\r\n\r\n":                    "",
		"SSH-2.0-OpenSSH_9\r\n":                                        "",
		"":                                                             "",
	} {
		if got, more := HostOf([]byte(in)); got != want || more {
			t.Errorf("%q: %q %v", in, got, more)
		}
	}
}

func TestConfig(t *testing.T) {
	c, err := Config{Names: []Name{{"Db.Internal.", " 192.0.2.5 "}, {"db.internal", "192.0.2.5"}}, DNS: []string{"192.0.2.53", ""}}.Normalize()
	if err != nil || len(c.Names) != 1 || c.Names[0] != (Name{"db.internal", "192.0.2.5"}) || len(c.DNS) != 1 {
		t.Errorf("%+v %v", c, err)
	}
	for _, bad := range []Config{{Names: []Name{{"a b", "192.0.2.5"}}}, {Names: []Name{{"a", "b"}}}, {Names: []Name{{"192.0.2.1", "192.0.2.5"}}}, {DNS: []string{"dns.test"}}} {
		if _, err := bad.Normalize(); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	w := New()
	w.Configure(c)
	if a, ok := w.LookUp("db.internal"); ok || len(a) != 1 || a[0].String() != "192.0.2.5" {
		t.Errorf("%v %v", a, ok)
	}
}

func FuzzHostOf(f *testing.F) {
	f.Add([]byte{22, 3, 1, 0, 5, 1, 0, 0, 1, 0})
	f.Fuzz(func(t *testing.T, b []byte) { HostOf(b) })
}

func TestClusterRules(t *testing.T) {
	p := Policy{Deny: true, Rules: []Rule{{Host: "10.43.0.0/16"}}}
	p.AllowCluster()
	p, err := p.Normalize()
	if err != nil || len(p.Rules) != 3 || !p.Cluster {
		t.Fatalf("%+v, %v", p, err)
	}
	for _, c := range []struct {
		name, addr string
		want       bool
	}{
		{"", "10.42.3.4", true},
		{"", "10.43.0.10", false}, // what somebody has set stays
		{"", "10.44.0.1", false},
		{"api.kagent.svc.cluster.local", "", true},
		{"api.cluster.local.other.test", "", false},
	} {
		addr, _ := netip.ParseAddr(c.addr)
		if got := p.Allows("/app", c.name, addr); got != c.want {
			t.Errorf("Allows(%q, %q) = %v", c.name, c.addr, got)
		}
	}
	if p.mayLookUp("example.com") || !p.mayLookUp("api.kagent.svc.cluster.local") {
		t.Error("the default rules let other names out")
	}
	p.Rules = nil
	if p.AllowCluster(); len(p.Rules) != 0 {
		t.Error("deleted rules came back")
	}
}
