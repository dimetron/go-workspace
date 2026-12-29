package wificli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"

	"go-workspace/internal/dot11"
	"go-workspace/internal/routing"
	"go-workspace/internal/rtl8822b"
	"go-workspace/internal/station"
	"go-workspace/internal/usb"
)

const linkName = "wlan0"

// Event is one line of `wifi connect -json`.
type Event struct {
	State   string   `json:"state"` // searching, joining, addressing, connected
	SSID    string   `json:"ssid,omitempty"`
	BSSID   string   `json:"bssid,omitempty"`
	Channel int      `json:"channel,omitempty"`
	Link    string   `json:"link,omitempty"` // such as "802.11ac, 80 MHz"
	Address string   `json:"address,omitempty"`
	Gateway string   `json:"gateway,omitempty"`
	DNS     []string `json:"dns,omitempty"`
	// Internet is "yes", "no", or "login" when a login page is in the way.
	Internet string `json:"internet,omitempty"`
	// Login is the address to open in a browser when Internet is "login".
	Login string `json:"login,omitempty"`
	// Problem says which routes could not be set.
	Problem string `json:"problem,omitempty"`
}

// Paths says which addresses use the WiFi network and which the Mac's.
type Paths struct {
	routing.Plan
	DNS []string `json:"dns"` // servers to ask instead of the network's own
}

type connectOptions struct {
	name, bssid, proxy string
	channels           []int
	paths              Paths
	changes            chan Paths
}

func connect(ctx context.Context, id usb.ID, firmware string, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("connect", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print one JSON object for each change, and disconnect when standard input ends")
	bssid := fs.String("bssid", "", "join only the access point with this address")
	list := fs.String("channels", "all", "where to look: all, 2, 5, or a list such as 1,6,36")
	local := fs.String("local", "", "subnets that keep using the Mac's network, such as 192.168.1.0/24,10.20.0.0/16")
	plan := fs.String("plan", "", `JSON with addresses for each way, such as {"rest":"mac","wifi":"10.0.0.0/8 -x 10.1.0.0/16","mac":"","dns":[]}; with -json, more such lines on standard input change it`)
	proxy := fs.String("proxy", "", "also serve a SOCKS5 proxy into the WiFi network on this Unix socket")
	if err := parseArgs(fs, args, stderr, 1); err != nil {
		return err
	}
	o := connectOptions{name: fs.Arg(0), bssid: strings.ToLower(*bssid), proxy: *proxy}
	var err error
	if o.channels, err = parseChannels(*list); err != nil {
		return err
	}
	o.changes = make(chan Paths)
	o.paths.Mac = *local
	if *plan != "" {
		if err := json.Unmarshal([]byte(*plan), &o.paths); err != nil {
			return fmt.Errorf("-plan: %w", err)
		}
	}
	if _, err := o.paths.Routes(); err != nil {
		return err
	}

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	input := bufio.NewReader(os.Stdin)
	password, err := readPassword(input, stderr)
	if err != nil {
		return err
	}
	report := func(e Event) { describe(stderr, e) }
	if *asJSON {
		enc := json.NewEncoder(stdout)
		report = func(e Event) { enc.Encode(e) }
		go func() {
			defer cancel(context.Canceled)
			for in := json.NewDecoder(input); ; {
				var p Paths
				if in.Decode(&p) != nil {
					return
				}
				select {
				case o.changes <- p:
				case <-ctx.Done():
					return
				}
			}
		}()
	}
	err = withRadio(id, firmware, func(c *rtl8822b.Chip) error { return join(ctx, c, o, password, report) })
	if ctx.Err() != nil && errors.Is(err, context.Canceled) {
		return nil // asked to stop
	}
	return err
}

// readPassword reads one line, without showing it if a person types it.
func readPassword(r *bufio.Reader, stderr io.Writer) (string, error) {
	fd := int(os.Stdin.Fd())
	if old, err := unix.IoctlGetTermios(fd, unix.TCGETS); err == nil {
		quiet := *old
		quiet.Lflag &^= unix.ECHO
		if err := unix.IoctlSetTermios(fd, unix.TCSETS, &quiet); err != nil {
			return "", err
		}
		defer unix.IoctlSetTermios(fd, unix.TCSETS, old)
		fmt.Fprint(stderr, "Password (empty for an open network): ")
		defer fmt.Fprintln(stderr)
	}
	line, err := r.ReadString('\n')
	if err != nil && err != io.EOF {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func describe(w io.Writer, e Event) {
	switch e.State {
	case "searching":
		fmt.Fprintf(w, "looking for %s\n", e.SSID)
	case "joining":
		fmt.Fprintf(w, "joining %s (%s, channel %d)\n", e.SSID, e.BSSID, e.Channel)
	case "addressing":
		fmt.Fprintln(w, "joined, asking for an address")
	case "connected":
		fmt.Fprintf(w, "connected with %s: address %s, gateway %s, DNS %s\n", e.Link, e.Address, e.Gateway, strings.Join(e.DNS, " "))
		switch e.Internet {
		case "login":
			fmt.Fprintf(w, "this network wants you to log in first: %s\n", e.Login)
		case "no":
			fmt.Fprintln(w, "this network has no internet access")
		}
		if e.Problem != "" {
			fmt.Fprintln(w, "some addresses go the wrong way:", e.Problem)
		}
	}
}

// find listens for the strongest access point that carries the network.
func find(ctx context.Context, c *rtl8822b.Chip, o connectOptions) (dot11.Network, int, error) {
	const dwell = 250 * time.Millisecond
	var best dot11.Network
	signal := -1000
	var problem error
	listen := func(f rtl8822b.Frame) {
		b, _ := dot11.ParseBeacon(f.Data, f.Channel)
		n, ok := dot11.ParseNetwork(f.Data, f.Channel)
		if !ok || b.SSID != o.name || o.bssid != "" && b.BSSID != o.bssid || f.Signal <= signal {
			return
		}
		if err := n.Joinable(); err != nil {
			problem = err
			return
		}
		best, signal = n, f.Signal
	}
	for _, ch := range o.channels {
		if err := c.SetChannel(ch); err != nil {
			return best, 0, err
		}
		rx, stop := context.WithTimeout(ctx, dwell)
		err := c.Receive(rx, listen)
		stop()
		if err = errors.Join(err, ctx.Err()); err != nil {
			return best, 0, err
		}
	}
	if signal > -1000 {
		return best, signal, nil
	}
	if problem != nil {
		return best, 0, problem
	}
	return best, 0, fmt.Errorf("no network named %q was heard", o.name)
}

// radio connects a station to the chip and picks transmit rates.
type radio struct {
	*rtl8822b.Chip
	signal atomic.Int32 // average in 1/16 dBm
	speed  dot11.Fast
	fast   bool // speed is valid
}

func (r *radio) heard(signal int) {
	if signal != 0 {
		old := r.signal.Load()
		r.signal.Store(old + (int32(signal)*16-old)/8)
	}
}

// rate returns the highest rate that the signal supports with some margin.
// The chip itself falls back to lower rates when it has to repeat a frame.
func (r *radio) rate() rtl8822b.Rate {
	switch s := r.signal.Load() / 16; {
	case s > -60:
		return rtl8822b.Rate54M
	case s > -66:
		return rtl8822b.Rate36M
	case s > -72:
		return rtl8822b.Rate24M
	case s > -79:
		return rtl8822b.Rate12M
	}
	return rtl8822b.Rate6M
}

func (r *radio) Transmit(frame []byte, kind station.Kind) error {
	m := rtl8822b.Mode{Management: kind == station.Management, Rate: rtl8822b.Rate6M}
	if kind == station.Data || kind == station.Aggregated {
		if r.fast {
			m.Adaptive, m.Aggregate = true, kind == station.Aggregated
		} else {
			m.Rate = r.rate()
		}
	}
	return r.Chip.Transmit(frame, m)
}

// Associated also tells the chip which of the fast rates it may use.
func (r *radio) Associated(aid uint16) error {
	if err := r.Chip.Associated(aid); err != nil || !r.fast {
		return err
	}
	f := r.speed
	s := rtl8822b.Speed{
		VHT: f.VHT, ShortGuard: f.ShortGuard, LDPC: f.LDPC, Density: f.Density,
		Aggregate: 4<<f.Length - 1,
	}
	if f.VHT { // ten rates for each number of streams
		s.Rates = 1<<4 | uint32(f.MCS[0])<<12 | uint32(f.MCS[1])<<22
	} else {
		s.Rates = 3<<4 | uint32(f.MCS[0])<<12 | uint32(f.MCS[1])<<20
	}
	return r.Chip.Adapt(s, r.average())
}

func (r *radio) average() int { return int(r.signal.Load() / 16) }

// describeLink names the standard and the width that a network allows.
func describeLink(n dot11.Network) string {
	f, ok := n.Fast()
	switch {
	case !ok && n.Channel > 14:
		return "802.11a, 20 MHz"
	case !ok:
		return "802.11g, 20 MHz"
	case f.VHT:
		return fmt.Sprintf("802.11ac, %d MHz", f.Width)
	}
	return fmt.Sprintf("802.11n, %d MHz", f.Width)
}

func join(ctx context.Context, c *rtl8822b.Chip, o connectOptions, password string, report func(Event)) error {
	e := Event{State: "searching", SSID: o.name}
	report(e)
	network, signal, err := find(ctx, c, o)
	if err != nil {
		return err
	}
	e.State, e.BSSID, e.Channel = "joining", net.HardwareAddr(network.BSSID[:]).String(), network.Channel
	report(e)

	tap, err := openTAP(linkName)
	if err != nil {
		return err
	}
	defer tap.Close()
	r := &radio{Chip: c}
	r.speed, r.fast = network.Fast()
	e.Link = describeLink(network)
	r.signal.Store(int32(signal) * 16)
	mac := [6]byte(c.Info().MAC)
	filter, err := openFilter()
	if err != nil {
		return err
	}
	defer filter.Close()
	st, err := station.New(r, network, mac, password, func(frame []byte) {
		filter.received(frame)
		tap.Write(frame)
	})
	if err != nil {
		return err
	}
	width := 20
	if r.fast {
		width = r.speed.Width
	}
	if err := c.Tune(network.Channel, width); err != nil {
		return err
	}
	if err := c.Enable(network.BSSID); err != nil {
		return err
	}
	defer c.Disable()

	// The receiver outlives ctx, so that leaving can still be orderly.
	rx, stop := context.WithCancel(context.WithoutCancel(ctx))
	received := make(chan error, 1)
	go func() {
		received <- c.Receive(rx, func(f rtl8822b.Frame) {
			r.heard(f.Signal)
			st.Handle(f.Data)
		})
	}()
	defer func() { stop(); <-received }()

	if err := st.Join(ctx); err != nil {
		return err
	}
	defer st.Leave()
	go st.Watch(rx)
	go func() {
		buf := make([]byte, 2048)
		for {
			n, err := tap.Read(buf)
			if err != nil {
				return
			}
			if filter.permits(buf[:n]) {
				st.Send(buf[:n]) // a lost frame is not an error on a radio link
			}
		}
	}()
	go filter.run(func(frame []byte) { st.Send(frame) }, func(frame []byte) { tap.Write(frame) })

	e.State = "addressing"
	report(e)
	if err := setAddress(linkName, mac); err != nil {
		return err
	}
	leases, err := requestLease(rx)
	if err != nil {
		return err
	}
	host := &hostNetwork{paths: o.paths}
	defer host.restore()

	timeout := time.After(30 * time.Second)
	var check <-chan time.Time
	dialer := &wifiDialer{}
	signals := time.NewTicker(2 * time.Second)
	defer signals.Stop()
	for {
		select {
		case <-signals.C:
			if r.fast {
				if err := c.Signal(r.average()); err != nil {
					return err
				}
			}
		case <-ctx.Done():
			return context.Canceled
		case err := <-st.Lost():
			return err
		case err := <-received:
			received <- err
			return errors.Join(err, station.ErrLost)
		case <-timeout:
			return errors.New("the network did not assign an address")
		case l, ok := <-leases:
			if !ok {
				return errors.New("the DHCP client stopped")
			}
			timeout = nil
			if e.Problem, err = host.apply(l); err != nil {
				return err
			}
			first := dialer.servers.Swap(&l.DNS) == nil
			if first && o.proxy != "" {
				if err := serveProxy(rx, o.proxy, dialer.dial); err != nil {
					return err
				}
			}
			e.State, e.Address, e.Gateway, e.DNS = "connected", l.Address.String(), l.Gateway, l.DNS
			e.Internet, e.Login = probe(ctx, dialer)
			report(e)
			check = time.After(5 * time.Second)
		case p := <-o.changes:
			host.paths = p
			if e.State == "connected" {
				e.Problem = host.route()
				report(e)
			}
		case <-check:
			before := e.Internet
			if e.Internet, e.Login = probe(ctx, dialer); e.Internet != before {
				report(e)
			}
			check = time.After(map[bool]time.Duration{true: time.Minute, false: 5 * time.Second}[e.Internet == "yes"])
		}
	}
}
