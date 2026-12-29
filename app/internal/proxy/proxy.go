// Package proxy lets programs on this computer use the network of a workspace,
// here or on another computer: as a SOCKS and HTTP proxy on a local port, and as
// a single connection for the ProxyCommand of ssh.
package proxy

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"strconv"
	"sync"
	"time"

	"go-workspace/internal/control"
)

// Dial connects to the SOCKS proxy in a workspace.
type Dial func(workspace string) (net.Conn, error)

// Proxies are the local ports. None is open until the user asks for it, and they
// listen on 127.0.0.1 only. Any program on this computer can use an open one.
type Proxies struct {
	dial Dial
	file string

	mu   sync.Mutex
	open map[string]*server
	port map[string]int // of each workspace that has a proxy, also while it fails
}

// State is what the window shows.
type State struct {
	On      bool   `json:"on"`
	Address string `json:"address,omitempty"`
	Error   string `json:"error,omitempty"`
}

// New opens the proxies that were on. They keep their ports, which are in the
// settings of other programs.
func New(file string, dial Dial) (*Proxies, error) {
	p := &Proxies{dial: dial, file: file, open: map[string]*server{}, port: map[string]int{}}
	b, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return p, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &p.port)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	for workspace := range p.port {
		if err := p.listen(workspace); err != nil {
			log.Printf("proxy of %s: %v", workspace, err)
		}
	}
	return p, nil
}

func (p *Proxies) listen(workspace string) error {
	l, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(p.port[workspace])))
	if err != nil {
		return err
	}
	p.port[workspace] = l.Addr().(*net.TCPAddr).Port
	p.open[workspace] = serve(l, func() (net.Conn, error) { return p.dial(workspace) })
	return nil
}

// Proxy tells about the proxy of a workspace.
func (p *Proxies) Proxy(workspace string) State {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state(workspace)
}

func (p *Proxies) state(workspace string) State {
	port, on := p.port[workspace]
	s := State{On: on}
	if on {
		s.Address = net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
		if p.open[workspace] == nil {
			s.Error = "another program uses port " + strconv.Itoa(port) + "; switch this off and on for another one"
		}
	}
	return s
}

// SetProxy opens or closes it.
func (p *Proxies) SetProxy(workspace string, on bool) (State, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if on == (p.open[workspace] != nil) && on == p.state(workspace).On {
		return p.state(workspace), nil
	}
	if on {
		if err := p.listen(workspace); err != nil {
			return p.state(workspace), err
		}
	} else {
		p.shut(workspace)
	}
	return p.state(workspace), p.save()
}

func (p *Proxies) shut(workspace string) {
	if s := p.open[workspace]; s != nil {
		s.close()
	}
	delete(p.open, workspace)
	delete(p.port, workspace)
}

func (p *Proxies) save() error {
	b, err := json.Marshal(p.port)
	if err != nil {
		return err
	}
	if err := os.WriteFile(p.file+".new", b, 0o600); err != nil {
		return err
	}
	return os.Rename(p.file+".new", p.file)
}

// Connect is one connection through a workspace.
func (p *Proxies) Connect(workspace, address string) (net.Conn, error) {
	c, err := p.dial(workspace)
	if err != nil {
		return nil, err
	}
	if err := connect(c, address); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

// connect asks the SOCKS proxy at the other end of c for a connection. The proxy
// looks the name up, so names that only the workspace knows work.
func connect(c net.Conn, address string) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 || host == "" || len(host) > 255 {
		return errors.New("this is not an address: " + address)
	}
	c.SetDeadline(time.Now().Add(30 * time.Second))
	defer c.SetDeadline(time.Time{})
	const version, noPassword, tcp, byName = 5, 0, 1, 3
	req := append([]byte{version, 1, noPassword, version, tcp, 0, byName, byte(len(host))}, host...)
	if _, err := c.Write(binary.BigEndian.AppendUint16(req, uint16(n))); err != nil {
		return err
	}
	answer := make([]byte, 2+10) // the workspace always answers with an IPv4 address
	if _, err := io.ReadFull(c, answer); err != nil {
		return errors.New("the workspace does not answer")
	}
	if answer[1] != noPassword || answer[3] != 0 {
		return errors.New("cannot reach " + address + " from the workspace")
	}
	return nil
}

// --- the port ---

// server is a port that speaks SOCKS 5 and HTTP. The first byte tells which.
type server struct {
	listener net.Listener
	target   func() (net.Conn, error)
	web      *http.Server
	conns    chan net.Conn // that speak HTTP
	done     chan struct{}

	mu    sync.Mutex
	alive map[net.Conn]struct{}
}

func serve(l net.Listener, target func() (net.Conn, error)) *server {
	s := &server{listener: l, target: target, conns: make(chan net.Conn), done: make(chan struct{}), alive: map[net.Conn]struct{}{}}
	through := &http.Transport{
		DialContext:     func(_ context.Context, _, address string) (net.Conn, error) { return s.dial(address) },
		IdleConnTimeout: time.Minute, DisableCompression: true,
	}
	forward := &httputil.ReverseProxy{
		Transport: through,
		Rewrite:   func(r *httputil.ProxyRequest) { r.Out.Host = r.In.Host },
		ErrorLog:  log.New(io.Discard, "", 0),
		ErrorHandler: func(rw http.ResponseWriter, _ *http.Request, err error) {
			http.Error(rw, "go-workspace: "+err.Error(), http.StatusBadGateway)
		},
	}
	s.web = &http.Server{ReadHeaderTimeout: 30 * time.Second, Handler: http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodConnect:
			s.tunnel(rw, r)
		case r.URL.Scheme == "http" && r.URL.Host != "":
			forward.ServeHTTP(rw, r)
		default: // a page in a browser can only send such a request
			http.Error(rw, "This is a proxy, not a web server.", http.StatusBadRequest)
		}
	})}
	go s.web.Serve((*webListener)(s))
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go s.handle(c)
		}
	}()
	return s
}

func (s *server) dial(address string) (net.Conn, error) {
	c, err := s.target()
	if err != nil {
		return nil, err
	}
	if err := connect(c, address); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func (s *server) handle(c net.Conn) {
	s.mu.Lock()
	s.alive[c] = struct{}{}
	s.mu.Unlock()
	t := &tracked{Conn: c, r: bufio.NewReader(c), end: func() {
		s.mu.Lock()
		delete(s.alive, c)
		s.mu.Unlock()
	}}
	c.SetReadDeadline(time.Now().Add(30 * time.Second))
	first, err := t.r.Peek(1)
	c.SetReadDeadline(time.Time{})
	if err != nil {
		t.Close()
		return
	}
	if first[0] != 5 {
		select {
		case s.conns <- t:
		case <-s.done:
			t.Close()
		}
		return
	}
	defer t.Close()
	guest, err := s.target()
	if err != nil {
		return
	}
	defer guest.Close()
	control.Relay(t, guest) // which speaks SOCKS itself
}

func (s *server) tunnel(rw http.ResponseWriter, r *http.Request) {
	out, err := s.dial(r.Host)
	if err != nil {
		http.Error(rw, "go-workspace: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer out.Close()
	c, buf, err := http.NewResponseController(rw).Hijack()
	if err != nil {
		return
	}
	defer c.Close()
	if _, err := io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	control.Relay(&tracked{Conn: c, r: buf.Reader, end: func() {}}, out)
}

func (s *server) close() {
	close(s.done)
	s.listener.Close()
	s.web.Close()
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.alive {
		c.Close()
	}
}

// webListener gives the web server the connections that speak HTTP.
type webListener server

func (l *webListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}
func (l *webListener) Close() error   { return nil }
func (l *webListener) Addr() net.Addr { return l.listener.Addr() }

// tracked first returns what was read already, and tells when it is closed.
type tracked struct {
	net.Conn
	r    *bufio.Reader
	end  func()
	once sync.Once
}

func (t *tracked) Read(b []byte) (int, error) { return t.r.Read(b) }
func (t *tracked) CloseWrite() error          { return control.CloseWrite(t.Conn) }
func (t *tracked) Close() error {
	t.once.Do(t.end)
	return t.Conn.Close()
}
