package remote

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"go-workspace/app/internal/files"
	"go-workspace/app/internal/guest"
	"go-workspace/app/internal/keychain"
	"go-workspace/app/internal/macshell"
	"go-workspace/app/internal/project"
	"go-workspace/app/internal/workspace"
	"go-workspace/internal/control"
)

// Remotes are other Macs whose workspaces this window shows and uses. The app
// there does all the work. This one reaches it with a link from there
// (links.go), and only passes on calls, events, terminals and the traffic of
// browser tabs.
//
// In this app, such a workspace has the ID NAME:ID.
type Remotes struct {
	workspaces *workspace.Workspaces
	file       string
	Emit       func(event string, data any)
	keys       keychain.Store // the secrets of the links
	open       func(savedRemote) (*tunnel, error)

	mu     sync.Mutex
	list   []*remote
	resets map[string]func() // cuts the connections of browser tabs, for each workspace
}

// Remote is what the window shows about another Mac.
type Remote struct {
	savedRemote
	State    string `json:"state"` // connecting, connected or failed
	Computer string `json:"computer,omitempty"`
	Error    string `json:"error,omitempty"`
}

// savedRemote is kept when the app ends.
type savedRemote struct {
	Name    string `json:"name"`    // how it is shown, and named in IDs
	Address string `json:"address"` // host:port
	Cert    string `json:"cert"`    // SHA-256 of its certificate
}

type remote struct {
	Remote
	tunnel *tunnel      // while connected
	client *http.Client // while connected
	wifi   map[string]bool
	again  chan struct{} // try now
	stop   context.CancelFunc
}

// tunnel leads to the app of another Mac.
type tunnel struct {
	dial func(context.Context) (net.Conn, error)
	key  string // the secret of the link
	mac  bool   // the other app knows terminals of its Mac; set before it is used
}

func (t *tunnel) request(ctx context.Context, method, path string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://app/v1/peer/"+path, body)
	if err == nil {
		req.Header.Set("Authorization", "Bearer "+t.key)
	}
	return req, err
}

const (
	helloTimeout = 20 * time.Second
	aliveEvery   = 10 * time.Second // the other side says so
	silence      = 35 * time.Second // then it is gone
	firstRetry   = 2 * time.Second
	lastRetry    = time.Minute
)

// What is shown must not contain what ends it in an ID.
var (
	shownName      = regexp.MustCompile(`^[\pL\pN][\pL\pN@._-]{0,62}$`)
	notInShownName = regexp.MustCompile(`[^\pL\pN._-]+`)
)

// errNeedsUser means that trying again is of no use before somebody acts.
type errNeedsUser string

func (e errNeedsUser) Error() string { return string(e) }

func NewRemotes(w *workspace.Workspaces, file string, keys keychain.Store) (*Remotes, error) {
	r := &Remotes{workspaces: w, file: file, keys: keys, Emit: func(string, any) {}, resets: map[string]func(){}}
	r.open = r.openSaved
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return r, nil
	}
	var saved []savedRemote
	if err == nil {
		err = json.Unmarshal(b, &saved)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	for _, s := range saved {
		if shownName.MatchString(s.Name) && s.Cert != "" {
			r.list = append(r.list, newRemote(s))
		}
	}
	return r, nil
}

func (r *Remotes) openSaved(s savedRemote) (*tunnel, error) {
	key, err := r.keys.Get(s.Name)
	if err != nil {
		return nil, errNeedsUser("the secret of the link to " + s.Name + " is not in the keychain: add it again with a new link")
	}
	return linkTunnel(s.Name, s.Address, s.Cert, key), nil
}

func newRemote(s savedRemote) *remote {
	return &remote{Remote: Remote{savedRemote: s, State: "connecting"}, again: make(chan struct{}, 1), stop: func() {}}
}

// save needs r.mu.
func (r *Remotes) save() error {
	saved := []savedRemote{}
	for _, h := range r.list {
		saved = append(saved, h.savedRemote)
	}
	b, err := json.MarshalIndent(saved, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(r.file), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(r.file+".tmp", b, 0o600); err != nil {
		return err
	}
	return os.Rename(r.file+".tmp", r.file)
}

// RemoteID splits the ID of a workspace on another Mac.
func RemoteID(id string) (host, workspace string, ok bool) { return strings.Cut(id, ":") }

// List returns all other Macs.
func (r *Remotes) List() []Remote {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []Remote{}
	for _, h := range r.list {
		out = append(out, h.Remote)
	}
	return out
}

// Add connects to the Mac that made a link, now and whenever the app starts.
// Without a name, it gets that of the other computer. Add returns the name.
func (r *Remotes) Add(text, name string) (string, error) {
	i, err := readLink(text)
	if err != nil {
		return "", err
	}
	s := savedRemote{Name: strings.TrimSpace(name), Address: i.Address, Cert: i.Cert}
	name = cmp.Or(s.Name, notInShownName.ReplaceAllString(i.Computer, "-"))
	if !shownName.MatchString(name) {
		return "", errors.New("use letters, digits and . - _ for the name")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if s.Name == "" { // it was not chosen, so it can change
		s.Name = name
		for n := 2; r.find(s.Name) != nil; n++ {
			s.Name = fmt.Sprintf("%s-%d", name, n)
		}
	}
	if r.find(s.Name) != nil {
		return "", errors.New(s.Name + " is in the list already")
	}
	if err := r.keys.Set(s.Name, i.Key); err != nil {
		return "", err
	}
	h := newRemote(s)
	r.list = append(r.list, h)
	if err := r.save(); err != nil {
		r.list = r.list[:len(r.list)-1]
		return "", err
	}
	r.start(h) // it tells the window
	return s.Name, nil
}

// Remove disconnects from another Mac and forgets it. Its workspaces stay as
// they are.
func (r *Remotes) Remove(name string) error {
	r.mu.Lock()
	h := r.find(name)
	if h == nil {
		r.mu.Unlock()
		return errNoRemote
	}
	h.stop()
	r.list = slices.DeleteFunc(r.list, func(o *remote) bool { return o == h })
	err := r.save()
	r.mu.Unlock()
	r.keys.Delete(name) // without its entry in the list, it is of no use
	r.Emit("remotes", r.List())
	return err
}

// Retry connects now instead of later.
func (r *Remotes) Retry(name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.find(name)
	if h == nil {
		return errNoRemote
	}
	select {
	case h.again <- struct{}{}:
	default:
	}
	return nil
}

var errNoRemote = errors.New("this Mac is not in the list")

// find needs r.mu.
func (r *Remotes) find(name string) *remote {
	if i := slices.IndexFunc(r.list, func(h *remote) bool { return h.Name == name }); i >= 0 {
		return r.list[i]
	}
	return nil
}

func (r *Remotes) ConnectAll() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, h := range r.list {
		r.start(h)
	}
}

func (r *Remotes) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, h := range r.list {
		h.stop()
	}
}

// start needs r.mu.
func (r *Remotes) start(h *remote) {
	ctx, stop := context.WithCancel(context.Background())
	h.stop = stop
	go r.keep(ctx, h)
}

// keep stays connected until ctx ends.
func (r *Remotes) keep(ctx context.Context, h *remote) {
	wait := firstRetry
	for {
		select {
		case <-h.again: // asked for before this try
		default:
		}
		r.set(ctx, h, func() { h.State, h.Error = "connecting", "" })
		connected, err := r.session(ctx, h)
		if ctx.Err() != nil {
			return
		}
		log.Printf("remote %s: %v", h.Name, err)
		r.set(ctx, h, func() { h.State, h.Error, h.tunnel, h.client = "failed", err.Error(), nil, nil })
		if connected {
			wait = firstRetry
		}
		var later <-chan time.Time
		if needs := errNeedsUser(""); !errors.As(err, &needs) {
			later = time.After(wait)
			wait = min(2*wait, lastRetry)
		}
		select {
		case <-ctx.Done():
			return
		case <-later:
		case <-h.again:
			wait = firstRetry
		}
	}
}

func (r *Remotes) set(ctx context.Context, h *remote, change func()) {
	r.mu.Lock()
	change()
	r.mu.Unlock()
	if ctx.Err() == nil {
		r.Emit("remotes", r.List())
	}
}

// session connects once and passes events on until the connection ends.
func (r *Remotes) session(ctx context.Context, h *remote) (connected bool, err error) {
	t, err := r.open(h.savedRemote)
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return t.dial(ctx) }}}
	defer client.CloseIdleConnections()

	late := time.AfterFunc(helloTimeout, cancel)
	defer late.Stop()
	req, err := t.request(ctx, http.MethodGet, "events", nil)
	if err != nil {
		return false, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return false, linkFailed(h.Name, h.Address, err)
	}
	defer resp.Body.Close()
	old := errNeedsUser("the versions of go-workspace here and on " + h.Name + " do not fit: update both")
	if resp.StatusCode == http.StatusUnauthorized {
		return false, errNeedsUser("the link to " + h.Name + " was revoked: ask for a new one")
	}
	if resp.StatusCode != http.StatusOK {
		return false, old
	}
	d := json.NewDecoder(resp.Body)
	var hello peerHello
	if err := d.Decode(&hello); err != nil {
		return false, errors.New("go-workspace on " + h.Name + " does not answer")
	}
	if hello.Version != peerVersion {
		return false, old
	}
	late.Stop()
	log.Printf("remote %s: connected", h.Name)
	t.mac = hello.Shell
	r.set(ctx, h, func() {
		h.State, h.Error, h.Computer, h.tunnel, h.client, h.wifi = "connected", "", hello.Computer, t, client, map[string]bool{}
	})
	quiet := time.AfterFunc(silence, cancel) // such as after a sleep
	defer quiet.Stop()
	for {
		var e peerEvent
		if err := d.Decode(&e); err != nil {
			return true, errors.New("the connection to " + h.Name + " was lost")
		}
		quiet.Reset(silence)
		r.event(h, e)
	}
}

// event tells the window what happened on another Mac.
func (r *Remotes) event(h *remote, e peerEvent) {
	switch {
	case e.Event == "list":
		r.Emit("remote-list", h.Name)
		return
	case !slices.Contains(peerEvents, e.Event) || !workspace.WorkspaceID.MatchString(e.State.Workspace):
		return // such as news about the projects of that Mac, which are not shown here
	}
	e.State.Workspace = h.Name + ":" + e.State.Workspace
	if e.Event == "wifi" && e.State.WiFi != nil {
		r.mu.Lock()
		on := e.State.WiFi.State == "connected"
		reset := r.resets[e.State.Workspace]
		if was, known := h.wifi[e.State.Workspace]; known && was == on || !known && !on {
			reset = nil
		}
		h.wifi[e.State.Workspace] = on
		r.mu.Unlock()
		if reset != nil {
			reset()
		}
	}
	r.Emit(e.Event, e.State)
}

func (r *Remotes) connection(name string) (*http.Client, *tunnel, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.find(name)
	if h == nil {
		return nil, nil, errNoRemote
	}
	if h.client == nil {
		return nil, nil, errors.New("not connected to " + name)
	}
	return h.client, h.tunnel, nil
}

// Look returns the workspaces of another Mac, with the IDs that they have here.
func (r *Remotes) Look(ctx context.Context, name string) (Overview, error) {
	var o Overview
	err := r.request(ctx, name, http.MethodGet, "overview", nil, &o)
	o.List = slices.DeleteFunc(o.List, func(w workspace.Workspace) bool { return !workspace.WorkspaceID.MatchString(w.ID) })
	for i := range o.List {
		o.List[i].ID = name + ":" + o.List[i].ID
	}
	for i := range o.States {
		o.States[i].Workspace = name + ":" + o.States[i].Workspace
	}
	return o, err
}

// Call runs a method of the app on another Mac. IDs are those of that Mac.
func (r *Remotes) Call(ctx context.Context, name, service, method string, args []json.RawMessage) (json.RawMessage, error) {
	var out json.RawMessage
	err := r.request(ctx, name, http.MethodPost, "call", peerCall{service, method, args}, &out)
	if err != nil && strings.HasSuffix(err.Error(), notForOthers) && slices.Contains(peerMethods[service], method) {
		return r.older(ctx, name, service, method, args)
	}
	return out, err
}

// older does what it can with a computer whose go-workspace does not know a
// method yet: it has always been able to read the text files of a project.
func (r *Remotes) older(ctx context.Context, name, service, method string, args []json.RawMessage) (json.RawMessage, error) {
	old := fmt.Errorf("go-workspace on %s is older and cannot do this yet: update it there", name)
	if service != "Projects" || method != "Load" && method != "Bytes" || len(args) != 3 {
		return nil, old
	}
	var in, file string
	if errors.Join(json.Unmarshal(args[1], &in), json.Unmarshal(args[2], &file)) != nil {
		return nil, old
	}
	if in == "" { // a full path
		rest, ok := strings.CutPrefix(file, "/projects/")
		if in, file, _ = strings.Cut(rest, "/"); !ok || file == "" {
			return nil, old
		}
	}
	call := []json.RawMessage{args[0], nil, nil}
	call[1], _ = json.Marshal(in)
	call[2], _ = json.Marshal(file)
	var text string
	if err := r.request(ctx, name, http.MethodPost, "call", peerCall{service, "Read", call}, &text); err != nil {
		if method == "Bytes" && strings.Contains(err.Error(), "not text") {
			return nil, old // a picture
		}
		return nil, err
	}
	if method == "Bytes" {
		return json.Marshal([]byte(text))
	}
	t, err := files.NewText([]byte(text))
	if err != nil {
		return nil, err
	}
	t.ReadOnly = true
	return json.Marshal(t)
}

func (r *Remotes) request(ctx context.Context, name, method, path string, in, out any) error {
	client, t, err := r.connection(name)
	if err != nil {
		return err
	}
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := t.request(ctx, method, path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return cmp.Or(ctx.Err(), errors.New("the connection to "+name+" was lost"))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return control.Problem(resp)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// stream opens a connection that carries bytes.
func (r *Remotes) stream(name, path string) (net.Conn, error) {
	_, t, err := r.connection(name)
	if err != nil {
		return nil, err
	}
	req, err := t.request(context.Background(), http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	c, err := t.dial(req.Context())
	if err != nil {
		return nil, err
	}
	c.SetDeadline(time.Now().Add(helloTimeout))
	buf := bufio.NewReader(c)
	var resp *http.Response
	if err = req.Write(c); err == nil {
		resp, err = http.ReadResponse(buf, req)
	}
	if err == nil && resp.StatusCode != http.StatusSwitchingProtocols {
		err = control.Problem(resp)
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	c.SetDeadline(time.Time{})
	return &control.BufferedConn{Conn: c, R: buf}, nil
}

// Proxy connects to the SOCKS proxy of a workspace, here or on another Mac. What
// goes through it uses the network of that workspace, with its rules. With the
// place of its terminals, it is the network of the other Mac itself.
func (r *Remotes) Proxy(id string) (net.Conn, error) {
	if host, place, ok := RemoteID(id); ok {
		c, err := r.Browser(id)
		if err != nil && place == macshell.Place {
			err = fmt.Errorf("%w (a browser on %s needs the newest go-workspace there)", err, host)
		}
		return c, err
	}
	g, err := r.workspaces.Guest(id)
	if err != nil {
		return nil, err
	}
	return g.BrowserProxy()
}

// Bytes returns a file to view: one of a workspace, or of the Mac that place
// names, here or elsewhere.
func (r *Remotes) Bytes(ctx context.Context, projects *project.Projects, place, path string) ([]byte, error) {
	host, id, away := RemoteID(place)
	if !away {
		id = place
	}
	service, args := "Projects", []any{id, "", path}
	if id == macshell.Place {
		service, args = macFiles, []any{path}
	}
	if !away {
		if service == macFiles {
			return new(files.Mac).Bytes(path)
		}
		return projects.Bytes(ctx, id, "", path)
	}
	raw := []json.RawMessage{}
	for _, a := range args {
		b, err := json.Marshal(a)
		if err != nil {
			return nil, err
		}
		raw = append(raw, b)
	}
	answer, err := r.Call(ctx, host, service, "Bytes", raw)
	if err != nil {
		return nil, err
	}
	var b []byte
	return b, json.Unmarshal(answer, &b)
}

// Browser connects to the proxy for the browser tabs of a workspace.
func (r *Remotes) Browser(id string) (net.Conn, error) {
	host, workspace, _ := RemoteID(id)
	return r.stream(host, "browser?workspace="+url.QueryEscape(workspace))
}

func (r *Remotes) OnReroute(id string, reset func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.resets[id] = reset
}

// Terminal connects c to a new shell, here or on another Mac.
func (r *Remotes) Terminal(c guest.Conn) error {
	first, err := c.Receive()
	if err != nil {
		return nil // closed before it was used
	}
	if opensMac(first) {
		return macshell.Terminal(c, first)
	}
	if len(first) > 0 && first[0] == guest.FrameOpen {
		place, project, _ := strings.Cut(string(first[1:]), "/")
		if host, workspace, ok := RemoteID(place); ok {
			return r.remoteTerminal(c, host, workspace+"/"+project)
		}
	}
	return r.workspaces.Terminal(&startedConn{Conn: c, first: first})
}

func (r *Remotes) remoteTerminal(c guest.Conn, host, place string) error {
	if strings.HasPrefix(place, macshell.Place+"/") {
		if _, t, err := r.connection(host); err == nil && !t.mac {
			return errors.New("go-workspace on " + host + " is too old for this: update it there")
		}
	}
	s, err := r.stream(host, "terminal")
	if err != nil {
		return err
	}
	defer s.Close()
	if err := writeFrame(s, append([]byte{guest.FrameOpen}, place...)); err != nil {
		return err
	}
	go func() {
		defer s.Close() // also ends the loop below
		for {
			frame, err := c.Receive()
			if err != nil || writeFrame(s, frame) != nil {
				return
			}
		}
	}()
	guest.SendAll(c, s)
	return nil
}

// startedConn is a conn whose first frame was read already.
type startedConn struct {
	guest.Conn
	first []byte
}

func (c *startedConn) Receive() ([]byte, error) {
	if f := c.first; f != nil {
		c.first = nil
		return f, nil
	}
	return c.Conn.Receive()
}
