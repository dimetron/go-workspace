package guest

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"
)

// served are the programs that serve shared folders, by path. Windows cannot
// hand an open folder to a guest that runs, so a helper reads and writes the
// files for it, as long as the folder is shared.
type served struct {
	mu   sync.Mutex
	stop map[string]func()
}

func serveArgs(p *Process, s Share, real string) []string {
	args := []string{"mount", "serve", "-S", p.Socket()}
	if s.ReadOnly {
		args = append(args, "-ro")
	}
	return append(args, real+":"+s.Path)
}

func (g *Guest) serve(p *Process, s Share, real string) error {
	ctx, cancel := context.WithCancel(context.Background())
	cmd := g.helper(ctx, serveArgs(p, s, real)...)
	stderr := &Tail{Max: 4096}
	cmd.Stderr = stderr
	out, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		cancel()
		return fmt.Errorf("%s could not be shared: %w", s.Path, err)
	}
	late := time.AfterFunc(20*time.Second, cancel)
	line, err := bufio.NewReader(out).ReadString('\n') // "Serving ..."
	late.Stop()
	if err != nil {
		cancel()
		cmd.Wait()
		return fmt.Errorf("%s could not be shared: %s", s.Path, Explain(stderr.String()))
	}
	log.Printf("workspace %s: %s", g.ID, strings.TrimSpace(line))
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		err := cmd.Wait()
		if ctx.Err() == nil && g.Current() == p {
			log.Printf("workspace %s: %s is not served any more: %v: %s", g.ID, s.Path, err, stderr)
			g.sharing.Lock()
			if g.unshared != nil {
				g.unshared[s.Path] = "The program that serves this folder ended. Restart the workspace."
			}
			g.sharing.Unlock()
		}
		cancel()
	}()
	p.serving.mu.Lock()
	defer p.serving.mu.Unlock()
	if p.serving.stop == nil {
		p.serving.stop = map[string]func(){}
	}
	p.serving.stop[s.Path] = func() { cancel(); <-ended }
	return nil
}

func (p *Process) unserve(path string) error {
	p.serving.mu.Lock()
	stop := p.serving.stop[path]
	delete(p.serving.stop, path)
	p.serving.mu.Unlock()
	if stop == nil {
		return errors.New(path + " is not shared")
	}
	stop()
	return nil
}

// translate writes the folders of this computer in a request for a container as
// the workspace has them. Docker for Windows sends C:\Users\me.
func translate(body []byte) []byte {
	var all, host map[string]json.RawMessage
	if json.Unmarshal(body, &all) != nil || json.Unmarshal(all["HostConfig"], &host) != nil {
		return body
	}
	var binds []string
	var mounts []map[string]any
	changed := false
	if json.Unmarshal(host["Binds"], &binds) == nil {
		for i, b := range binds {
			if source, rest := cutBind(b); GuestPath(source) != source {
				binds[i], changed = GuestPath(source)+":"+rest, true
			}
		}
	}
	if json.Unmarshal(host["Mounts"], &mounts) == nil {
		for _, m := range mounts {
			if source, _ := m["Source"].(string); m["Type"] == "bind" && GuestPath(source) != source {
				m["Source"], changed = GuestPath(source), true
			}
		}
	}
	if !changed {
		return body
	}
	put := func(to map[string]json.RawMessage, name string, value any) {
		if b, err := json.Marshal(value); err == nil {
			to[name] = b
		}
	}
	if binds != nil {
		put(host, "Binds", binds)
	}
	if mounts != nil {
		put(host, "Mounts", mounts)
	}
	put(all, "HostConfig", host)
	if b, err := json.Marshal(all); err == nil {
		return b
	}
	return body
}
