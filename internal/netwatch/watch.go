package netwatch

import (
	"context"
	"net/netip"
	"slices"
	"sync"
	"time"
)

// Record sums up what one program did with one host since the last report.
type Record struct {
	App      string    `json:"app"`  // the path of the program, or empty if unknown
	Host     string    `json:"host"` // a name, or an address without a known name
	Address  string    `json:"address,omitempty"`
	Protocol string    `json:"protocol"`        // tcp or udp
	Via      string    `json:"via,omitempty"`   // the way out, if not the Mac's own network: phone
	Local    string    `json:"local,omitempty"` // the address that the Mac's socket used, for a way that tells it
	Port     uint16    `json:"port,omitempty"`
	Allowed  int       `json:"allowed"`
	Denied   int       `json:"denied"`
	Sent     int64     `json:"sent"`
	Received int64     `json:"received"`
	Last     time.Time `json:"last"`
}

// Key identifies what a record is about.
type Key struct {
	App, Host, Protocol, Via string
	Port                     uint16
}

func (r Record) Key() Key { return Key{r.App, r.Host, r.Protocol, r.Via, r.Port} }

// Add adds a later record about the same thing.
func (r *Record) Add(o Record) {
	r.Allowed += o.Allowed
	r.Denied += o.Denied
	r.Sent += o.Sent
	r.Received += o.Received
	if o.Address != "" {
		r.Address = o.Address
	}
	if o.Local != "" {
		r.Local = o.Local
	}
	if o.Last.After(r.Last) {
		r.Last = o.Last
	}
}

// Limits, because the guest decides how many hosts and names there are.
const (
	maxAddresses = 20000
	maxNames     = 8 // for one address
	maxPending   = 2000
)

// Watcher applies a policy to connections and records them.
type Watcher struct {
	mu      sync.Mutex
	policy  Policy
	fixed   map[string][]netip.Addr
	servers []netip.Addr
	phone   Phone
	names   map[netip.Addr][]string // the latest name comes last
	pending map[Key]*Record
	flows   map[*Flow]struct{}
	fakes   int
}

// placeholders are addresses that lead nowhere (RFC 2544).
var placeholders = netip.MustParsePrefix("198.18.0.0/15")

// New returns a watcher that allows everything until it gets a policy.
func New() *Watcher {
	return &Watcher{names: map[netip.Addr][]string{}, pending: map[Key]*Record{}, flows: map[*Flow]struct{}{}}
}

// Configure replaces the configuration, which must be normalized, and ends the
// connections that the new policy denies.
func (w *Watcher) Configure(c Config) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.policy = c.Policy
	w.fixed = map[string][]netip.Addr{}
	for _, n := range c.Names {
		if a, err := netip.ParseAddr(n.Address); err == nil {
			w.fixed[n.Name] = append(w.fixed[n.Name], a)
		}
	}
	w.phone = c.Phone
	w.servers = nil
	for _, s := range c.DNS {
		if a, err := netip.ParseAddr(s); err == nil {
			w.servers = append(w.servers, a)
		}
	}
	for f := range w.flows {
		if !w.allowed(f) {
			f.deny()
		}
	}
}

// Phone returns the interface that the phone link leaves through.
func (w *Watcher) Phone() Phone {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.phone
}

// Seen records traffic of the Mac itself on a way out, such as DNS questions,
// which no rule is asked about.
func (w *Watcher) Seen(via, local, protocol string, dst netip.AddrPort, sent, received int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	f := &Flow{protocol: protocol, dst: dst, via: via, local: local}
	w.add(f.record(w, Record{Allowed: 1, Sent: int64(sent), Received: int64(received)}))
}

// HasAppRules reports whether decisions depend on the program.
func (w *Watcher) HasAppRules() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.ContainsFunc(w.policy.Rules, func(r Rule) bool { return r.App != "" })
}

// Servers returns the DNS servers to ask instead of the network's own, if any.
func (w *Watcher) Servers() []netip.Addr {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.servers
}

// IsServer reports whether a is one of those.
func (w *Watcher) IsServer(a netip.Addr) bool { return slices.Contains(w.Servers(), a) }

// LookUp decides whether a name should be sent to a DNS server. If not, it
// returns the addresses to answer with. For a denied name, that is a
// placeholder. A program that then connects to it is refused, and that shows
// which program wanted which host, while nobody else learns that the name was
// asked for.
func (w *Watcher) LookUp(name string) (addrs []netip.Addr, ok bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	permitted := w.policy.mayLookUp(name)
	if fixed := w.fixed[name]; permitted && fixed != nil {
		w.learn(name, fixed)
		return fixed, false
	}
	if permitted {
		return nil, true
	}
	const some = 1 << 16
	w.fakes = w.fakes%some + 1
	base := placeholders.Addr().As4()
	a := netip.AddrFrom4([4]byte{base[0], base[1] + byte(w.fakes>>16), byte(w.fakes >> 8), byte(w.fakes)})
	w.names[a] = []string{name}
	return []netip.Addr{a}, false
}

// Learn remembers which addresses a name has.
func (w *Watcher) Learn(name string, addrs []netip.Addr) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.learn(name, addrs)
}

func (w *Watcher) learn(name string, addrs []netip.Addr) {
	for _, a := range addrs {
		a = a.Unmap()
		if _, known := w.names[a]; !known && len(w.names) >= maxAddresses {
			clear(w.names)
		}
		names := slices.DeleteFunc(slices.Clone(w.names[a]), func(n string) bool { return n == name })
		if len(names) >= maxNames {
			names = names[1:]
		}
		w.names[a] = append(names, name)
	}
}

// MayConnect decides about a connection before its program is known. If no
// program could make it, the caller must refuse it and call Refused.
func (w *Watcher) MayConnect(dst netip.Addr) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if placeholders.Contains(dst.Unmap()) {
		return false
	}
	for _, n := range w.namesOf(dst) {
		if w.policy.someAppMay(n, dst) {
			return true
		}
	}
	return false
}

// Refused records a connection that MayConnect did not permit.
func (w *Watcher) Refused(app, protocol string, dst netip.AddrPort) {
	w.RefusedVia("", app, protocol, dst)
}

// RefusedVia is Refused for a way that is not the Mac's own network.
func (w *Watcher) RefusedVia(via, app, protocol string, dst netip.AddrPort) {
	w.mu.Lock()
	defer w.mu.Unlock()
	f := &Flow{app: app, protocol: protocol, dst: dst, via: via}
	w.add(f.record(w, Record{Denied: 1}))
}

// namesOf returns the known names of an address, or one empty name.
func (w *Watcher) namesOf(a netip.Addr) []string {
	if names := w.names[a.Unmap()]; len(names) > 0 {
		return names
	}
	return []string{""}
}

// Flow is one connection.
type Flow struct {
	w             *Watcher
	app, protocol string
	dst           netip.AddrPort
	name          string // from the connection itself, once it is known
	via, local    string // the way out, and the Mac's address on it
	counted       bool
	denied        bool
	end           context.CancelFunc
}

// Open starts to follow a connection. It returns nil if the policy denies it.
// end is called if a later policy does.
func (w *Watcher) Open(app, protocol string, dst netip.AddrPort, end context.CancelFunc) *Flow {
	return w.OpenVia("", "", app, protocol, dst, end)
}

// OpenVia is Open for a connection that does not leave through the Mac's own
// network. via names the way, and local is the address of the Mac's socket.
func (w *Watcher) OpenVia(via, local, app, protocol string, dst netip.AddrPort, end context.CancelFunc) *Flow {
	w.mu.Lock()
	defer w.mu.Unlock()
	f := &Flow{w: w, app: app, protocol: protocol, dst: dst, end: end, via: via, local: local}
	if !w.allowed(f) {
		w.add(f.record(w, Record{Denied: 1}))
		return nil
	}
	w.flows[f] = struct{}{}
	return f
}

// allowed applies the policy. Many hosts can share an address, so until the
// connection names its host, one permitted name of the address is enough.
func (w *Watcher) allowed(f *Flow) bool {
	if f.name != "" {
		return w.policy.Allows(f.app, f.name, f.dst.Addr())
	}
	for _, n := range w.namesOf(f.dst.Addr()) {
		if w.policy.Allows(f.app, n, f.dst.Addr()) {
			return true
		}
	}
	return false
}

// deny records that the policy ended a connection. The caller holds w.mu.
func (f *Flow) deny() {
	if f.denied {
		return
	}
	f.denied, f.counted = true, true
	f.w.add(f.record(f.w, Record{Denied: 1}))
	delete(f.w.flows, f)
	if f.end != nil {
		f.end()
	}
}

// Identify tells the name that the program itself asks for, or "" if it does
// not say. It returns false if the policy denies the connection.
func (f *Flow) Identify(name string) bool {
	f.w.mu.Lock()
	defer f.w.mu.Unlock()
	if name != "" && validName(name) {
		f.name = name
	}
	if !f.denied && !f.w.allowed(f) {
		f.deny()
	}
	if !f.denied {
		f.count()
	}
	return !f.denied
}

// count records the connection, once. The caller holds w.mu.
func (f *Flow) count() {
	if !f.counted {
		f.counted = true
		f.w.add(f.record(f.w, Record{Allowed: 1}))
	}
}

// Transferred adds to the amount of data.
func (f *Flow) Transferred(sent, received int) {
	f.w.mu.Lock()
	defer f.w.mu.Unlock()
	if !f.denied {
		f.count()
		f.w.add(f.record(f.w, Record{Sent: int64(sent), Received: int64(received)}))
	}
}

// Close ends the connection.
func (f *Flow) Close() {
	f.w.mu.Lock()
	defer f.w.mu.Unlock()
	if !f.denied {
		f.count()
	}
	delete(f.w.flows, f)
}

func (f *Flow) record(w *Watcher, r Record) Record {
	names := w.namesOf(f.dst.Addr())
	r.App, r.Protocol, r.Port, r.Address = f.app, f.protocol, f.dst.Port(), f.dst.Addr().Unmap().String()
	r.Via, r.Local = f.via, f.local
	if r.Host = f.name; r.Host == "" {
		r.Host = names[len(names)-1]
	}
	if r.Host == "" {
		r.Host = r.Address
	}
	return r
}

func (w *Watcher) add(r Record) {
	r.Last = time.Now()
	if old := w.pending[r.Key()]; old != nil {
		old.Add(r)
	} else if len(w.pending) < maxPending {
		w.pending[r.Key()] = &r
	}
}

// Take returns what happened since the last call.
func (w *Watcher) Take() []Record {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]Record, 0, len(w.pending))
	for _, r := range w.pending {
		out = append(out, *r)
	}
	clear(w.pending)
	return out
}
