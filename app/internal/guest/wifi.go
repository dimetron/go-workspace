package guest

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

// WiFi describes the connection through the adapter, as `wifi connect -json`
// reports it. State is off, searching, joining, addressing or connected.
type WiFi struct {
	State    string `json:"state"`
	SSID     string `json:"ssid,omitempty"`
	BSSID    string `json:"bssid,omitempty"`
	Channel  int    `json:"channel,omitempty"`
	Link     string `json:"link,omitempty"` // the standard and the width
	Address  string `json:"address,omitempty"`
	Internet string `json:"internet,omitempty"` // yes, no or login
	Login    string `json:"login,omitempty"`    // the page to open for a login
	Problem  string `json:"problem,omitempty"`  // with the routes
	Error    string `json:"error,omitempty"`
}

// Join says which network to connect to.
type Join struct {
	SSID     string `json:"ssid"`
	BSSID    string `json:"bssid"`
	Channel  int    `json:"channel"`
	Secured  bool   `json:"secured"`
	Password string `json:"password"` // empty to use the saved one
	Remember bool   `json:"remember"`
}

// wifiLink is one running `wifi connect`.
type wifiLink struct {
	stdin  io.WriteCloser // takes new paths; closing it disconnects
	cancel context.CancelFunc
	done   chan struct{}
}

const (
	proxyInGuest        = "/run/wifi-proxy.sock"
	browserProxyInGuest = "/run/browser-proxy.sock"
)

// WiFi returns the current connection.
func (g *Guest) WiFi() WiFi {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.wifi
}

func (g *Guest) setWiFi(w WiFi) {
	g.mu.Lock()
	rerouted := (g.wifi.State == "connected") != (w.State == "connected")
	g.wifi = w
	reset := g.rerouted
	g.mu.Unlock()
	if rerouted {
		reset()
	}
	g.WiFiChanged(w)
}

// connectArgs returns the guest command that joins a network.
func connectArgs(j Join, n Net) ([]string, error) {
	if j.SSID == "" || strings.HasPrefix(j.SSID, "-") && j.BSSID == "" {
		return nil, errors.New("choose a network first")
	}
	args := []string{"wifi", "connect", "-json", "-proxy", proxyInGuest, "-bssid", j.BSSID, "-channels", strconv.Itoa(j.Channel), "-plan", n.paths()}
	return append(args, "--", j.SSID), nil
}

// Connect joins a network. It returns when the attempt has started; progress
// and errors arrive as events.
func (g *Guest) Connect(j Join) error {
	g.linkOp.Lock()
	defer g.linkOp.Unlock()
	g.disconnect()

	g.mu.Lock()
	p, net := g.proc, g.net
	g.mu.Unlock()
	if p == nil {
		return errors.New("the guest is not running")
	}
	// `wifi connect` applies the routes, the phone's too, from here on.
	started := false
	g.holdRoutes(true)
	defer func() {
		if !started {
			g.holdRoutes(false)
		}
	}()
	args, err := connectArgs(j, net)
	if err != nil {
		return err
	}
	if j.Secured && j.Password == "" {
		if j.Password, err = g.Passwords.Get(j.SSID); err != nil {
			return err
		}
		j.Remember = false // it is saved already
	}
	if strings.ContainsAny(j.Password, "\r\n") {
		return errors.New("a password cannot contain line breaks")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cmd := g.Command(ctx, p, args...)
	cmd.Args = append(cmd.Args[:2], append([]string{"-i"}, cmd.Args[2:]...)...) // exec -i
	stderr := &Tail{Max: 4096}
	cmd.Stderr = stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		cancel()
		return err
	}
	started = true
	io.WriteString(stdin, j.Password+"\n")
	l := &wifiLink{stdin: stdin, cancel: cancel, done: make(chan struct{})}
	g.setLink(l)
	g.setWiFi(WiFi{State: "searching", SSID: j.SSID})
	go func() {
		defer close(l.done)
		defer cancel()
		saved := false
		for lines := bufio.NewScanner(stdout); lines.Scan(); {
			var w WiFi
			if json.Unmarshal(lines.Bytes(), &w) != nil {
				continue
			}
			g.setWiFi(w)
			if w.State != "connected" {
				continue
			}
			if j.Remember && j.Secured && !saved {
				saved = true
				if err := g.Passwords.Set(j.SSID, j.Password); err != nil {
					w.Error = "Connected, but the password was not saved: " + err.Error()
					g.setWiFi(w)
				}
			}
		}
		err := cmd.Wait()
		off := WiFi{State: "off"}
		if err != nil && ctx.Err() == nil {
			off.Error = Explain(stderr.String())
		}
		g.setWiFi(off)
		g.holdRoutes(false)
	}()
	return nil
}

// holdRoutes says whether `wifi connect` has the routes. If it does, `wifi
// phone` ends, and it starts again when the hold ends. A guest that is ending
// holds them for good.
func (g *Guest) holdRoutes(hold bool) {
	g.mu.Lock()
	if g.proc == nil && !hold {
		g.mu.Unlock()
		return
	}
	g.holdRouter = hold
	g.mu.Unlock()
	if hold {
		g.stopRouter()
	} else {
		g.syncRouter()
	}
}

// OnReroute has f called whenever the browser's traffic takes another way.
func (g *Guest) OnReroute(f func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.rerouted = f
}

// BrowserProxy connects to the proxy for the browser tabs. While
// WiFi is connected it is the one that can use nothing but the WiFi network.
// So a page there, such as a login page, cannot reach the Mac or its network.
func (g *Guest) BrowserProxy() (net.Conn, error) {
	g.mu.Lock()
	p, connected := g.proc, g.wifi.State == "connected"
	g.mu.Unlock()
	switch {
	case p == nil:
		return nil, errors.New("the guest is not running")
	case connected:
		return net.Dial("unix", p.proxySocket())
	}
	return p.dialBrowser()
}

func (g *Guest) setLink(l *wifiLink) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.link = l
}

// Disconnect leaves the network.
func (g *Guest) Disconnect() {
	g.linkOp.Lock()
	defer g.linkOp.Unlock()
	g.disconnect()
}

func (g *Guest) disconnect() {
	l := g.link
	if l == nil {
		return
	}
	g.setLink(nil)
	l.stdin.Close()
	select {
	case <-l.done:
	case <-time.After(stopTimeout):
		l.cancel()
		<-l.done
	}
}
