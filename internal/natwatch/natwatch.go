// Package natwatch puts a netwatch.Watcher between a gvx guest and the Mac's
// network. It runs in the process that is the guest's kernel, so programs in
// the guest cannot get around it, whatever their rights.
package natwatch

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"z.gfire.dev/gvx/pkg/gvx"
	"z.gfire.dev/gvx/pkg/netbackend"

	"go-workspace/internal/netwatch"
	"go-workspace/internal/phonelink"
)

const (
	reportEvery  = time.Second
	ownerTimeout = 10 * time.Second
)

var gateway = netip.MustParseAddr(netbackend.HostGatewayIPv4)

// hooks connects a watcher to gvx.
type hooks struct {
	watch    *netwatch.Watcher
	owners   *owners
	resolver lookuper
	via      string // the way out, for the reports; empty for the Mac's own network
	closed   uint16 // a port of the Mac that the guest must not reach, or 0
	network  string // which addresses a name lookup asks for: ip, or ip4

	mu  sync.Mutex
	udp map[udpFlow]*udpOwner
}

// udpFlow is a port in the guest, or 0 if it is not known, and where it sends to.
type udpFlow struct {
	from uint16
	to   netip.AddrPort
}

// udpOwner is the program behind a flow, once it is found.
type udpOwner struct {
	by   *netwatch.Process // nil if there is none
	done bool
	at   time.Time
}

// Attach adds the hooks to cfg. configs delivers a netwatch.Config as JSON on
// each line, and the first one is read before Attach returns. Records are written
// to reports, one JSON array on each line. Without NAT there is nothing to watch.
// closed is a port of the Mac itself that the guest never reaches, or 0.
func Attach(cfg *gvx.Config, configs io.Reader, reports io.Writer, closed uint16) error {
	if cfg.NetworkMode != gvx.NetModeNAT && cfg.NetworkMode != gvx.NetModeNone {
		return errors.New("only --net=nat and --net=none can be watched")
	}
	lines := bufio.NewScanner(configs)
	lines.Buffer(nil, 4<<20)
	watch := netwatch.New()
	next := func() error {
		if !lines.Scan() {
			return errors.Join(lines.Err(), io.ErrUnexpectedEOF)
		}
		var c netwatch.Config
		err := json.Unmarshal(lines.Bytes(), &c)
		if err == nil {
			c, err = c.Normalize()
		}
		if err == nil {
			watch.Configure(c)
		}
		return err
	}
	if err := next(); err != nil {
		return fmt.Errorf("network configuration: %w", err)
	}
	go func() {
		// Without the app no newer one comes, and the last one stays.
		for !errors.Is(next(), io.ErrUnexpectedEOF) {
		}
	}()
	go func() {
		out := json.NewEncoder(reports)
		for range time.Tick(reportEvery) {
			if r := watch.Take(); len(r) > 0 && out.Encode(r) != nil {
				return
			}
		}
	}()

	// This file cannot be read any more once gvx has locked the process down.
	servers := nameservers()
	h := &hooks{watch: watch, owners: &owners{watch: watch}, resolver: newResolver(watch, servers), closed: closed, network: "ip", udp: map[udpFlow]*udpOwner{}}
	cfg.Extensions = append(cfg.Extensions, h.owners)
	if cfg.NetworkMode == gvx.NetModeNone {
		return nil
	}
	nic, err := newPhone(watch, h.owners)
	if err != nil {
		return err
	}
	cfg.ExtraLinks = append(cfg.ExtraLinks, nic)
	cfg.LookupHost = h.lookUp
	cfg.TCPEgressFilter, cfg.TCPEgressReset = h.tcp, true
	// This does not tell the source, so that the program of a socket that is not
	// connected stays unknown.
	cfg.UDPEgressFilter = func(dst netip.AddrPort) bool { return h.datagram(netip.AddrPort{}, dst) }
	cfg.StreamInterceptor = h.relay
	return nil
}

func nameservers() []string {
	b, _ := os.ReadFile("/etc/resolv.conf")
	var out []string
	for line := range strings.Lines(string(b)) {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == "nameserver" {
			out = append(out, net.JoinHostPort(f[1], "53"))
		}
	}
	return out
}

// newResolver asks the chosen servers in turn, or else those of the Mac,
// whatever Go finds in its configuration.
func newResolver(watch *netwatch.Watcher, macServers []string) lookuper {
	var turn atomic.Uint32
	return lookupBy(func(ctx context.Context, network, _ string) (net.Conn, error) {
		servers := macServers
		if chosen := watch.Servers(); len(chosen) > 0 {
			servers = nil
			for _, a := range chosen {
				servers = append(servers, netip.AddrPortFrom(a, 53).String())
			}
		}
		if len(servers) == 0 {
			return nil, errors.New("the Mac has no DNS server")
		}
		var d net.Dialer
		return d.DialContext(ctx, network, servers[int(turn.Add(1)-1)%len(servers)])
	})
}

// errForward has gvx send the question to the Mac's DNS servers unchanged.
var errForward = phonelink.ErrForward

func (h *hooks) lookUp(ctx context.Context, host string) ([]netip.Addr, error) {
	host = strings.TrimSuffix(host, ".")
	if addrs, ok := h.watch.LookUp(host); !ok {
		return addrs, nil
	}
	addrs, err := h.resolver.LookupNetIP(ctx, h.network, host+".")
	if err != nil {
		if ctx.Err() != nil {
			return nil, err
		}
		return nil, errForward // it may still have records of other types
	}
	for i := range addrs {
		addrs[i] = addrs[i].Unmap()
	}
	h.watch.Learn(host, addrs)
	return addrs, nil
}

func (h *hooks) isClosed(dst netip.AddrPort) bool {
	a := dst.Addr().Unmap()
	return h.closed != 0 && dst.Port() == h.closed && (a == gateway || a.IsLoopback() || a.IsUnspecified())
}

// tcp decides about a connection before the Mac opens it.
func (h *hooks) tcp(dst netip.AddrPort) bool {
	if h.watch.MayConnect(dst.Addr()) && !h.isClosed(dst) {
		return true
	}
	h.watch.Refused(h.via, h.owners.connecting(), "tcp", dst)
	return false
}

// datagram decides about a UDP flow. gvx asks once for a flow that is allowed
// and for each datagram of a denied one.
func (h *hooks) datagram(src, dst netip.AddrPort) bool {
	flow := udpFlow{src.Port(), dst}
	may, appRules := h.watch.MayConnect(dst.Addr()), h.watch.HasAppRules()
	h.mu.Lock()
	o := h.udp[flow]
	if o == nil || o.done && time.Since(o.at) > ownerTimeout {
		for k, old := range h.udp {
			if old.done && time.Since(old.at) > ownerTimeout {
				delete(h.udp, k)
			}
		}
		o = &udpOwner{}
		h.udp[flow] = o
		go func() {
			by := h.owners.find("udp", flow.from, dst)
			h.mu.Lock()
			o.by, o.done, o.at = by, true, time.Now()
			h.mu.Unlock()
			if !may {
				h.watch.Refused(h.via, by, "udp", dst)
			} else if !appRules {
				h.note(by, dst)
			}
		}()
	}
	by, known := o.by, o.done
	h.mu.Unlock()
	switch {
	case !may:
		if known {
			h.watch.Refused(h.via, by, "udp", dst)
		}
		return false
	case !appRules:
		if known {
			h.note(by, dst)
		}
		return true
	}
	// Rules for programs need the answer first. The sender repeats a datagram
	// that gets no reply.
	return known && h.note(by, dst)
}

func (h *hooks) note(by *netwatch.Process, dst netip.AddrPort) bool {
	f := h.watch.Open(h.via, "", by, "udp", dst, nil)
	if f == nil {
		return false
	}
	f.Close()
	return true
}

// relay copies a connection both ways. It holds back what the program sends
// first until the host name in it is checked.
func (h *hooks) relay(ctx context.Context, dst string, guest, host net.Conn) error {
	to, err := netip.ParseAddrPort(dst)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { guest.Close(); host.Close() })
	defer stop()

	var port uint16
	if from, err := netip.ParseAddrPort(guest.RemoteAddr().String()); err == nil {
		port = from.Port()
	}
	var local string
	if a, err := netip.ParseAddrPort(host.LocalAddr().String()); err == nil {
		local = a.Addr().String()
	}
	flow := h.watch.Open(h.via, local, h.owners.find("tcp", port, to), "tcp", to, cancel)
	if flow == nil {
		return nil
	}
	defer flow.Close()

	var both sync.WaitGroup
	both.Go(func() {
		first := make([]byte, 0, 4096)
		for {
			if len(first) == cap(first) {
				first = append(first, 0)[:len(first)]
			}
			n, err := guest.Read(first[len(first):cap(first)])
			first = first[:len(first)+n]
			name, more := netwatch.HostOf(first)
			if err == nil && (more || n == 0) {
				continue
			}
			if len(first) > 0 && !flow.Identify(name) {
				return
			}
			if _, werr := host.Write(first); werr != nil {
				cancel()
				return
			}
			flow.Transferred(len(first), 0)
			if err != nil {
				finish(host, err, cancel)
				return
			}
			break
		}
		_, err := io.Copy(host, counter{guest, func(n int) { flow.Transferred(n, 0) }})
		finish(host, err, cancel)
	})
	both.Go(func() {
		_, err := io.Copy(guest, counter{host, func(n int) { flow.Transferred(0, n) }})
		finish(guest, err, cancel)
	})
	both.Wait()
	return nil
}

// finish passes on that one side has sent everything, or ends both.
func finish(to net.Conn, err error, cancel func()) {
	if c, ok := to.(interface{ CloseWrite() error }); ok && (err == nil || err == io.EOF) && c.CloseWrite() == nil {
		return
	}
	cancel()
}

type counter struct {
	io.Reader
	count func(int)
}

func (c counter) Read(b []byte) (int, error) {
	n, err := c.Reader.Read(b)
	if n > 0 {
		c.count(n)
	}
	return n, err
}
