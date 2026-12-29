package natwatch

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"z.gfire.dev/gvx/pkg/buffer"
	"z.gfire.dev/gvx/pkg/tcpip"
	"z.gfire.dev/gvx/pkg/tcpip/adapters/gonet"
	"z.gfire.dev/gvx/pkg/tcpip/header"
	"z.gfire.dev/gvx/pkg/tcpip/link/channel"
	"z.gfire.dev/gvx/pkg/tcpip/link/wgtun"
	"z.gfire.dev/gvx/pkg/tcpip/network/ipv4"
	"z.gfire.dev/gvx/pkg/tcpip/stack"
	"z.gfire.dev/gvx/pkg/tcpip/transport/tcp"
	"z.gfire.dev/gvx/pkg/tcpip/transport/udp"

	"go-workspace/internal/netwatch"
	"go-workspace/internal/routing"
)

// A guest stack on the far end of the link, as the guest's kernel is.
func guestEnd(t *testing.T, conn net.Conn) *stack.Stack {
	t.Helper()
	s := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
	})
	ep := channel.New(256, phoneMTU, "")
	if err := s.CreateNIC(1, ep); err != nil {
		t.Fatal(err)
	}
	addr := tcpip.ProtocolAddress{Protocol: ipv4.ProtocolNumber, AddressWithPrefix: netip.MustParsePrefix(routing.PhoneGuest + "/24")}
	if err := s.AddProtocolAddress(1, addr, stack.AddressProperties{}); err != nil {
		t.Fatal(err)
	}
	s.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, Gateway: netip.MustParseAddr(routing.PhoneGateway), NIC: 1}})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); ep.Close(); s.Close() })
	go func() {
		scratch := make([]byte, 4+65535)
		for {
			pkt := ep.ReadContext(ctx)
			if pkt == nil {
				return
			}
			n, _ := wgtun.CopyPacket(pkt, scratch[4:])
			pkt.DecRef()
			binary.BigEndian.PutUint32(scratch, uint32(n))
			if _, err := conn.Write(scratch[:4+n]); err != nil {
				return
			}
		}
	}()
	go func() {
		var head [4]byte
		buf := make([]byte, 65535)
		for {
			if _, err := io.ReadFull(conn, head[:]); err != nil {
				return
			}
			p := buf[:binary.BigEndian.Uint32(head[:])]
			if _, err := io.ReadFull(conn, p); err != nil {
				return
			}
			pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(p)})
			ep.InjectInbound(ipv4.ProtocolNumber, pkt)
			pkt.DecRef()
		}
	}()
	return s
}

// nameServer answers every question for an address with 203.0.113.9.
func nameServer(t *testing.T) (port uint16, asked *atomic.Int32) {
	t.Helper()
	c, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Skip("cannot listen: ", err)
	}
	t.Cleanup(func() { c.Close() })
	asked = new(atomic.Int32)
	go func() {
		buf := make([]byte, 512)
		for {
			n, from, err := c.ReadFrom(buf)
			if err != nil {
				return
			}
			var m dnsmessage.Message
			if m.Unpack(buf[:n]) != nil || len(m.Questions) != 1 {
				continue
			}
			asked.Add(1)
			m.Header.Response = true
			if q := m.Questions[0]; q.Type == dnsmessage.TypeA {
				m.Answers = []dnsmessage.Resource{{
					Header: dnsmessage.ResourceHeader{Name: q.Name, Class: dnsmessage.ClassINET, TTL: 30},
					Body:   &dnsmessage.AResource{A: [4]byte{203, 0, 113, 9}},
				}}
			}
			if b, err := m.Pack(); err == nil {
				c.WriteTo(b, from)
			}
		}
	}()
	return uint16(c.LocalAddr().(*net.UDPAddr).Port), asked
}

func resolve(t *testing.T, s *stack.Stack, name string) dnsmessage.Message {
	t.Helper()
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: 9, RecursionDesired: true})
	b.StartQuestions()
	b.Question(dnsmessage.Question{Name: dnsmessage.MustNewName(name), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET})
	q, _ := b.Finish()
	c, err := gonet.DialUDP(s, nil, &tcpip.FullAddress{Addr: netip.MustParseAddr(routing.PhoneGateway), Port: 53}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write(q)
	buf := make([]byte, 512)
	c.SetReadDeadline(time.Now().Add(6 * time.Second))
	n, err := c.Read(buf)
	var m dnsmessage.Message
	if err == nil {
		err = m.Unpack(buf[:n])
	}
	if err != nil {
		m.Header.RCode = dnsmessage.RCodeServerFailure
		m.Answers = nil
	}
	return m
}

// TestPhoneLink runs the Mac's side of phone0 on the loopback interface, which
// stands in for the iPhone's, and applies the rules of netwatch to it.
func TestPhoneLink(t *testing.T) {
	// A server that counts what reaches it.
	server, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Skip("cannot listen: ", err)
	}
	defer server.Close()
	var accepted atomic.Int32
	go func() {
		for {
			c, err := server.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			go func() { io.Copy(c, c); c.Close() }()
		}
	}()
	port, asked := nameServer(t)
	// The guest's stack drops packets for the loopback, so it asks for another
	// address, which the dialer sends to the server.
	real := server.Addr().String()
	dest := netip.MustParseAddrPort("203.0.113.50:80")

	lo, err := net.InterfaceByName("lo0")
	if err != nil {
		t.Skip("no lo0: ", err)
	}
	watch := netwatch.New()
	config := func(c netwatch.Config) {
		t.Helper()
		c.Phone = netwatch.Phone{Interface: "lo0", Index: lo.Index, Subnet: "127.0.0.0/16", DNS: []string{"127.0.0.1"}}
		c, err := c.Normalize()
		if err != nil {
			t.Fatal(err)
		}
		watch.Configure(c)
	}
	config(netwatch.Config{})

	a, b := net.Pipe()
	p := &phone{watch: watch, dnsPort: port, aim: func(a string) string {
		if a == dest.String() {
			return real
		}
		return a
	}}
	link, err := p.serve(a, &owners{watch: watch})
	if err != nil {
		t.Fatal(err)
	}
	defer link.Close()
	s := guestEnd(t, b)

	talk := func() error {
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		defer cancel()
		c, err := gonet.DialContextTCP(ctx, s, tcpip.FullAddress{Addr: dest.Addr(), Port: dest.Port()}, ipv4.ProtocolNumber)
		if err != nil {
			return err
		}
		defer c.Close()
		c.Write([]byte("hi"))
		got := make([]byte, 2)
		c.SetReadDeadline(time.Now().Add(4 * time.Second))
		_, err = io.ReadFull(c, got)
		return err
	}

	// A connection leaves bound to the interface, and the report says so.
	if err := talk(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	var seen []netwatch.Record
	for _, r := range watch.Take() {
		if r.Address == dest.Addr().String() && r.Port == dest.Port() {
			seen = append(seen, r)
		}
	}
	if len(seen) != 1 || seen[0].Via != "phone" || seen[0].Local != "127.0.0.1" || seen[0].Allowed != 1 || seen[0].Received == 0 {
		t.Errorf("%+v", seen)
	}

	// Names are asked of the interface's servers, and answered by the rules.
	if m := resolve(t, s, "example.test."); len(m.Answers) != 1 || m.Answers[0].Body.(*dnsmessage.AResource).A != [4]byte{203, 0, 113, 9} {
		t.Errorf("%+v", m)
	}
	if asked.Load() == 0 {
		t.Error("the name server was not asked")
	}
	dns := false
	for _, r := range watch.Take() {
		dns = dns || r.Via == "phone" && r.Port == port && r.Protocol == "udp"
	}
	if !dns {
		t.Error("the question was not reported")
	}
	config(netwatch.Config{Policy: netwatch.Policy{Rules: []netwatch.Rule{{Host: "example.test"}}}})
	before := asked.Load()
	if m := resolve(t, s, "example.test."); len(m.Answers) != 1 || m.Answers[0].Body.(*dnsmessage.AResource).A[0] != 198 || m.Answers[0].Body.(*dnsmessage.AResource).A[1] != 18 {
		t.Errorf("a denied name was answered with %+v", m)
	}
	if asked.Load() != before {
		t.Error("a denied name was sent to the server")
	}

	// A rule applies to the connection, and a refused one never reaches the Mac's socket.
	config(netwatch.Config{Policy: netwatch.Policy{Rules: []netwatch.Rule{{Host: dest.Addr().String()}}}})
	n := accepted.Load()
	if err := talk(); err == nil {
		t.Error("a denied connection went through")
	}
	if accepted.Load() != n {
		t.Error("a denied connection reached the server")
	}
	denied := 0
	for _, r := range watch.Take() {
		denied += r.Denied
		if r.Via != "phone" && r.Denied > 0 {
			t.Errorf("a denial is not marked as the phone's: %+v", r)
		}
	}
	if denied == 0 {
		t.Error("no denial reported")
	}

	// Without the interface nothing leaves, and nothing else takes its place.
	for _, name := range []string{"en98", ""} {
		c := netwatch.Config{}
		c.Phone = netwatch.Phone{Interface: name, Index: 0}
		watch.Configure(c)
		n, q := accepted.Load(), asked.Load()
		if err := talk(); err == nil {
			t.Errorf("%q: a connection went through", name)
		}
		if m := resolve(t, s, "other.test."); len(m.Answers) != 0 {
			t.Errorf("%q: a name was answered: %+v", name, m)
		}
		if accepted.Load() != n || asked.Load() != q {
			t.Errorf("%q: something reached the Mac's network", name)
		}
	}
	// Even a stale number cannot make up for a name that is gone.
	watch.Configure(netwatch.Config{Phone: netwatch.Phone{Interface: "en98", Index: lo.Index}})
	// (A process that cannot look names up would trust the number; this one can.)
	n = accepted.Load()
	if err := talk(); err == nil || accepted.Load() != n {
		t.Error("a stale number was used for a missing interface")
	}
}
