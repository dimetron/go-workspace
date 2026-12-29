package natwatch

import (
	"context"
	"errors"
	"math/rand/v2"
	"net"
	"net/netip"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"go-workspace/internal/phonelink"
)

// lookuper finds the addresses of a name. network is ip or ip4.
type lookuper interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

type dialer = func(ctx context.Context, network, address string) (net.Conn, error)

// plainResolver asks DNS servers and nothing else. Go's own resolver reads files
// and the name of the computer at any time. On Linux gvx has locked the process
// down by then, and the kernel ends it for that.
type plainResolver struct {
	dial dialer // to the server whose turn it is, whatever the address
}

const (
	dnsTries   = 3
	dnsTimeout = 5 * time.Second
)

func (r *plainResolver) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	name, err := dnsmessage.NewName(host)
	if err != nil {
		return nil, err
	}
	types := []dnsmessage.Type{dnsmessage.TypeA, dnsmessage.TypeAAAA}
	if network == "ip4" {
		types = types[:1]
	}
	type answer struct {
		addrs []netip.Addr
		err   error
	}
	answers := make([]chan answer, len(types))
	for i, t := range types {
		answers[i] = make(chan answer, 1)
		go func() {
			addrs, err := r.ask(ctx, name, t)
			answers[i] <- answer{addrs, err}
		}()
	}
	var all []netip.Addr
	var failed error
	for _, c := range answers {
		a := <-c
		all, failed = append(all, a.addrs...), errors.Join(failed, a.err)
	}
	if len(all) > 0 {
		return all, nil
	}
	if failed == nil {
		failed = &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	return nil, failed
}

func (r *plainResolver) ask(ctx context.Context, name dnsmessage.Name, t dnsmessage.Type) (addrs []netip.Addr, err error) {
	for range dnsTries {
		var again bool
		if addrs, again, err = r.askOnce(ctx, name, t); !again || ctx.Err() != nil {
			break
		}
	}
	return addrs, err
}

// askOnce says whether another server may know more.
func (r *plainResolver) askOnce(ctx context.Context, name dnsmessage.Name, t dnsmessage.Type) (addrs []netip.Addr, again bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, dnsTimeout)
	defer cancel()
	q := dnsmessage.Message{Header: dnsmessage.Header{ID: uint16(rand.Uint32()), RecursionDesired: true},
		Questions: []dnsmessage.Question{{Name: name, Type: t, Class: dnsmessage.ClassINET}}}
	query, err := q.Pack()
	if err != nil {
		return nil, false, err
	}
	reply, err := phonelink.Ask(ctx, r.dial, []netip.Addr{netip.IPv4Unspecified()}, 53, query)
	if err != nil {
		return nil, true, err
	}
	var m dnsmessage.Message
	if err := m.Unpack(reply); err != nil {
		return nil, true, err
	}
	if m.ID != q.ID || !m.Response {
		return nil, true, errors.New("the DNS server answered something else")
	}
	switch m.RCode {
	case dnsmessage.RCodeSuccess, dnsmessage.RCodeNameError:
	default:
		return nil, true, errors.New("the DNS server answered " + m.RCode.String())
	}
	for _, a := range m.Answers { // with those of the names that it is an alias of
		switch b := a.Body.(type) {
		case *dnsmessage.AResource:
			addrs = append(addrs, netip.AddrFrom4(b.A))
		case *dnsmessage.AAAAResource:
			addrs = append(addrs, netip.AddrFrom16(b.AAAA))
		}
	}
	return addrs, false, nil
}
