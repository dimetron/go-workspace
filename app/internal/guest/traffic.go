package guest

import (
	"bufio"
	"cmp"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go-workspace/internal/netwatch"
)

// Traffic is what the programs of a workspace did on the network since the app
// started or the list was cleared, and what the policy says about each.
type Traffic struct {
	Programs []Program `json:"programs"`
}

// Verdict is the policy's answer. Rule is set if a rule says exactly this, and
// not a more general one.
type Verdict struct {
	Allow bool `json:"allow"`
	Rule  bool `json:"rule"`
}

// Usage adds up connections and bytes.
type Usage struct {
	Allowed  int       `json:"allowed"`
	Denied   int       `json:"denied"`
	Sent     int64     `json:"sent"`
	Received int64     `json:"received"`
	Last     time.Time `json:"last"`
}

func (u *Usage) add(r netwatch.Record) {
	u.Allowed += r.Allowed
	u.Denied += r.Denied
	u.Sent += r.Sent
	u.Received += r.Received
	if r.Last.After(u.Last) {
		u.Last = r.Last
	}
}

// Program is one program in the guest. App is its path, or empty if unknown.
type Program struct {
	App   string `json:"app"`
	Hosts []Host `json:"hosts"`
	Verdict
	Usage
}

// Host is one that a program connected to.
type Host struct {
	Host    string   `json:"host"`
	Address string   `json:"address"`
	Ports   []string `json:"ports"` // such as tcp 443
	Verdict
	Usage
}

// Moment is what one program did with one host within one minute.
type Moment struct {
	App     string `json:"app"`
	Host    string `json:"host"`
	Address string `json:"address"`
	Port    string `json:"port"`             // such as tcp 443
	SHA256  string `json:"sha256,omitempty"` // of the program's file
	Usage          // no connections, only data: one from before goes on

	processes []processID // the latest
}

const (
	maxRecords = 5000
	maxHistory = 3000
)

// traffic exchanges configurations and reports with a running guest.
type traffic struct {
	sending sync.Mutex // held while writing to configs
	Mu      sync.Mutex
	config  netwatch.Config
	configs *os.File // to the running guest
	Records map[netwatch.Key]*netwatch.Record
	history []Moment // the oldest first
	evidence
}

// watch starts cmd with the files that --watch-network uses.
func (t *traffic) watch(cmd *exec.Cmd, changed func()) error {
	configs, send, err := os.Pipe()
	if err != nil {
		return err
	}
	receive, reports, err := os.Pipe()
	if err != nil {
		return errors.Join(err, configs.Close(), send.Close())
	}
	if err = give(cmd, configs, reports); err == nil {
		err = cmd.Start()
	}
	configs.Close()
	reports.Close()
	if err != nil {
		return errors.Join(err, send.Close(), receive.Close())
	}
	t.Mu.Lock()
	t.configs = send
	t.Mu.Unlock()
	t.send()
	go func() {
		defer receive.Close()
		lines := bufio.NewScanner(receive)
		lines.Buffer(nil, 4<<20)
		for lines.Scan() {
			var records []netwatch.Record
			if json.Unmarshal(lines.Bytes(), &records) == nil {
				t.add(records)
				changed()
			}
		}
		t.Mu.Lock()
		if t.configs == send {
			t.configs = nil
		}
		t.Mu.Unlock()
		send.Close()
	}()
	return nil
}

// send gives the guest the current configuration.
func (t *traffic) send() error {
	t.sending.Lock()
	defer t.sending.Unlock()
	t.Mu.Lock()
	to, config := t.configs, t.config
	t.Mu.Unlock()
	if to == nil {
		return nil // it gets it when it starts
	}
	return json.NewEncoder(to).Encode(config)
}

// macChanged reports whether the phone link or the DNS servers of the Mac differ
// from what the last configuration said.
func (t *traffic) macChanged(c netwatch.Config) bool {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	return !reflect.DeepEqual(t.config.Phone, c.Phone) || !reflect.DeepEqual(t.config.Host, c.Host)
}

func (t *traffic) setConfig(c netwatch.Config) error {
	t.Mu.Lock()
	t.config = c
	t.Mu.Unlock()
	return t.send()
}

func (t *traffic) add(records []netwatch.Record) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if t.Records == nil {
		t.Records = map[netwatch.Key]*netwatch.Record{}
	}
	for _, r := range records {
		t.collect(r)
		t.remember(r)
		if old := t.Records[r.Key()]; old != nil {
			old.Add(r)
			continue
		}
		if len(t.Records) >= maxRecords {
			var oldest *netwatch.Record
			for _, o := range t.Records {
				if oldest == nil || o.Last.Before(oldest.Last) {
					oldest = o
				}
			}
			delete(t.Records, oldest.Key())
		}
		t.Records[r.Key()] = &r
	}
}

// remember adds a record to the history. The caller holds t.Mu.
func (t *traffic) remember(r netwatch.Record) {
	m := Moment{App: r.App, Host: r.Host, Address: r.Address, Port: port(&r), SHA256: r.SHA256}
	minute := r.Last.Truncate(time.Minute)
	for i := len(t.history) - 1; i >= 0; i-- {
		h := &t.history[i]
		if h.Last.Before(minute) {
			break
		}
		if h.App == m.App && h.Host == m.Host && h.Port == m.Port && h.SHA256 == m.SHA256 && h.Last.Truncate(time.Minute).Equal(minute) {
			h.add(r)
			h.madeBy(r.Processes)
			if r.Address != "" {
				h.Address = r.Address
			}
			return
		}
	}
	m.add(r)
	m.madeBy(r.Processes)
	if len(t.history) >= maxHistory {
		t.history = slices.Delete(t.history, 0, len(t.history)-maxHistory+1)
	}
	t.history = append(t.history, m)
}

func (t *traffic) clear() {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	clear(t.Records)
	t.history = nil
	t.evidence = evidence{}
}

func (t *traffic) list() Traffic {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	out := Traffic{Programs: []Program{}}
	records := make([]*netwatch.Record, 0, len(t.Records))
	for _, r := range t.Records {
		records = append(records, r)
	}
	slices.SortFunc(records, func(a, b *netwatch.Record) int {
		return cmp.Or(strings.Compare(a.App, b.App), strings.Compare(a.Host, b.Host), strings.Compare(a.Protocol, b.Protocol), cmp.Compare(a.Port, b.Port), a.Last.Compare(b.Last))
	})
	for _, r := range records {
		if n := len(out.Programs); n == 0 || out.Programs[n-1].App != r.App {
			out.Programs = append(out.Programs, Program{App: r.App, Verdict: t.verdict(r.App, "", "")})
		}
		p := &out.Programs[len(out.Programs)-1]
		if n := len(p.Hosts); n == 0 || p.Hosts[n-1].Host != r.Host {
			p.Hosts = append(p.Hosts, Host{Host: r.Host, Address: r.Address, Verdict: t.verdict(r.App, r.Host, r.Address)})
		}
		h := &p.Hosts[len(p.Hosts)-1]
		if p := port(r); !slices.Contains(h.Ports, p) { // twice if the program's file changed
			h.Ports = append(h.Ports, p)
		}
		h.add(*r)
		p.add(*r)
	}
	return out
}

func (t *traffic) verdict(app, host, address string) Verdict {
	name := host
	addr, _ := netip.ParseAddr(address)
	if _, err := netip.ParseAddr(host); err == nil {
		name = ""
	}
	return Verdict{
		Allow: t.config.Policy.Allows(app, name, addr),
		Rule: (app != "" || host != "") && slices.ContainsFunc(t.config.Policy.Rules, func(r netwatch.Rule) bool {
			return r.App == app && r.Host == host
		}),
	}
}

func port(r *netwatch.Record) string {
	text := r.Protocol
	if r.Port != 0 {
		text += " " + strconv.Itoa(int(r.Port))
	}
	if r.Via != "" {
		text += " " + r.Via
	}
	return text
}

// ListTraffic lists the programs and the hosts that they connected to.
func (g *Guest) ListTraffic() Traffic { return g.Traffic.list() }

// History lists what happened when, minute by minute, the oldest first. It
// begins when the app starts or the list is cleared, and has a limited length.
func (g *Guest) History() []Moment {
	g.Traffic.Mu.Lock()
	defer g.Traffic.Mu.Unlock()
	return append([]Moment{}, g.Traffic.history...) // [] and not null
}

// ClearTraffic empties the list and the history.
func (g *Guest) ClearTraffic() { g.Traffic.clear() }
