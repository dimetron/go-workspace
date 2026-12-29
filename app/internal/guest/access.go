package guest

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
)

// Programs of this computer reach Docker and k3s of a guest through a door that
// the app keeps, so that it can be closed at any time, also for those that are
// inside. Tailscale has a door in the other direction: the guest's addon command
// starts its service only if the user allows it.

// Services are what the user can allow or not.
var Services = []string{"docker", "k3s", "tailscale"}

// Allows reports whether the user allows a service.
func (g *Guest) Allows(service string) bool { return g.Access == nil || g.Access(service) }

// Admit makes a change of what the user allows work at once. The answer of
// Access must have changed before.
func (g *Guest) Admit(ctx context.Context, service string) error {
	on := g.Allows(service)
	if !on {
		g.doors.shut(service)
	}
	if service == "k3s" && !on {
		os.Remove(g.Kubeconfig())
	}
	if g.Current() == nil {
		return nil
	}
	switch service {
	case "k3s":
		if a, err := g.AddOns(ctx); err != nil || !on || a.State("k3s").State != "running" {
			return err
		}
		return g.SaveKubeconfig(ctx)
	case "tailscale":
		if !on {
			_, err := g.Addon(ctx, "tailscale", "forbid")
			return err
		}
		if _, err := g.Addon(ctx, "tailscale", "allow"); err != nil {
			return err
		}
		_, err := g.Addon(ctx, "tailscale", "restore")
		return err
	}
	return nil
}

// doors has a context for each service, which ends when its door shuts.
type doors struct {
	mu   sync.Mutex
	open map[string]door
}

type door struct {
	ctx  context.Context
	shut context.CancelFunc
}

func (d *doors) enter(service string) context.Context {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.open == nil {
		d.open = map[string]door{}
	}
	o, ok := d.open[service]
	if !ok {
		o.ctx, o.shut = context.WithCancel(context.Background())
		d.open[service] = o
	}
	return o.ctx
}

func (d *doors) shut(service string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if o, ok := d.open[service]; ok {
		o.shut()
		delete(d.open, service)
	}
}

// guarded lets requests pass while the user allows Docker.
func (g *Guest) guarded(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		open := g.doors.enter("docker") // before the question, so that no change is missed
		if !g.Allows("docker") {
			dockerError(w, http.StatusForbidden, errors.New("this computer may not use the Docker of this workspace. Allow it under Containers, Docker, Connect"))
			return
		}
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		defer context.AfterFunc(open, cancel)()
		h.ServeHTTP(w, r.WithContext(ctx))
	})
}

// kubeSocket leads to the API of k3s in the guest. While gvx has a rule for that
// port, it does not offer it on PublishAddr as it does with all others.
func (p *Process) kubeSocket() string { return filepath.Join(p.dir, "kube.sock") }

// k3sPorts are what the parts of k3s use among themselves. Such a rule keeps them,
// too, from being offered on PublishAddr.
var k3sPorts = []int{6444, 10248, 10249, 10250, 10256, 10257, 10258, 10259}

// openKube offers the API of k3s on a local port until the guest ends.
func (g *Guest) openKube(p *Process) error {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	p.kubePort = l.Addr().(*net.TCPAddr).Port
	go func() {
		<-p.done
		l.Close()
	}()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go g.relayKube(c, p.kubeSocket())
		}
	}()
	return nil
}

func (g *Guest) relayKube(c net.Conn, socket string) {
	defer c.Close()
	open := g.doors.enter("k3s")
	if !g.Allows("k3s") {
		return
	}
	k, err := net.Dial("unix", socket)
	if err != nil {
		return
	}
	defer k.Close()
	defer context.AfterFunc(open, func() { c.Close(); k.Close() })()
	ended := make(chan struct{}, 2)
	for _, way := range [][2]net.Conn{{c, k}, {k, c}} {
		go func() {
			io.Copy(way[0], way[1])
			if h, ok := way[0].(interface{ CloseWrite() error }); ok {
				h.CloseWrite()
			}
			ended <- struct{}{}
		}()
	}
	<-ended
	<-ended
}
