// Package framefilter applies a netwatch policy to an Ethernet link.
package framefilter

import (
	"bytes"
	"encoding/binary"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"go-workspace/internal/netwatch"
)

// Filter follows the connections on one link by the frames on it.
type Filter struct {
	watch *netwatch.Watcher
	find  func(protocol string, port uint16, dst netip.AddrPort) string
	emit  func(toGuest bool, frame []byte)

	mu      sync.Mutex
	links   map[linkKey]*link
	servers map[netip.Addr]bool // the network's DNS servers
	swept   time.Time
}

// New returns a filter that asks watch. find names the program with a
// connection from a local port. emit gets the frames that the filter lets go
// later, and its own answers to the guest; it must not block.
func New(watch *netwatch.Watcher, find func(protocol string, port uint16, dst netip.AddrPort) string, emit func(toGuest bool, frame []byte)) *Filter {
	return &Filter{watch: watch, find: find, emit: emit}
}

const (
	maxLinks = 4096
	maxHeld  = 24

	icmp, tcp, udp   = 1, 6, 17
	fin, syn, rst    = 1, 2, 4
	ack              = 16
	ethernetHeader   = 14
	typeIPv4         = 0x0800
	typeARP          = 0x0806
	dns, dhcp, dhcpc = 53, 67, 68
)

var be = binary.BigEndian

// linkKey is a connection as the guest sees it.
type linkKey struct {
	protocol byte
	port     uint16
	peer     netip.AddrPort
}

type link struct {
	flow     *netwatch.Flow // nil until it is allowed, and for incoming ones
	decided  bool
	denied   atomic.Bool
	incoming bool
	held     [][]byte // frames that wait for a decision
	first    []byte   // what the program sent so far, until its host is known
	next     uint32   // the TCP sequence number after first
	known    bool     // no need to look at the content any more
	last     time.Time
	closing  int // which sides have sent a FIN, as bits
}

// packet is one IPv4 packet in an Ethernet frame.
type packet struct {
	frame, ip, segment []byte // from the first byte of each header
	payload            []byte
	src, dst           netip.AddrPort
	protocol           byte
	flags              byte // of TCP
	seq, ack           uint32
	fragment           bool // not the first one, so without ports
}

func parse(frame []byte) (packet, bool) {
	p := packet{frame: frame}
	if len(frame) < ethernetHeader+20 || be.Uint16(frame[12:]) != typeIPv4 {
		return p, false
	}
	p.ip = frame[ethernetHeader:]
	header, total := int(p.ip[0]&15)*4, int(be.Uint16(p.ip[2:]))
	if p.ip[0]>>4 != 4 || header < 20 || total < header || total > len(p.ip) {
		return p, false
	}
	p.ip = p.ip[:total]
	p.protocol, p.segment = p.ip[9], p.ip[header:]
	src, dst := netip.AddrFrom4([4]byte(p.ip[12:])), netip.AddrFrom4([4]byte(p.ip[16:]))
	p.src, p.dst = netip.AddrPortFrom(src, 0), netip.AddrPortFrom(dst, 0)
	if be.Uint16(p.ip[6:])&0x1fff != 0 {
		p.fragment = true
		return p, true
	}
	size := map[byte]int{tcp: 20, udp: 8}[p.protocol]
	if len(p.segment) < size {
		return p, false
	}
	if size > 0 {
		p.src, p.dst = netip.AddrPortFrom(src, be.Uint16(p.segment)), netip.AddrPortFrom(dst, be.Uint16(p.segment[2:]))
	}
	if p.protocol == tcp {
		p.seq, p.ack, p.flags = be.Uint32(p.segment[4:]), be.Uint32(p.segment[8:]), p.segment[13]
		if size = int(p.segment[12]>>4) * 4; size < 20 || size > len(p.segment) {
			return p, false
		}
	}
	p.payload = p.segment[size:]
	return p, true
}

// Out decides about a frame from the guest. If it returns false, it has kept,
// answered or refused the frame. Frames that it kept may go to emit later.
func (f *Filter) Out(frame []byte) bool {
	if len(frame) >= ethernetHeader && be.Uint16(frame[12:]) == typeARP {
		return true
	}
	p, ok := parse(frame)
	if !ok {
		return false // also IPv6, which the connection does not have
	}
	switch {
	case p.fragment:
		return f.watch.MayConnect(p.dst.Addr())
	case p.protocol == udp && p.dst.Port() == dhcp && p.src.Port() == dhcpc:
		return true
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if p.protocol == udp && p.dst.Port() == dns && f.isServer(p.dst.Addr()) {
		return f.query(p)
	}
	key := linkKey{p.protocol, p.src.Port(), p.dst}
	l := f.links[key]
	if p.protocol == tcp && p.flags&(syn|ack) == syn && (l == nil || l.decided) || p.protocol != tcp && l == nil {
		f.remove(key)
		l = &link{held: [][]byte{bytes.Clone(frame)}, last: time.Now(), next: p.seq + 1}
		f.add(key, l)
		go f.decide(key, l)
		return false
	}
	if l == nil { // of a connection that was ended
		f.reset(p)
		return false
	}
	l.last = time.Now()
	switch {
	case !l.decided:
		if len(l.held) < maxHeld && p.flags&syn == 0 {
			l.held = append(l.held, bytes.Clone(frame))
		}
		return false
	case l.denied.Load():
		f.reset(p)
		return false
	case l.incoming:
		return true
	}
	if p.protocol == tcp && !l.known && len(p.payload) > 0 && !f.identify(l, p) {
		return false
	}
	if p.protocol != tcp || len(p.payload) > 0 {
		l.flow.Transferred(len(p.payload), 0)
	}
	f.ended(key, l, p.flags, 1)
	return true
}

// identify looks for the host name in what the program sends first, and holds
// that back until it is complete.
func (f *Filter) identify(l *link, p packet) bool {
	if p.seq != l.next {
		return false // a repetition of what is held
	}
	l.next += uint32(len(p.payload))
	l.first = append(l.first, p.payload...)
	name, more := netwatch.HostOf(l.first)
	if more && len(l.held) < maxHeld {
		l.held = append(l.held, bytes.Clone(p.frame))
		return false
	}
	held, sent := l.held, len(l.first)
	l.known, l.held, l.first = true, nil, nil
	if !l.flow.Identify(name) {
		f.reset(p)
		return false
	}
	if len(held) == 0 {
		return true
	}
	for _, frame := range append(held, bytes.Clone(p.frame)) { // in this order
		f.emit(false, frame)
	}
	l.flow.Transferred(sent, 0)
	return false
}

// decide finds the program behind a new connection and applies the policy.
func (f *Filter) decide(key linkKey, l *link) {
	protocol := map[byte]string{icmp: "icmp", tcp: "tcp", udp: "udp"}[key.protocol]
	app := f.find(protocol, key.port, key.peer)
	var flow *netwatch.Flow
	if f.watch.MayConnect(key.peer.Addr()) {
		// This runs while the watcher is locked, so it does no more than this.
		flow = f.watch.Open(app, protocol, key.peer, func() { l.denied.Store(true) })
	} else {
		f.watch.Refused(app, protocol, key.peer)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.links[key] != l {
		if flow != nil {
			flow.Close()
		}
		return
	}
	l.decided, l.flow = true, flow
	if flow == nil {
		l.denied.Store(true)
	}
	held := l.held
	l.held = nil
	for _, frame := range held {
		if p, _ := parse(frame); flow == nil {
			f.reset(p)
		} else {
			if key.protocol != tcp {
				flow.Transferred(len(p.payload), 0)
			}
			f.emit(false, frame)
		}
	}
}

// In looks at a frame from the network, which the guest gets in any case.
func (f *Filter) In(frame []byte) {
	p, ok := parse(frame)
	if !ok || p.fragment {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if p.protocol == udp && p.src.Port() == dhcp && p.dst.Port() == dhcpc {
		if s := dhcpServers(p.payload); len(s) > 0 {
			f.servers = s
		}
		return
	}
	if p.protocol == udp && p.src.Port() == dns && f.isServer(p.src.Addr()) {
		f.answer(p.payload)
		return
	}
	key := linkKey{p.protocol, p.dst.Port(), p.src}
	l := f.links[key]
	if l == nil {
		if p.protocol != tcp || p.flags&(syn|ack) == syn {
			f.add(key, &link{decided: true, incoming: true, last: time.Now()})
		}
		return
	}
	l.last = time.Now()
	if l.flow != nil && len(p.payload) > 0 {
		l.flow.Transferred(0, len(p.payload))
	}
	f.ended(key, l, p.flags, 2)
}

// ended follows the end of a TCP connection.
func (f *Filter) ended(key linkKey, l *link, flags byte, side int) {
	if key.protocol != tcp {
		return
	}
	if flags&fin != 0 {
		l.closing |= side
	}
	if flags&rst != 0 {
		f.remove(key)
	}
}

func (f *Filter) add(key linkKey, l *link) {
	const both = 3
	if len(f.links) >= maxLinks || time.Since(f.swept) > 10*time.Second {
		f.swept = time.Now()
		var oldest linkKey
		last := time.Now()
		for k, o := range f.links {
			limit := 24 * time.Hour
			if k.protocol != tcp || o.closing == both {
				limit = time.Minute
			}
			if time.Since(o.last) > limit {
				f.remove(k)
			} else if o.last.Before(last) {
				oldest, last = k, o.last
			}
		}
		if len(f.links) >= maxLinks {
			f.remove(oldest)
		}
	}
	if f.links == nil {
		f.links = map[linkKey]*link{}
	}
	f.links[key] = l
}

func (f *Filter) remove(key linkKey) {
	if l := f.links[key]; l != nil && l.flow != nil {
		l.flow.Close()
	}
	delete(f.links, key)
}

// Close ends all connections.
func (f *Filter) Close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for k := range f.links {
		f.remove(k)
	}
}

func (f *Filter) isServer(a netip.Addr) bool { return f.servers[a] || f.watch.IsServer(a) }

// query answers a DNS question for a name that has a fixed address, or that
// may not be looked up. It returns true for all others.
func (f *Filter) query(p packet) bool {
	var m dnsmessage.Message
	if m.Unpack(p.payload) != nil || m.Response || len(m.Questions) != 1 {
		return false
	}
	q := m.Questions[0]
	addrs, ok := f.watch.LookUp(hostName(q.Name))
	if ok {
		return true
	}
	reply := dnsmessage.Message{
		Header:    dnsmessage.Header{ID: m.ID, Response: true, RecursionDesired: m.RecursionDesired, RecursionAvailable: true},
		Questions: m.Questions,
	}
	for _, a := range addrs {
		if q.Type == dnsmessage.TypeA && a.Is4() {
			reply.Answers = append(reply.Answers, dnsmessage.Resource{
				Header: dnsmessage.ResourceHeader{Name: q.Name, Type: q.Type, Class: q.Class, TTL: 1},
				Body:   &dnsmessage.AResource{A: a.As4()},
			})
		}
	}
	body, err := reply.Pack()
	if err != nil {
		return false
	}
	segment := make([]byte, 8, 8+len(body))
	be.PutUint16(segment, p.dst.Port())
	be.PutUint16(segment[2:], p.src.Port())
	be.PutUint16(segment[4:], uint16(8+len(body))) // UDP over IPv4 needs no checksum
	f.reply(p, append(segment, body...))
	return false
}

// answer learns the addresses of names.
func (f *Filter) answer(payload []byte) {
	var m dnsmessage.Message
	if m.Unpack(payload) != nil || !m.Response || len(m.Questions) != 1 {
		return
	}
	var addrs []netip.Addr
	for _, a := range m.Answers {
		if r, ok := a.Body.(*dnsmessage.AResource); ok {
			addrs = append(addrs, netip.AddrFrom4(r.A))
		}
	}
	f.watch.Learn(hostName(m.Questions[0].Name), addrs)
}

func hostName(n dnsmessage.Name) string {
	return string(bytes.ToLower(bytes.TrimSuffix(n.Data[:n.Length], []byte("."))))
}

// dhcpServers reads the DNS servers from a DHCP answer.
func dhcpServers(b []byte) map[netip.Addr]bool {
	const options, serversOption, end = 240, 6, 255
	if len(b) < options {
		return nil
	}
	servers := map[netip.Addr]bool{}
	for b = b[options:]; len(b) >= 2 && b[0] != end; {
		if b[0] == 0 {
			b = b[1:]
			continue
		}
		n := int(b[1])
		if len(b) < 2+n {
			break
		}
		if b[0] == serversOption {
			for v := b[2 : 2+n]; len(v) >= 4; v = v[4:] {
				servers[netip.AddrFrom4([4]byte(v))] = true
			}
		}
		b = b[2+n:]
	}
	return servers
}

// reset tells the program that its connection is refused.
func (f *Filter) reset(p packet) {
	if p.protocol != tcp || p.flags&rst != 0 {
		return
	}
	next := p.seq + uint32(len(p.payload))
	if p.flags&(syn|fin) != 0 {
		next++
	}
	s := make([]byte, 20)
	be.PutUint16(s, p.dst.Port())
	be.PutUint16(s[2:], p.src.Port())
	be.PutUint32(s[4:], p.ack)
	be.PutUint32(s[8:], next)
	s[12], s[13] = 5<<4, rst|ack
	pseudo := append(append([]byte{}, p.ip[12:20]...), 0, tcp, 0, 20)
	be.PutUint16(s[16:], checksum(append(pseudo, s...)))
	f.reply(p, s)
}

// reply sends a segment back to where p came from.
func (f *Filter) reply(p packet, segment []byte) {
	const ttl = 64
	out := make([]byte, 0, ethernetHeader+20+len(segment))
	out = append(append(append(out, p.frame[6:12]...), p.frame[:6]...), p.frame[12:14]...)
	ip := make([]byte, 20)
	ip[0], ip[8], ip[9] = 4<<4|5, ttl, p.protocol
	be.PutUint16(ip[2:], uint16(20+len(segment)))
	copy(ip[12:], p.ip[16:20])
	copy(ip[16:], p.ip[12:16])
	be.PutUint16(ip[10:], checksum(ip))
	f.emit(true, append(append(out, ip...), segment...))
}

func checksum(b []byte) uint16 {
	var sum uint32
	for ; len(b) >= 2; b = b[2:] {
		sum += uint32(be.Uint16(b))
	}
	if len(b) > 0 {
		sum += uint32(b[0]) << 8
	}
	for sum>>16 != 0 {
		sum = sum&0xffff + sum>>16
	}
	return ^uint16(sum)
}
