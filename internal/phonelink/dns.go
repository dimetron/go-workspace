package phonelink

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"z.gfire.dev/gvx/pkg/tcpip/adapters/gonet"
	"z.gfire.dev/gvx/pkg/tcpip/transport/tcp"
	"z.gfire.dev/gvx/pkg/waiter"
)

// dnsUDP answers the questions that arrive on one flow to the gateway.
func (l *Link) dnsUDP(c *gonet.UDPConn) {
	defer c.Close()
	buf := make([]byte, maxDNS)
	for {
		c.SetReadDeadline(time.Now().Add(30 * time.Second))
		n, err := c.Read(buf)
		if err != nil {
			return
		}
		query := append([]byte(nil), buf[:n]...)
		go func() {
			ctx, cancel := context.WithTimeout(l.ctx, dnsTimeout)
			defer cancel()
			if reply := l.answer(ctx, query); reply != nil {
				c.Write(reply)
			}
		}()
	}
}

// dnsTCP does the same over a TCP connection, with a length before each message.
func (l *Link) dnsTCP(r *tcp.ForwarderRequest) {
	var wq waiter.Queue
	ep, err := r.CreateEndpoint(&wq)
	if err != nil {
		r.Complete(true)
		return
	}
	r.Complete(false)
	c := gonet.NewTCPConn(&wq, ep)
	defer c.Close()
	for {
		var size [2]byte
		c.SetReadDeadline(time.Now().Add(30 * time.Second))
		if _, err := io.ReadFull(c, size[:]); err != nil {
			return
		}
		query := make([]byte, binary.BigEndian.Uint16(size[:]))
		if _, err := io.ReadFull(c, query); err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(l.ctx, dnsTimeout)
		reply := l.answer(ctx, query)
		cancel()
		if reply == nil || len(reply) > 0xffff {
			return
		}
		binary.BigEndian.PutUint16(size[:], uint16(len(reply)))
		if _, err := c.Write(append(size[:], reply...)); err != nil {
			return
		}
	}
}

// answer returns the reply to one question, or nil to send none. Questions
// for addresses go to LookUp, which applies the rules for names, and the rest
// goes to the phone's servers unchanged.
func (l *Link) answer(ctx context.Context, query []byte) []byte {
	var p dnsmessage.Parser
	head, err := p.Start(query)
	if err != nil || head.Response {
		return nil
	}
	q, err := p.Question()
	if err != nil {
		return failure(head, nil, dnsmessage.RCodeFormatError)
	}
	if _, err := p.Question(); err == nil {
		return l.exchange(ctx, query, head, q) // several questions: not ours to split
	}
	if q.Class != dnsmessage.ClassINET || q.Type != dnsmessage.TypeA && q.Type != dnsmessage.TypeAAAA || l.hooks.LookUp == nil {
		return l.exchange(ctx, query, head, q)
	}
	addrs, err := l.hooks.LookUp(ctx, strings.TrimSuffix(q.Name.String(), "."))
	switch {
	case errors.Is(err, ErrForward):
		return l.exchange(ctx, query, head, q)
	case err != nil:
		if ctx.Err() != nil {
			return nil
		}
		return failure(head, &q, dnsmessage.RCodeServerFailure)
	}
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: head.ID, Response: true, RecursionDesired: head.RecursionDesired, RecursionAvailable: true})
	b.EnableCompression()
	if b.StartQuestions() != nil || b.Question(q) != nil || b.StartAnswers() != nil {
		return nil
	}
	if q.Type == dnsmessage.TypeA { // there is no IPv6 on this link
		for _, a := range addrs {
			if a = a.Unmap(); a.Is4() {
				if b.AResource(dnsmessage.ResourceHeader{Name: q.Name, Class: dnsmessage.ClassINET, TTL: 60}, dnsmessage.AResource{A: a.As4()}) != nil {
					return nil
				}
			}
		}
	}
	reply, err := b.Finish()
	if err != nil {
		return nil
	}
	return reply
}

func (l *Link) exchange(ctx context.Context, query []byte, head dnsmessage.Header, q dnsmessage.Question) []byte {
	if l.hooks.Exchange == nil {
		return failure(head, &q, dnsmessage.RCodeRefused)
	}
	reply, err := l.hooks.Exchange(ctx, query)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return failure(head, &q, dnsmessage.RCodeServerFailure)
	}
	return reply
}

func failure(head dnsmessage.Header, q *dnsmessage.Question, code dnsmessage.RCode) []byte {
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: head.ID, Response: true, RecursionDesired: head.RecursionDesired, RecursionAvailable: true, RCode: code})
	if q != nil && b.StartQuestions() == nil {
		b.Question(*q)
	}
	reply, err := b.Finish()
	if err != nil {
		return nil
	}
	return reply
}

// Ask sends one DNS message to a server over the given dialer, by UDP, and by
// TCP if the answer was cut short. It is what Exchange usually is.
func Ask(ctx context.Context, dial func(ctx context.Context, network, address string) (net.Conn, error), servers []netip.Addr, port uint16, query []byte) ([]byte, error) {
	var last error = errors.New("the phone has no DNS server")
	for _, s := range servers {
		reply, err := askOne(ctx, dial, netip.AddrPortFrom(s, port).String(), query)
		if err == nil {
			return reply, nil
		}
		last = err
		if ctx.Err() != nil {
			break
		}
	}
	return nil, last
}

func askOne(ctx context.Context, dial func(ctx context.Context, network, address string) (net.Conn, error), server string, query []byte) ([]byte, error) {
	c, err := dial(ctx, "udp4", server)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	if d, ok := ctx.Deadline(); ok {
		c.SetDeadline(d)
	}
	if _, err := c.Write(query); err != nil {
		return nil, err
	}
	buf := make([]byte, maxDNS)
	n, err := c.Read(buf)
	if err != nil {
		return nil, err
	}
	reply := buf[:n]
	if n >= 4 && reply[2]&0x02 != 0 { // truncated: ask again over TCP
		t, err := dial(ctx, "tcp4", server)
		if err != nil {
			return reply, nil
		}
		defer t.Close()
		if d, ok := ctx.Deadline(); ok {
			t.SetDeadline(d)
		}
		msg := binary.BigEndian.AppendUint16(nil, uint16(len(query)))
		if _, err := t.Write(append(msg, query...)); err != nil {
			return reply, nil
		}
		var size [2]byte
		if _, err := io.ReadFull(t, size[:]); err != nil {
			return reply, nil
		}
		full := make([]byte, binary.BigEndian.Uint16(size[:]))
		if _, err := io.ReadFull(t, full); err != nil {
			return reply, nil
		}
		return full, nil
	}
	return reply, nil
}
