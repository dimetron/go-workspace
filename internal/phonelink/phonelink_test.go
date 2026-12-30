package phonelink

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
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
)

// guestStack is a small stand-in for the guest's side of phone0.
func guestStack(t *testing.T, conn net.Conn) *stack.Stack {
	t.Helper()
	s := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
	})
	ep := channel.New(256, 1400, "")
	if err := s.CreateNIC(1, ep); err != nil {
		t.Fatal(err)
	}
	addr := tcpip.ProtocolAddress{Protocol: ipv4.ProtocolNumber, AddressWithPrefix: netip.MustParsePrefix("10.0.3.15/24")}
	if err := s.AddProtocolAddress(1, addr, stack.AddressProperties{}); err != nil {
		t.Fatal(err)
	}
	s.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, Gateway: netip.MustParseAddr("10.0.3.2"), NIC: 1}})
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

// pair connects a link to a guest stack.
func pair(t *testing.T, h Hooks) *stack.Stack {
	t.Helper()
	a, b := net.Pipe()
	l, err := New(a, 1400, h)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.Close)
	return guestStack(t, b)
}

func full(addr string) tcpip.FullAddress {
	ap := netip.MustParseAddrPort(addr)
	return tcpip.FullAddress{Addr: ap.Addr(), Port: ap.Port()}
}

// echo is a "host" that answers everything with what it got, and records what
// was dialled.
type echo struct {
	mu     sync.Mutex
	dialed []string
	fail   error
}

func (e *echo) dial(_ context.Context, network, address string) (net.Conn, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.dialed = append(e.dialed, network+" "+address)
	if e.fail != nil {
		return nil, e.fail
	}
	a, b := net.Pipe()
	if network == "udp4" {
		go func() { // a datagram socket: one message in, one out
			buf := make([]byte, 2048)
			for {
				n, err := b.Read(buf)
				if err != nil {
					return
				}
				b.Write(buf[:n])
			}
		}()
		return a, nil
	}
	go func() { io.Copy(b, b); b.Close() }()
	return a, nil
}

func (e *echo) dials() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.dialed...)
}

func TestTCP(t *testing.T) {
	h := &echo{}
	s := pair(t, Hooks{Dial: h.dial})
	c, err := gonet.DialTCP(s, full("203.0.113.9:80"), ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write([]byte("hello"))
	buf := make([]byte, 5)
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "hello" {
		t.Fatalf("%q %v", buf, err)
	}
	if got := h.dials(); len(got) != 1 || got[0] != "tcp4 203.0.113.9:80" {
		t.Errorf("dialled %v", got)
	}
}

func TestRefused(t *testing.T) {
	var asked atomic.Int32
	h := &echo{}
	s := pair(t, Hooks{Dial: h.dial, TCP: func(dst netip.AddrPort) bool { asked.Add(1); return dst.Port() != 81 }})
	for _, c := range []struct {
		to   string
		why  string
		dial int
	}{
		{"203.0.113.9:81", "the hook says no", 0},
		{"192.168.1.1:80", "a private address", 0},
		{"127.0.0.1:80", "the Mac itself", 0},
		{"169.254.1.1:80", "link-local", 0},
		{"100.64.0.1:80", "a carrier address", 0},
		{"10.0.3.2:80", "the gateway, but not for names", 0},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		conn, err := gonet.DialContextTCP(ctx, s, full(c.to), ipv4.ProtocolNumber)
		cancel()
		if err == nil {
			conn.Close()
			t.Errorf("%s: connected", c.why)
		}
	}
	if got := h.dials(); len(got) != 0 {
		t.Errorf("dialled %v", got)
	}
}

// With no way out, the connection fails, and nothing else is tried.
func TestNothingFallsBack(t *testing.T) {
	h := &echo{fail: errors.New("no such interface")}
	s := pair(t, Hooks{Dial: h.dial})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if c, err := gonet.DialContextTCP(ctx, s, full("203.0.113.9:80"), ipv4.ProtocolNumber); err == nil {
		c.Close()
		t.Fatal("connected without a way out")
	}
	if got := h.dials(); len(got) != 1 {
		t.Errorf("dialled %v", got)
	}
}

func TestUDP(t *testing.T) {
	h := &echo{}
	var denied atomic.Int32
	s := pair(t, Hooks{Dial: h.dial, UDP: func(_, dst netip.AddrPort) bool {
		if dst.Port() == 9 {
			denied.Add(1)
			return false
		}
		return true
	}})
	c, err := gonet.DialUDP(s, nil, &tcpip.FullAddress{Addr: netip.MustParseAddr("203.0.113.9"), Port: 7}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write([]byte("ping"))
	buf := make([]byte, 16)
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if n, err := c.Read(buf); err != nil || string(buf[:n]) != "ping" {
		t.Fatalf("%q %v", buf[:n], err)
	}
	d, _ := gonet.DialUDP(s, nil, &tcpip.FullAddress{Addr: netip.MustParseAddr("203.0.113.9"), Port: 9}, ipv4.ProtocolNumber)
	defer d.Close()
	d.Write([]byte("no"))
	d.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	if _, err := d.Read(buf); err == nil {
		t.Error("an answer to a denied datagram")
	}
	if denied.Load() == 0 {
		t.Error("the hook was not asked")
	}
	if got := h.dials(); len(got) != 1 {
		t.Errorf("dialled %v", got)
	}
}

func question(t *testing.T, name string, typ dnsmessage.Type) []byte {
	t.Helper()
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: 7, RecursionDesired: true})
	b.StartQuestions()
	b.Question(dnsmessage.Question{Name: dnsmessage.MustNewName(name), Type: typ, Class: dnsmessage.ClassINET})
	m, err := b.Finish()
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func ask(t *testing.T, s *stack.Stack, q []byte) dnsmessage.Message {
	t.Helper()
	c, err := gonet.DialUDP(s, nil, &tcpip.FullAddress{Addr: netip.MustParseAddr("10.0.3.2"), Port: 53}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write(q)
	buf := make([]byte, 1024)
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	n, err := c.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	var m dnsmessage.Message
	if err := m.Unpack(buf[:n]); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestDNS(t *testing.T) {
	h := &echo{}
	var forwarded atomic.Int32
	s := pair(t, Hooks{
		Dial: h.dial,
		LookUp: func(_ context.Context, host string) ([]netip.Addr, error) {
			switch host {
			case "a.test":
				return []netip.Addr{netip.MustParseAddr("203.0.113.5")}, nil
			case "forward.test":
				return nil, ErrForward
			}
			return nil, context.DeadlineExceeded
		},
		Exchange: func(_ context.Context, q []byte) ([]byte, error) {
			forwarded.Add(1)
			return failure(dnsmessage.Header{ID: 7}, nil, dnsmessage.RCodeNameError), nil
		},
	})
	m := ask(t, s, question(t, "a.test.", dnsmessage.TypeA))
	if len(m.Answers) != 1 || m.Answers[0].Body.(*dnsmessage.AResource).A != [4]byte{203, 0, 113, 5} {
		t.Errorf("%+v", m)
	}
	if m := ask(t, s, question(t, "a.test.", dnsmessage.TypeAAAA)); len(m.Answers) != 0 || m.RCode != dnsmessage.RCodeSuccess {
		t.Errorf("AAAA: %+v", m)
	}
	if m := ask(t, s, question(t, "forward.test.", dnsmessage.TypeA)); m.RCode != dnsmessage.RCodeNameError {
		t.Errorf("forwarded: %+v", m)
	}
	if m := ask(t, s, question(t, "a.test.", dnsmessage.TypeTXT)); m.RCode != dnsmessage.RCodeNameError {
		t.Errorf("TXT: %+v", m)
	}
	if forwarded.Load() != 2 {
		t.Errorf("%d forwarded", forwarded.Load())
	}
	if got := h.dials(); len(got) != 0 {
		t.Errorf("a question dialled %v", got) // the hooks do the dialling
	}
}

func TestPublic(t *testing.T) {
	for a, want := range map[string]bool{
		"8.8.8.8": true, "203.0.113.9": true, "192.168.1.1": false, "10.1.1.1": false, "172.20.10.1": false, "127.0.0.1": false,
		"169.254.1.1": false, "224.0.0.1": false, "255.255.255.255": false, "0.0.0.0": false, "100.64.1.1": false, "::1": false, "2001:db8::1": false,
	} {
		if got := Public(netip.MustParseAddr(a)); got != want {
			t.Errorf("%s: %v", a, got)
		}
	}
	in := Within(netip.MustParsePrefix("172.20.10.0/28"))
	if !in(netip.MustParseAddr("172.20.10.1")) || in(netip.MustParseAddr("172.20.10.17")) || in(netip.MustParseAddr("192.168.1.1")) || !in(netip.MustParseAddr("8.8.8.8")) {
		t.Error("Within")
	}
}
