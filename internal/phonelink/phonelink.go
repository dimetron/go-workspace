// Package phonelink is the Mac's end of phone0, an extra network link of a gvx
// guest. It runs in the process that is the guest's kernel. Packets from the
// guest arrive on a socket, and a small network stack of its own ends each
// connection and opens a new one with the dialer that the caller gives it. That
// dialer is the only way out, so a connection that cannot leave through the
// phone fails and never takes another way.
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
	"time"

	"z.gfire.dev/gvx/pkg/buffer"
	"z.gfire.dev/gvx/pkg/tcpip"
	"z.gfire.dev/gvx/pkg/tcpip/adapters/gonet"
	"z.gfire.dev/gvx/pkg/tcpip/header"
	"z.gfire.dev/gvx/pkg/tcpip/link/channel"
	"z.gfire.dev/gvx/pkg/tcpip/link/wgtun"
	"z.gfire.dev/gvx/pkg/tcpip/network/ipv4"
	"z.gfire.dev/gvx/pkg/tcpip/stack"
	"z.gfire.dev/gvx/pkg/tcpip/transport/icmp"
	"z.gfire.dev/gvx/pkg/tcpip/transport/tcp"
	"z.gfire.dev/gvx/pkg/tcpip/transport/udp"
	"z.gfire.dev/gvx/pkg/waiter"
)

// Gateway is the address that the guest sends names to.
var Gateway = netip.MustParseAddr("10.0.3.2")

// ErrForward is what LookUp returns to have the query sent on unchanged.
var ErrForward = errors.New("forward")

// Hooks is what the caller decides. Only Dial is required.
type Hooks struct {
	// Dial opens the Mac's end of a connection. It must leave through the
	// phone and nowhere else.
	Dial func(ctx context.Context, network, address string) (net.Conn, error)
	// Reach says whether the guest may be sent to an address. Nil allows
	// public addresses only.
	Reach func(netip.Addr) bool
	// TCP and UDP decide about a new connection or flow before it is dialled.
	// A denied TCP connection is refused, a denied datagram is dropped.
	// UDP also gets the source, by which its program can be found.
	TCP func(dst netip.AddrPort) bool
	UDP func(src, dst netip.AddrPort) bool
	// Relay copies a connection both ways. Nil copies it plainly.
	Relay func(ctx context.Context, dst string, guest, host net.Conn) error
	// LookUp answers a question for the addresses of a host name, or returns
	// ErrForward, or an error of the context.
	LookUp func(ctx context.Context, host string) ([]netip.Addr, error)
	// Exchange sends a DNS message to the phone's servers and returns the
	// answer.
	Exchange func(ctx context.Context, query []byte) ([]byte, error)
}

const (
	headerSize  = 4
	maxPacket   = 65535
	queueLength = 512
	maxRelays   = 1024
	udpIdle     = 60 * time.Second
	dialTimeout = 45 * time.Second
	dnsTimeout  = 10 * time.Second
	maxDNS      = 4096
	receiveWnd  = 1 << 20
	nicID       = tcpip.NICID(1)
)

// Link is the Mac's end of the link.
type Link struct {
	conn   net.Conn
	hooks  Hooks
	stack  *stack.Stack
	ep     *channel.Endpoint
	ctx    context.Context
	cancel context.CancelFunc
	relays chan struct{}
	wg     sync.WaitGroup
	once   sync.Once
	// Packets counts what crossed the link, for tests.
	In, Out atomic.Int64
}

// New serves the link on conn, which carries IP packets with their length in
// front, as gvx's extra links do. It takes the connection over.
func New(conn net.Conn, mtu int, h Hooks) (*Link, error) {
	if h.Dial == nil {
		return nil, errors.New("phonelink: no dialer")
	}
	if h.Reach == nil {
		h.Reach = Public
	}
	l := &Link{conn: conn, hooks: h, relays: make(chan struct{}, maxRelays)}
	l.ctx, l.cancel = context.WithCancel(context.Background())
	s := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol, icmp.NewProtocol4},
	})
	s.SetSkipDanglingEndpoints(true)
	l.stack = s
	l.ep = channel.New(queueLength, uint32(mtu), "")
	fail := func(what string, err tcpip.Error) (*Link, error) {
		s.Close()
		conn.Close()
		return nil, errors.New("phonelink: " + what + ": " + err.String())
	}
	if err := s.CreateNIC(nicID, l.ep); err != nil {
		return fail("create the NIC", err)
	}
	// It accepts packets to every address and sends from every address, so the
	// forwarders can answer for any destination.
	if err := s.SetPromiscuousMode(nicID, true); err != nil {
		return fail("set promiscuous mode", err)
	}
	if err := s.SetSpoofing(nicID, true); err != nil {
		return fail("set spoofing", err)
	}
	sack := tcpip.TCPSACKEnabled(true)
	if err := s.SetTransportProtocolOption(tcp.ProtocolNumber, &sack); err != nil {
		return fail("enable SACK", err)
	}
	s.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, NIC: nicID}})
	tcpFwd := tcp.NewForwarder(s, receiveWnd, 256, l.handleTCP)
	udpFwd := udp.NewForwarder(s, l.handleUDP)
	s.SetTransportProtocolHandler(tcp.ProtocolNumber, tcpFwd.HandlePacket)
	s.SetTransportProtocolHandler(udp.ProtocolNumber, udpFwd.HandlePacket)

	l.wg.Add(2)
	go l.read()
	go l.write()
	return l, nil
}

// Close ends the link and every connection on it.
func (l *Link) Close() {
	l.once.Do(func() {
		l.cancel()
		l.conn.Close()
		l.ep.Close()
		l.wg.Wait()
		l.stack.Close()
	})
}

// Done is closed when the guest's end has gone.
func (l *Link) Done() <-chan struct{} { return l.ctx.Done() }

func (l *Link) read() {
	defer l.wg.Done()
	defer l.cancel()
	var head [headerSize]byte
	buf := make([]byte, maxPacket)
	for {
		if _, err := io.ReadFull(l.conn, head[:]); err != nil {
			return
		}
		n := binary.BigEndian.Uint32(head[:])
		if n == 0 || n > maxPacket {
			return
		}
		packet := buf[:n]
		if _, err := io.ReadFull(l.conn, packet); err != nil {
			return
		}
		if proto, err := wgtun.IPPacketProtocol(packet); err != nil || proto != ipv4.ProtocolNumber {
			continue // there is no IPv6 on this link
		}
		l.In.Add(1)
		pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(packet)})
		l.ep.InjectInbound(ipv4.ProtocolNumber, pkt)
		pkt.DecRef()
	}
}

func (l *Link) write() {
	defer l.wg.Done()
	scratch := make([]byte, headerSize+maxPacket)
	for {
		pkt := l.ep.ReadContext(l.ctx)
		if pkt == nil {
			return
		}
		n, ok := wgtun.CopyPacket(pkt, scratch[headerSize:])
		pkt.DecRef()
		if !ok || n == 0 {
			continue
		}
		binary.BigEndian.PutUint32(scratch, uint32(n))
		if _, err := l.conn.Write(scratch[:headerSize+n]); err != nil {
			l.cancel()
			return
		}
		l.Out.Add(1)
	}
}

// Public reports whether an address is one on the internet: not the Mac, not a
// local network, and not a carrier's internal one.
func Public(a netip.Addr) bool {
	a = a.Unmap()
	return a.Is4() && a.IsGlobalUnicast() && !a.IsPrivate() && !carrier.Contains(a)
}

var carrier = netip.MustParsePrefix("100.64.0.0/10")

// Within allows the public addresses and the ones in a subnet, such as the
// phone's own.
func Within(subnet netip.Prefix) func(netip.Addr) bool {
	return func(a netip.Addr) bool {
		return Public(a) || subnet.IsValid() && subnet.Contains(a.Unmap()) && a.Unmap().IsGlobalUnicast()
	}
}

func (l *Link) acquire() bool {
	select {
	case l.relays <- struct{}{}:
		return true
	default:
		return false
	}
}

func (l *Link) release() { <-l.relays }

func (l *Link) handleTCP(r *tcp.ForwarderRequest) {
	id := r.ID()
	dst := id.Local
	if dst.Addr().Unmap() == Gateway {
		if dst.Port() != 53 {
			r.Complete(true)
			return
		}
		l.dnsTCP(r)
		return
	}
	if !l.hooks.Reach(dst.Addr()) || l.hooks.TCP != nil && !l.hooks.TCP(dst) || !l.acquire() {
		r.Complete(true)
		return
	}
	defer l.release()
	ctx, cancel := context.WithTimeout(l.ctx, dialTimeout)
	host, err := l.hooks.Dial(ctx, "tcp4", dst.String())
	cancel()
	if err != nil {
		r.Complete(true)
		return
	}
	defer host.Close()
	var wq waiter.Queue
	ep, terr := r.CreateEndpoint(&wq)
	if terr != nil {
		r.Complete(true)
		return
	}
	r.Complete(false)
	guest := gonet.NewTCPConn(&wq, ep)
	defer guest.Close()
	if l.hooks.Relay != nil {
		l.hooks.Relay(l.ctx, dst.String(), guest, host)
		return
	}
	copyBoth(guest, host)
}

// copyBoth passes bytes both ways until both sides have ended.
func copyBoth(a, b net.Conn) {
	var both sync.WaitGroup
	pass := func(to, from net.Conn) {
		defer both.Done()
		_, err := io.Copy(to, from)
		if c, ok := to.(interface{ CloseWrite() error }); ok && (err == nil || err == io.EOF) && c.CloseWrite() == nil {
			return
		}
		a.Close()
		b.Close()
	}
	both.Add(2)
	go pass(a, b)
	go pass(b, a)
	both.Wait()
}

func (l *Link) handleUDP(r *udp.ForwarderRequest) bool {
	defer r.Release()
	id := r.ID()
	dst := id.Local
	if dst.Addr().Unmap() == Gateway {
		if dst.Port() != 53 {
			return false
		}
		var wq waiter.Queue
		ep, err := r.CreateEndpoint(&wq)
		if err != nil {
			return true
		}
		go l.dnsUDP(gonet.NewUDPConn(&wq, ep))
		return true
	}
	if !l.hooks.Reach(dst.Addr()) || l.hooks.UDP != nil && !l.hooks.UDP(id.Remote, dst) {
		return true // dropped, and asked about again with the next datagram
	}
	if !l.acquire() {
		return true
	}
	ctx, cancel := context.WithTimeout(l.ctx, dialTimeout)
	host, err := l.hooks.Dial(ctx, "udp4", dst.String())
	cancel()
	if err != nil {
		l.release()
		return false
	}
	var wq waiter.Queue
	ep, terr := r.CreateEndpoint(&wq)
	if terr != nil {
		l.release()
		host.Close()
		return false
	}
	go func() {
		defer l.release()
		relayDatagrams(l.ctx, gonet.NewUDPConn(&wq, ep), host)
	}()
	return true
}

// relayDatagrams copies datagrams both ways until nothing has moved for a
// while.
func relayDatagrams(ctx context.Context, guest, host net.Conn) {
	var last atomic.Int64
	last.Store(time.Now().UnixNano())
	var both sync.WaitGroup
	pass := func(to, from net.Conn) {
		defer both.Done()
		buf := make([]byte, maxPacket)
		for {
			n, err := from.Read(buf)
			if err != nil {
				guest.Close()
				host.Close()
				return
			}
			last.Store(time.Now().UnixNano())
			to.Write(buf[:n])
		}
	}
	both.Add(2)
	go pass(host, guest)
	go pass(guest, host)
	done := make(chan struct{})
	go func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
			case <-tick.C:
				if time.Since(time.Unix(0, last.Load())) < udpIdle {
					continue
				}
			}
			guest.Close()
			host.Close()
			return
		}
	}()
	both.Wait()
	close(done)
}
