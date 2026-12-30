package guest

import (
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go-workspace/internal/control"
)

// Port is a TCP port of a service or pod in the k3s cluster of a workspace.
type Port struct {
	Kind      string `json:"kind"` // service or pod
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Port      int    `json:"port"`
	Label     string `json:"label,omitempty"`  // the name of the port
	Scheme    string `json:"scheme,omitempty"` // http or https if it looks like it
}

// Forward leads from a port of this Mac to one in the cluster.
type Forward struct {
	Port
	Local   int    `json:"local"`             // on 127.0.0.1
	Kept    bool   `json:"kept"`              // it opens with the workspace
	Problem string `json:"problem,omitempty"` // why the last connection failed
}

// Ports is what can be forwarded and what is.
type Ports struct {
	Ports    []Port    `json:"ports"`
	Forwards []Forward `json:"forwards"`
}

const (
	kubectlTimeout = 15 * time.Second
	reachTimeout   = 5 * time.Second // to one address
	patience       = 8 * time.Second // while a pod is replaced
)

// kubeName is what Kubernetes accepts as a name, so it cannot be an option.
var kubeName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]{0,251}[a-z0-9])?$`)

func (p Port) String() string { return fmt.Sprintf("%s/%s, port %d", p.Namespace, p.Name, p.Port) }

func (p Port) check() error {
	if p.Kind != "service" && p.Kind != "pod" || !kubeName.MatchString(p.Name) || !kubeName.MatchString(p.Namespace) || p.Port < 1 || p.Port > 65535 {
		return errors.New("this is not a port of a service or pod")
	}
	return nil
}

// forward is an open listener on this Mac.
type forward struct {
	guest    *Guest
	proc     *Process
	listener net.Listener
	Forward  // Problem is guarded by mu

	resolving sync.Mutex // held while asking the cluster for the address
	mu        sync.Mutex
	address   netip.AddrPort
	resolved  time.Time // when the cluster was last asked
	missing   error     // what it said, if there is no address
	closed    bool
	conns     map[net.Conn]struct{}
}

// forwards are those of one guest.
type forwards struct {
	opening sync.Mutex // held while kept ones are opened or one is stopped

	mu      sync.Mutex
	open    []*forward
	waiting map[int]string // why a kept one is not open, by its port on this Mac
}

// kubeObject has the parts of services and pods that matter here.
type kubeObject struct {
	Kind     string
	Metadata struct{ Name, Namespace string }
	Spec     struct {
		ClusterIP string
		Ports     []struct {
			Name, Protocol, AppProtocol string
			Port                        int
		}
		Containers []struct {
			Ports []struct {
				Name, Protocol string
				ContainerPort  int
			}
		}
	}
	Status struct{ Phase, PodIP string }
}

// kubectl asks the cluster of a running guest. It uses no shell.
func (g *Guest) kubectl(ctx context.Context, p *Process, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, kubectlTimeout)
	defer cancel()
	cmd := g.Command(ctx, p, append([]string{"kubectl", "--request-timeout=10s"}, args...)...)
	stderr := &Tail{Max: 4096}
	cmd.Stderr = stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, errors.New(Explain(stderr.String()))
	}
	return out, nil
}

// Ports lists the TCP ports of the cluster's services and running pods.
func (g *Guest) Ports(ctx context.Context) (Ports, error) {
	p := g.Current()
	if p == nil {
		return Ports{}, errors.New("the workspace is not running")
	}
	out, err := g.kubectl(ctx, p, "get", "services,pods", "--all-namespaces", "-o", "json")
	if err != nil {
		return Ports{}, err
	}
	ports, err := parsePorts(out)
	return Ports{ports, g.Forwards()}, err
}

func parsePorts(b []byte) ([]Port, error) {
	var l struct{ Items []kubeObject }
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, errors.New("the cluster gave no usable answer")
	}
	ports := []Port{}
	for _, o := range l.Items {
		p := Port{Kind: strings.ToLower(o.Kind), Namespace: o.Metadata.Namespace, Name: o.Metadata.Name}
		add := func(name, protocol, hint string, number int) {
			p.Port, p.Label, p.Scheme = number, name, scheme(hint+" "+name, number)
			if cmp.Or(protocol, "TCP") == "TCP" && p.check() == nil && !slices.Contains(ports, p) {
				ports = append(ports, p)
			}
		}
		switch {
		case o.Kind == "Service" && o.address().IsValid(): // others only stand for their pods
			for _, s := range o.Spec.Ports {
				add(s.Name, s.Protocol, s.AppProtocol, s.Port)
			}
		case o.Kind == "Pod" && o.Status.Phase == "Running":
			for _, c := range o.Spec.Containers {
				for _, s := range c.Ports {
					add(s.Name, s.Protocol, "", s.ContainerPort)
				}
			}
		}
	}
	slices.SortStableFunc(ports, func(a, b Port) int {
		return cmp.Or(strings.Compare(a.Namespace, b.Namespace), -strings.Compare(a.Kind, b.Kind), strings.Compare(a.Name, b.Name), cmp.Compare(a.Port, b.Port))
	})
	return ports, nil
}

func (o kubeObject) address() netip.Addr {
	a, _ := netip.ParseAddr(o.Spec.ClusterIP) // "None" for a headless service
	if o.Kind == "Pod" {
		a, _ = netip.ParseAddr(o.Status.PodIP)
	}
	return a
}

// scheme guesses whether a port speaks HTTP.
func scheme(hints string, port int) string {
	hints = strings.ToLower(hints)
	switch {
	case strings.Contains(hints, "https"), port == 443, port == 8443:
		return "https"
	case strings.Contains(hints, "http"), strings.Contains(hints, "web"), slices.Contains([]int{80, 3000, 5000, 8000, 8080, 8888, 9090}, port):
		return "http"
	}
	return ""
}

// Forward opens a port on 127.0.0.1 of this Mac that leads to target. If local
// is 0, it is the same port if that is free, or else any free one.
func (g *Guest) Forward(ctx context.Context, target Port, local int) (Forward, error) {
	if err := target.check(); err != nil {
		return Forward{}, err
	}
	if local < 0 || local > 65535 {
		return Forward{}, errors.New("a port is a number from 1 to 65535")
	}
	p := g.Current()
	if p == nil {
		return Forward{}, errors.New("the workspace is not running")
	}
	f := &forward{guest: g, proc: p, Forward: Forward{Port: target}, conns: map[net.Conn]struct{}{}}
	if err := f.resolve(ctx, time.Now()); err != nil {
		return Forward{}, err
	}
	var err error
	if f.listener, err = listenLocal(cmp.Or(local, target.Port)); err != nil && local == 0 {
		f.listener, err = net.Listen("tcp4", "127.0.0.1:0")
	}
	if err != nil {
		return Forward{}, err
	}
	f.Local = f.listener.Addr().(*net.TCPAddr).Port
	g.open(f)
	return f.Forward, nil
}

// open lets f take connections until it is stopped or its guest ends.
func (g *Guest) open(f *forward) {
	g.forwards.mu.Lock()
	g.forwards.open = append(g.forwards.open, f)
	g.forwards.mu.Unlock()
	go f.serve()
	go func() { // the port goes away with the guest
		<-f.proc.done
		g.forwards.stop(func(o *forward) bool { return o == f })
	}()
}

// listenLocal opens a port on 127.0.0.1 unless a program uses it. macOS would
// let us take it from one that listens on all addresses, so ask first.
func listenLocal(port int) (net.Listener, error) {
	inUse := fmt.Errorf("port %d is in use on %s, choose another one", port, HostName)
	for _, host := range []string{"127.0.0.1", "::1"} {
		if c, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), time.Second); err == nil {
			c.Close()
			return nil, inUse
		}
	}
	l, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	switch {
	case portInUse(err):
		return nil, inUse
	case portReserved(err):
		return nil, fmt.Errorf("this system reserves port %d, choose one from 1024", port)
	}
	return l, err
}

// StopForward closes a port and its connections.
func (g *Guest) StopForward(local int) {
	g.forwards.opening.Lock()
	defer g.forwards.opening.Unlock()
	g.forwards.stop(func(f *forward) bool { return f.Local == local })
}

func (fs *forwards) stop(which func(*forward) bool) {
	fs.mu.Lock()
	var ended []*forward
	fs.open = slices.DeleteFunc(fs.open, func(f *forward) bool {
		if which(f) {
			ended = append(ended, f)
			return true
		}
		return false
	})
	fs.mu.Unlock()
	for _, f := range ended {
		f.close()
	}
}

func (fs *forwards) stopAll() { fs.stop(func(*forward) bool { return true }) }

// at returns the open forward with a port of this Mac, or nil.
func (fs *forwards) at(local int) *forward {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if i := slices.IndexFunc(fs.open, func(f *forward) bool { return f.Local == local }); i >= 0 {
		return fs.open[i]
	}
	return nil
}

func (fs *forwards) list() []Forward {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	out := []Forward{}
	for _, f := range fs.open {
		f.mu.Lock()
		out = append(out, f.Forward)
		f.mu.Unlock()
	}
	return out
}

func (f *forward) close() {
	f.listener.Close()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	for c := range f.conns {
		c.Close()
	}
}

func (f *forward) serve() {
	for {
		c, err := f.listener.Accept()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil { // out of files, for example
			time.Sleep(100 * time.Millisecond)
			continue
		}
		go f.carry(c, c, func(error) {})
	}
}

// carry connects the client c, whose data comes from in, and closes it at the
// end. It calls answer when it knows whether the target can be reached.
func (f *forward) carry(c net.Conn, in io.Reader, answer func(error)) {
	defer c.Close()
	f.mu.Lock()
	closed := f.closed
	if !closed {
		f.conns[c] = struct{}{}
	}
	f.mu.Unlock()
	if closed {
		return
	}
	defer func() {
		f.mu.Lock()
		delete(f.conns, c)
		f.mu.Unlock()
	}()
	to, err := f.connect()
	answer(err)
	if err != nil {
		return
	}
	defer to.Close()
	go func() {
		io.Copy(to, in)
		to.CloseWrite()
	}()
	io.Copy(c, to)
	control.CloseWrite(c)
}

// connect opens a connection to the target. A pod that restarted has another address, so if
// the known one does not answer, it asks for the address again. A service has
// no pod for a moment then, so it also tries for a while.
func (f *forward) connect() (*net.UnixConn, error) {
	began := time.Now()
	to, err := f.reach()
	for err != nil {
		if missing := f.resolve(context.Background(), began); missing != nil {
			err = missing
			break
		}
		if to, err = f.reach(); err == nil || time.Since(began) > patience {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	f.mu.Lock()
	f.Problem = ""
	if err != nil {
		f.Problem = err.Error()
	}
	f.mu.Unlock()
	return to, err
}

// resolve asks the cluster for the current address of the target, unless
// another connection has done so after since.
func (f *forward) resolve(ctx context.Context, since time.Time) error {
	f.resolving.Lock()
	defer f.resolving.Unlock()
	f.mu.Lock()
	resolved, missing := f.resolved, f.missing
	f.mu.Unlock()
	if resolved.After(since) {
		return missing
	}
	address, err := f.lookUp(ctx)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.address, f.missing, f.resolved = address, err, time.Now()
	return err
}

func (f *forward) lookUp(ctx context.Context) (netip.AddrPort, error) {
	// The answer to "get" names what is missing.
	out, err := f.guest.kubectl(ctx, f.proc, "get", f.Kind, f.Name, "--namespace", f.Namespace, "-o", "json")
	if err != nil {
		return netip.AddrPort{}, errors.New(strings.TrimPrefix(err.Error(), "Error from server (NotFound): "))
	}
	var o kubeObject
	if json.Unmarshal(out, &o) != nil || !o.address().Is4() {
		return netip.AddrPort{}, fmt.Errorf("%s %s/%s has no address now", f.Kind, f.Namespace, f.Name)
	}
	return netip.AddrPortFrom(o.address(), uint16(f.Port.Port)), nil
}

// reach connects to the target through the SOCKS proxy that runs in every
// guest and follows its routes, which include those of the cluster.
func (f *forward) reach() (*net.UnixConn, error) {
	f.mu.Lock()
	address := f.address
	f.mu.Unlock()
	if !address.IsValid() {
		return nil, errors.New("the address is not known")
	}
	c, err := f.proc.dialBrowser()
	if err != nil {
		return nil, errors.New("the workspace does not answer")
	}
	conn := c.(*net.UnixConn)
	conn.SetDeadline(time.Now().Add(reachTimeout))
	const version, noPassword, connect, ipv4 = 5, 0, 1, 1
	ip := address.Addr().As4()
	conn.Write([]byte{version, 1, noPassword})
	reply := make([]byte, 2+10)
	_, err = io.ReadFull(conn, reply[:2])
	if err == nil {
		conn.Write(binary.BigEndian.AppendUint16(append([]byte{version, connect, 0, ipv4}, ip[:]...), address.Port()))
		_, err = io.ReadFull(conn, reply[2:])
	}
	if err != nil || reply[3] != 0 {
		conn.Close()
		return nil, fmt.Errorf("%s does not answer; check that its pod is ready", f.Port)
	}
	conn.SetDeadline(time.Time{})
	return conn, nil
}
