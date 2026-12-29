package framefilter

import (
	"bytes"
	"net/netip"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"go-workspace/internal/netwatch"
)

var (
	guestAP = netip.MustParseAddrPort("192.0.2.10:40000")
	webAP   = netip.MustParseAddrPort("198.51.100.1:80")
	dnsAP   = netip.MustParseAddrPort("192.0.2.1:53")
)

type emitted struct {
	toGuest bool
	frame   []byte
}

type wire struct {
	t *testing.T
	*Filter
	ch chan emitted
}

func newWire(t *testing.T, p netwatch.Policy) *wire {
	p, err := p.Normalize()
	if err != nil {
		t.Fatal(err)
	}
	w := &wire{t: t, ch: make(chan emitted, 50)}
	w.Filter = New(netwatch.New(), func(string, uint16, netip.AddrPort) string { return "/bin/x" },
		func(g bool, f []byte) { w.ch <- emitted{g, f} })
	w.watch.Configure(netwatch.Config{Policy: p})
	offer := append(make([]byte, 240), 53, 1, 5, 0, 6, 4, 192, 0, 2, 1, 255)
	w.In(datagram(netip.MustParseAddrPort("192.0.2.1:67"), netip.MustParseAddrPort("192.0.2.10:68"), offer))
	return w
}

func (w *wire) next(toGuest bool) packet {
	w.t.Helper()
	select {
	case e := <-w.ch:
		p, ok := parse(e.frame)
		if !ok || e.toGuest != toGuest {
			w.t.Fatalf("got %+v", e)
		}
		if checksum(p.ip[:20]) != 0 {
			w.t.Error("bad IP checksum")
		}
		return p
	case <-time.After(5 * time.Second):
		w.t.Fatal("nothing came out")
	}
	panic("unreachable")
}

// resolve asks for a name and returns the addresses in the answer.
func (w *wire) resolve(name string, real netip.Addr) netip.Addr {
	w.t.Helper()
	q := dnsmessage.Question{Name: dnsmessage.MustNewName(name + "."), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}
	m := dnsmessage.Message{Header: dnsmessage.Header{ID: 7}, Questions: []dnsmessage.Question{q}}
	b, _ := m.Pack()
	if w.Out(datagram(guestAP, dnsAP, b)) {
		m.Response = true
		m.Answers = []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: q.Name, Class: q.Class}, Body: &dnsmessage.AResource{A: real.As4()}}}
		b, _ = m.Pack()
		w.In(datagram(dnsAP, guestAP, b))
		return real
	}
	if err := m.Unpack(w.next(true).payload); err != nil || m.ID != 7 || len(m.Answers) != 1 {
		w.t.Fatalf("%+v %v", m, err)
	}
	return netip.AddrFrom4(m.Answers[0].Body.(*dnsmessage.AResource).A)
}

func ethernet(protocol byte, src, dst netip.Addr, segment []byte) []byte {
	ip := make([]byte, 20)
	ip[0], ip[9] = 0x45, protocol
	be.PutUint16(ip[2:], uint16(20+len(segment)))
	s, d := src.As4(), dst.As4()
	copy(ip[12:], s[:])
	copy(ip[16:], d[:])
	be.PutUint16(ip[10:], checksum(ip))
	return append(append([]byte("\x02mac-a\x02mac-b\x08\x00"), ip...), segment...)
}

func datagram(src, dst netip.AddrPort, body []byte) []byte {
	s := make([]byte, 8)
	be.PutUint16(s, src.Port())
	be.PutUint16(s[2:], dst.Port())
	be.PutUint16(s[4:], uint16(8+len(body)))
	return ethernet(udp, src.Addr(), dst.Addr(), append(s, body...))
}

func segment(src, dst netip.AddrPort, seq uint32, flags byte, body string) []byte {
	s := make([]byte, 20)
	be.PutUint16(s, src.Port())
	be.PutUint16(s[2:], dst.Port())
	be.PutUint32(s[4:], seq)
	s[12], s[13] = 5<<4, flags
	return ethernet(tcp, src.Addr(), dst.Addr(), append(s, body...))
}

func TestFrames(t *testing.T) {
	w := newWire(t, netwatch.Policy{Rules: []netwatch.Rule{{Host: "bad.test"}}})
	if w.resolve("good.test", webAP.Addr()) != webAP.Addr() {
		t.Error("an allowed name was not looked up")
	}
	w.resolve("other.test", webAP.Addr())

	// The connection goes out once the program is known.
	open := segment(guestAP, webAP, 100, syn, "")
	if w.Out(open) {
		t.Error("went out undecided")
	}
	if p := w.next(false); !bytes.Equal(p.frame, open) {
		t.Error("another frame came out")
	}
	w.In(segment(webAP, guestAP, 5, syn|ack, ""))
	if !w.Out(segment(guestAP, webAP, 101, ack, "")) {
		t.Error("held an empty segment")
	}
	// A request goes out as it is, and its name is reported.
	if !w.Out(segment(guestAP, webAP, 101, ack, "GET / HTTP/1.1\r\nHost: good.test\r\n\r\n")) {
		t.Error("held a request")
	}
	w.In(segment(webAP, guestAP, 6, ack, "hello"))
	r := w.watch.Take()
	if len(r) != 1 || r[0].Host != "good.test" || r[0].App != "/bin/x" || r[0].Sent != 35 || r[0].Received != 5 || r[0].Allowed != 1 {
		t.Errorf("%+v", r)
	}
	// A new policy ends it.
	w.watch.Configure(netwatch.Config{Policy: netwatch.Policy{Deny: true}})
	if w.Out(segment(guestAP, webAP, 137, ack, "more")) {
		t.Error("a denied connection goes on")
	}
	if p := w.next(true); p.flags&rst == 0 || p.ack != 141 || p.dst != guestAP {
		t.Errorf("%+v", p)
	}
}

func TestFramesDeniedByName(t *testing.T) {
	w := newWire(t, netwatch.Policy{Rules: []netwatch.Rule{{Host: "bad.test"}}})
	fake := w.resolve("bad.test", webAP.Addr())
	if !placeholder(fake) {
		t.Fatalf("a denied name has the address %v", fake)
	}
	w.Out(segment(guestAP, netip.AddrPortFrom(fake, 443), 1, syn, ""))
	if p := w.next(true); p.flags != rst|ack || p.ack != 2 {
		t.Errorf("%+v", p)
	}
	if r := w.watch.Take(); len(r) != 1 || r[0].Host != "bad.test" || r[0].Denied != 1 || r[0].App != "/bin/x" {
		t.Errorf("%+v", r)
	}

	// The name in the first bytes counts, even if they come in two parts.
	for i, host := range []string{"bad.test", "fine.test"} {
		from := netip.AddrPortFrom(guestAP.Addr(), uint16(41000+i))
		w.Out(segment(from, webAP, 1, syn, ""))
		w.next(false)
		b := clientHello(host)
		if w.Out(segment(from, webAP, 2, ack, string(b[:30]))) {
			t.Error("sent half a greeting")
		}
		if w.Out(segment(from, webAP, 32, ack, string(b[30:]))) {
			t.Error("sent the second half first")
		}
		if host == "bad.test" {
			if p := w.next(true); p.flags&rst == 0 {
				t.Errorf("%+v", p)
			}
			continue
		}
		if a, b := w.next(false), w.next(false); a.seq != 2 || b.seq != 32 {
			t.Error("wrong order")
		}
	}
}

func placeholder(a netip.Addr) bool { return netip.MustParsePrefix("198.18.0.0/15").Contains(a) }

func clientHello(host string) []byte {
	name := append([]byte{0, 0, byte(len(host))}, host...)
	name = append([]byte{0, byte(len(name))}, name...)
	ext := append([]byte{0, 0, 0, byte(len(name))}, name...)
	h := append(make([]byte, 34), 0, 0, 2, 1, 2, 1, 0, 0, byte(len(ext)))
	h = append(h, ext...)
	h = append([]byte{1, 0, 0, byte(len(h))}, h...)
	return append([]byte{22, 3, 1, 0, byte(len(h))}, h...)
}

func TestFixedNames(t *testing.T) {
	w := newWire(t, netwatch.Policy{Deny: true})
	fixed := netip.MustParseAddr("198.51.100.44")
	c, err := netwatch.Config{Policy: netwatch.Policy{Deny: true, Rules: []netwatch.Rule{{Host: "db.test", Allow: true}}},
		Names: []netwatch.Name{{Name: "DB.test", Address: fixed.String()}}, DNS: []string{"192.0.2.99"}}.Normalize()
	if err != nil {
		t.Fatal(err)
	}
	w.watch.Configure(c)
	if got := w.resolve("db.test", webAP.Addr()); got != fixed {
		t.Errorf("got %v", got)
	}
	from := netip.AddrPortFrom(fixed, 5432)
	w.Out(segment(guestAP, from, 1, syn, ""))
	if p := w.next(false); p.dst != from {
		t.Errorf("%+v", p)
	}
	if !w.isServer(netip.MustParseAddr("192.0.2.99")) {
		t.Error("a chosen DNS server is not reachable")
	}
}

func TestFramesDenyAll(t *testing.T) {
	w := newWire(t, netwatch.Policy{Deny: true, Rules: []netwatch.Rule{{Host: "192.0.2.0/24", Allow: true}}})
	w.Out(datagram(guestAP, netip.MustParseAddrPort("198.51.100.9:123"), []byte("x")))
	w.Out(datagram(guestAP, netip.MustParseAddrPort("192.0.2.77:123"), []byte("y")))
	if p := w.next(false); string(p.payload) != "y" {
		t.Errorf("%+v", p)
	}
	if !w.Out(datagram(netip.MustParseAddrPort("0.0.0.0:68"), netip.MustParseAddrPort("255.255.255.255:67"), nil)) {
		t.Error("DHCP is blocked")
	}
	if w.Out([]byte("\x02mac-a\x02mac-b\x86\xdd 0123456789012345678901234567890123456789")) {
		t.Error("IPv6 passes unchecked")
	}
	if w.Out(segment(guestAP, webAP, 9, ack, "stray")) {
		t.Error("a segment without a connection passes")
	}
	select {
	case e := <-w.ch:
		if !e.toGuest {
			t.Errorf("%+v", e)
		}
	default:
		t.Error("no reset")
	}
}

func FuzzFrames(f *testing.F) {
	f.Add(segment(guestAP, webAP, 1, syn, "x"))
	f.Add(datagram(guestAP, dnsAP, make([]byte, 20)))
	f.Fuzz(func(t *testing.T, b []byte) {
		fr := New(netwatch.New(), func(string, uint16, netip.AddrPort) string { return "" }, func(bool, []byte) {})
		fr.servers = map[netip.Addr]bool{dnsAP.Addr(): true}
		fr.In(b)
		fr.Out(b)
		dhcpServers(b)
	})
}
