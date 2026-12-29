package natwatch

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"testing"

	"golang.org/x/net/dns/dnsmessage"
)

func TestPlainResolver(t *testing.T) {
	s, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	go func() {
		buf, broken := make([]byte, 512), true
		for {
			n, from, err := s.ReadFrom(buf)
			if err != nil {
				return
			}
			var m dnsmessage.Message
			m.Unpack(buf[:n])
			q := m.Questions[0]
			m.Response = true
			h := dnsmessage.ResourceHeader{Name: q.Name, Class: q.Class}
			switch {
			case q.Name.String() == "none.test.":
				m.RCode = dnsmessage.RCodeNameError
			case broken: // the first answer is an error, so it has to ask again
				m.RCode, broken = dnsmessage.RCodeServerFailure, false
			case q.Type == dnsmessage.TypeA:
				m.Answers = []dnsmessage.Resource{
					{Header: h, Body: &dnsmessage.CNAMEResource{CNAME: dnsmessage.MustNewName("b.test.")}},
					{Header: h, Body: &dnsmessage.AResource{A: [4]byte{10, 0, 0, 1}}}}
			default:
				m.Answers = []dnsmessage.Resource{{Header: h, Body: &dnsmessage.AAAAResource{AAAA: netip.MustParseAddr("fd00::1").As16()}}}
			}
			b, _ := m.Pack()
			s.WriteTo(b, from)
		}
	}()
	r := &plainResolver{func(ctx context.Context, network, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, network, s.LocalAddr().String())
	}}
	four, six := netip.MustParseAddr("10.0.0.1"), netip.MustParseAddr("fd00::1")
	if a, err := r.LookupNetIP(t.Context(), "ip", "a.test."); err != nil || !slices.Equal(a, []netip.Addr{four, six}) {
		t.Error(a, err)
	}
	if a, err := r.LookupNetIP(t.Context(), "ip4", "a.test."); err != nil || !slices.Equal(a, []netip.Addr{four}) {
		t.Error(a, err)
	}
	if a, err := r.LookupNetIP(t.Context(), "ip", "none.test."); err == nil {
		t.Error("found", a)
	}
}
