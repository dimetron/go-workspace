package guest

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// gvx offers the ports of the guest on PublishAddr. That fails if a program
// has the port on any single address of this Mac: `tailscale serve` takes it on
// the one of the tailnet, and then localhost does not answer either. In that
// case the port is offered on 127.0.0.1 alone.

var notPublished = regexp.MustCompile(`^gvx: warning: could not auto-publish \S+:(\d+)/tcp: .*address already in use`)

// lines calls each with every complete line that is written to it.
type lines struct {
	mu   sync.Mutex
	rest []byte
	each func(string)
}

func (l *lines) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rest = append(l.rest, b...)
	for {
		line, rest, ok := bytes.Cut(l.rest, []byte("\n"))
		if !ok {
			break
		}
		l.each(string(line))
		l.rest = rest
	}
	if len(l.rest) > 64<<10 {
		l.rest = nil // this is not text
	}
	return len(b), nil
}

// localPorts are the ports that are on 127.0.0.1 alone.
type localPorts struct {
	mu   sync.Mutex
	open map[int]bool
}

func (l *localPorts) add(port int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.open[port] {
		return false
	}
	if l.open == nil {
		l.open = map[int]bool{}
	}
	l.open[port] = true
	return true
}

func (l *localPorts) remove(port int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.open, port)
}

// watchPorts returns what reads the messages of the helper p.
func (g *Guest) watchPorts(p *Process) *lines {
	return &lines{each: func(line string) {
		m := notPublished.FindStringSubmatch(line)
		if m == nil {
			return
		}
		if port, err := strconv.Atoi(m[1]); err == nil && p.localPorts.add(port) {
			go g.publishLocally(p, port)
		}
	}}
}

const portCheck = 10 * time.Second

// publishLocally offers a port on 127.0.0.1 while something in the guest uses
// it.
func (g *Guest) publishLocally(p *Process, port int) {
	defer p.localPorts.remove(port)
	l, err := listenLocal(port) // says who is in the way
	if err != nil {
		log.Printf("workspace %s: %v", g.ID, err)
		return
	}
	l.Close()
	rule := fmt.Sprintf("127.0.0.1:%d:%d", port, port)
	if err := g.portRule(p, "add", rule); err != nil {
		log.Printf("workspace %s: port %d is not available on %s: %v", g.ID, port, HostName, err)
		return
	}
	log.Printf("workspace %s: another program has port %d on an address of %s, so it is on localhost only", g.ID, port, HostName)
	for {
		select {
		case <-p.done:
			return
		case <-time.After(portCheck):
		}
		if used, err := g.portUsed(p, port); err == nil && !used {
			if err := g.portRule(p, "rm", rule); err != nil {
				log.Printf("workspace %s: port %d stays open: %v", g.ID, port, err)
			}
			return
		}
	}
}

func (g *Guest) portRule(p *Process, action, rule string) error {
	ctx, cancel := context.WithTimeout(context.Background(), CommandTimeout)
	defer cancel()
	if out, err := g.helper(ctx, "port", action, "-S", p.Socket(), rule).CombinedOutput(); err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// portUsed reports whether a program or a rule for a container has the port.
func (g *Guest) portUsed(p *Process, port int) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), CommandTimeout)
	defer cancel()
	out, err := g.Command(ctx, p, "sh", "-c", "cat /proc/net/tcp /proc/net/tcp6; iptables-save -t nat 2>/dev/null; true").Output()
	return listens(string(out), port), err
}

func listens(state string, port int) bool {
	hex, rule := fmt.Sprintf(":%04X", port), fmt.Sprintf(" --dport %d ", port)
	for line := range strings.Lines(state) {
		f := strings.Fields(line)
		if len(f) > 3 && f[3] == "0A" && strings.HasSuffix(f[1], hex) || strings.Contains(line, rule) {
			return true
		}
	}
	return false
}
