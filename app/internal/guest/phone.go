package guest

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go-workspace/internal/netwatch"
)

// PhoneChoice is a workspace's use of an interface of the Mac for its phone0,
// by default the iPhone's USB tethering. It costs the phone's mobile data.
type PhoneChoice struct {
	On bool `json:"on"`
	// Interface is the Mac's interface, such as en10. Empty means the iPhone's.
	Interface string `json:"interface"`
}

var interfaceName = regexp.MustCompile(`^en[0-9]{1,3}$`)

func (p PhoneChoice) normalize() (PhoneChoice, error) {
	p.Interface = strings.TrimSpace(p.Interface)
	if p.Interface != "" && !interfaceName.MatchString(p.Interface) {
		return p, errors.New(strconv.Quote(p.Interface) + " is not the name of an interface of this Mac, such as en10")
	}
	return p, nil
}

// MacInterface is a network interface of the Mac that phone0 could leave
// through: Ethernet or Wi-Fi hardware, up, with an IPv4 address.
type MacInterface struct {
	Name    string `json:"name"`
	Label   string `json:"label"` // the name of the port in the network settings, such as iPhone USB
	Address string `json:"address"`
	Subnet  string `json:"subnet"`
	Phone   bool   `json:"phone"` // an iPhone's tethering, by its port name
}

// PhoneState is what the window shows about a workspace's phone link.
type PhoneState struct {
	On        bool   `json:"on"`
	Interface string `json:"interface"` // the one in use, or the one that is missing
	Found     bool   `json:"found"`     // it is there, up and has an address
	Address   string `json:"address"`   // the Mac's own, on it
	// Reason says why nothing can go through the phone while it is switched on.
	Reason  string `json:"reason,omitempty"`
	Problem string `json:"problem,omitempty"` // routes that could not be set
}

// MacNet lists the interfaces. Port names come from networksetup, which is slow
// and rarely changes, so they are kept for a while.
type MacNet struct {
	mu        sync.Mutex
	ports     map[string]string // device to port name
	portsAt   time.Time
	gateways  map[string]string // "device address" to gateway
	dns       netwatch.HostDNS
	dnsAt     time.Time
	dnsChange time.Time // the last sign of a change
}

const portsFor = 30 * time.Second

var hardwarePort = regexp.MustCompile(`(?m)^Hardware Port: (.+)\nDevice: (\S+)`)

func (m *MacNet) portName(ctx context.Context, device string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	name, known := m.ports[device]
	// Something that was just plugged in is not known yet.
	if age := time.Since(m.portsAt); known && age < portsFor || age < 2*time.Second {
		return name
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, "/usr/sbin/networksetup", "-listallhardwareports").Output()
	m.ports, m.portsAt = map[string]string{}, time.Now()
	for _, f := range hardwarePort.FindAllStringSubmatch(string(out), -1) {
		m.ports[f[2]] = f[1]
	}
	return m.ports[device]
}

// List returns the usable interfaces by name.
func (m *MacNet) List(ctx context.Context) ([]MacInterface, error) {
	all, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var out []MacInterface
	for _, i := range all {
		if !interfaceName.MatchString(i.Name) || i.Flags&net.FlagUp == 0 || i.Flags&net.FlagRunning == 0 {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			p, err := netip.ParsePrefix(a.String())
			if err != nil || !p.Addr().Is4() || !p.Addr().IsGlobalUnicast() || p.Addr().IsLinkLocalUnicast() {
				continue
			}
			label := m.portName(ctx, i.Name)
			out = append(out, MacInterface{Name: i.Name, Label: label, Address: p.Addr().String(), Subnet: p.Masked().String(), Phone: strings.HasPrefix(label, "iPhone")})
			break
		}
	}
	slices.SortFunc(out, func(a, b MacInterface) int {
		if a.Phone != b.Phone {
			if a.Phone {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out, nil
}

// gateway asks the routing table, read only, for the router of an interface.
// For the phone that is also the DNS server.
func (m *MacNet) gateway(ctx context.Context, i MacInterface) string {
	key := i.Name + " " + i.Address
	m.mu.Lock()
	g, ok := m.gateways[key]
	m.mu.Unlock()
	if ok {
		return g
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, "/sbin/route", "-n", "get", "-ifscope", i.Name, "default").Output()
	for line := range strings.Lines(string(out)) {
		if k, v, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(k) == "gateway" {
			if a, err := netip.ParseAddr(strings.TrimSpace(v)); err == nil && a.Is4() {
				g = a.String()
			}
		}
	}
	m.mu.Lock()
	if m.gateways == nil {
		m.gateways = map[string]string{}
	}
	m.gateways[key] = g
	m.mu.Unlock()
	return g
}

// Chosen finds the interface that a choice means, among those that are there.
func Chosen(c PhoneChoice, list []MacInterface) (MacInterface, bool) {
	for _, i := range list {
		if c.Interface == "" && i.Phone || c.Interface != "" && i.Name == c.Interface {
			return i, true
		}
	}
	return MacInterface{}, false
}

// phone says what the Mac's side of the phone link should be now, and why it
// is nothing if it is. It runs for a guest with the settings that it started
// with.
func (g *Guest) phone(ctx context.Context, n Net, network string) (netwatch.Phone, PhoneState, error) {
	st := PhoneState{On: n.IPhone.On, Interface: n.IPhone.Interface}
	switch {
	case !n.IPhone.On:
		return netwatch.Phone{}, st, nil
	case network == "none":
		st.Reason = "This workspace has no network. Change Access first."
		return netwatch.Phone{}, st, nil
	}
	list, err := g.Mac.List(ctx)
	if err != nil {
		return netwatch.Phone{}, st, err
	}
	i, ok := Chosen(n.IPhone, list)
	if !ok {
		// The name is still sent, so that nothing else takes its place.
		name := n.IPhone.Interface
		if name == "" {
			name, st.Reason = absent, "The iPhone is not connected by USB, or Personal Hotspot is off."
		} else {
			st.Reason = name + " is not connected."
		}
		return netwatch.Phone{Interface: name}, st, nil
	}
	p := netwatch.Phone{}
	st.Interface, st.Found, st.Address = i.Name, true, i.Address
	p.Interface = i.Name
	if ifi, err := net.InterfaceByName(i.Name); err == nil {
		p.Index = ifi.Index
	}
	if network != "internet" { // the phone's own subnet is a local network
		p.Subnet = i.Subnet
	}
	if gw := g.Mac.gateway(ctx, i); gw != "" {
		p.DNS = []string{gw}
	}
	return p, st, nil
}

// absent is the name that stands for an iPhone that is not there. No interface
// of the Mac has it.
const absent = "iphone-absent"

// PhoneState says how the link stands, or how it would if the guest started
// with this Access setting.
func (g *Guest) PhoneState(ctx context.Context, n Net, network string) (PhoneState, error) {
	if g.Current() != nil {
		network = g.networkNow()
	}
	_, st, err := g.phone(ctx, n, network)
	st.Problem = g.routerProblem()
	return st, err
}

// --- the routes to the phone, in the guest ---

// router is one running `go-workspace-guest phone`.
type router struct {
	stdin  interface{ Close() error }
	write  func(string)
	cancel context.CancelFunc
	done   chan struct{}
}

// wantRouter reports whether the guest needs a router: the phone is on, and the
// workspace runs.
func (g *Guest) wantRouter() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.proc != nil && g.net.IPhone.On && !g.ending
}

// syncRouter starts or stops the router as needed, and gives it the plan.
func (g *Guest) syncRouter() {
	g.routerOp.Lock()
	defer g.routerOp.Unlock()
	want := g.wantRouter()
	switch {
	case !want && g.router != nil:
		g.stopRouterLocked()
	case want && g.router == nil:
		g.startRouterLocked()
	case want:
		g.router.write(g.currentNet().paths())
	}
}

func (g *Guest) stopRouter() {
	g.routerOp.Lock()
	defer g.routerOp.Unlock()
	g.stopRouterLocked()
}

func (g *Guest) stopRouterLocked() {
	r := g.router
	if r == nil {
		return
	}
	g.router = nil
	r.stdin.Close()
	select {
	case <-r.done:
	case <-time.After(5 * time.Second):
		r.cancel()
		<-r.done
	}
	g.setRouterProblem("")
}

func (g *Guest) startRouterLocked() {
	p := g.Current()
	if p == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	cmd := g.Command(ctx, p, helperInGuest, "phone")
	cmd.Args = append(cmd.Args[:2], append([]string{"-i"}, cmd.Args[2:]...)...) // exec -i
	stderr := &Tail{Max: 2048}
	cmd.Stderr = stderr
	stdin, err := cmd.StdinPipe()
	var stdout io.Reader
	if err == nil {
		stdout, err = cmd.StdoutPipe()
	}
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		cancel()
		g.setRouterProblem(err.Error())
		return
	}
	r := &router{stdin: stdin, cancel: cancel, done: make(chan struct{}), write: func(s string) { stdin.Write([]byte(s + "\n")) }}
	g.router = r
	r.write(g.currentNet().paths())
	go func() {
		defer close(r.done)
		defer cancel()
		for lines := bufio.NewScanner(stdout); lines.Scan(); {
			var e struct{ Problem string }
			if json.Unmarshal(lines.Bytes(), &e) == nil {
				g.setRouterProblem(e.Problem)
			}
		}
		if err := cmd.Wait(); err != nil && ctx.Err() == nil {
			g.setRouterProblem(Explain(stderr.String()))
		}
	}()
}

func (g *Guest) setRouterProblem(s string) {
	g.mu.Lock()
	changed := g.phoneProblem != s
	g.phoneProblem = s
	g.mu.Unlock()
	if changed {
		g.TrafficChanged() // the window asks again
	}
}

func (g *Guest) routerProblem() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.phoneProblem
}

// macConfig computes the configuration to send, with what the Mac has now: the
// phone, and its way to find names.
func (g *Guest) macConfig(ctx context.Context) netwatch.Config {
	n := g.currentNet()
	c := n.Config
	if p, _, err := g.phone(ctx, n, g.networkNow()); err == nil {
		c.Phone = p
	}
	c.Host = g.Mac.DNS(ctx)
	return c
}

// RefreshMac sends the configuration again if the Mac's part changed: a phone was
// plugged in or out, or a VPN connected or ended.
func (g *Guest) RefreshMac(ctx context.Context) {
	if g.Current() == nil {
		return
	}
	c := g.macConfig(ctx)
	if g.Traffic.macChanged(c) {
		g.Traffic.setConfig(c)
	}
}
