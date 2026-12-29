package remote

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"go-workspace/app/internal/files"
	"go-workspace/app/internal/guest"
	"go-workspace/app/internal/macshell"
	"go-workspace/app/internal/project"
	"go-workspace/app/internal/workspace"
	"go-workspace/internal/control"
)

// The app of another Mac can show and use the workspaces of this one. It comes
// through a link (links.go). See remotes.go for the other side.

// peerVersion changes when the two sides no longer understand each other.
const peerVersion = 1

// notForOthers ends the answer to a method that is not in the list. Remotes.older
// looks for it, so it has to stay as it is.
const notForOthers = " cannot be used from another Mac"

// peerMethods is what the app of another Mac may call. Left out is what opens a
// window on this Mac (ChooseShare), changes its defaults (SetHostDefault) or
// opens more of its files to a workspace (Share, SetSSHConfig).
var peerMethods = map[string][]string{
	"Workspaces": {
		"List", "Create", "Delete", "Start", "Stop", "Pause", "Resume", "Status", "SetAutoStart", "SetAccess",
		"Scan", "Connect", "Disconnect", "SavedNetworks", "Forget",
		"AddOns", "AddOn", "Container", "DeleteImage", "Ports", "Forward", "StopForward",
		"DockerConfig", "SetDockerConfig", "RestoreDockerConfig", "K3sVersions", "SetK3sVersion",
		"Interfaces", "Resolve", "SetNet", "Traffic", "ClearTraffic", "MacInterfaces", "PhoneState",
		"Identity", "SetIdentity", "Shares", "Unshare",
		"Snapshots", "SnapshotSpace", "TakeSnapshot", "RestoreSnapshot", "DeleteSnapshot", "Duplicate",
	},
	"Projects": {
		"List", "Branches", "AddWorktree", "Clone", "Remove", "Files", "Read", "Changes", "Diff", "Review", "Open", "SyncBranch",
		"Names", "Load", "Save", "Bytes", "Servers", "NewFolder", "Rename", "Delete",
	},
	macFiles: {"List", "Where", "Load", "Save", "Bytes", "NewFolder", "Rename", "Delete"}, // if the link gives terminals too
}

// macFiles is the service with the files outside the workspaces.
const macFiles = "Mac"

// peerEvents are the events that it hears of.
var peerEvents = []string{"list", "status", "wifi", "traffic", "addons", "projects", "shares"}

type peerCall struct {
	Service string            `json:"service"`
	Method  string            `json:"method"`
	Args    []json.RawMessage `json:"args"`
}

// peerHello is the first line of the events.
type peerHello struct {
	Version  int    `json:"version"`
	Computer string `json:"computer"`
	Shell    bool   `json:"shell"` // it knows terminals of the Mac itself, if the link allows them
}

type peerEvent struct {
	Event string          `json:"event"`
	State workspace.State `json:"state"`
}

// Overview is all workspaces of a Mac and their state.
type Overview struct {
	List   []workspace.Workspace `json:"list"`
	States []workspace.State     `json:"states"`
}

// hub passes events on to the apps that are connected.
type hub struct {
	mu   sync.Mutex
	subs map[chan peerEvent]struct{}
}

func (h *hub) subscribe() chan peerEvent {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.subs == nil {
		h.subs = map[chan peerEvent]struct{}{}
	}
	c := make(chan peerEvent, 256)
	h.subs[c] = struct{}{}
	return c
}

func (h *hub) leave(c chan peerEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.subs[c]; ok {
		delete(h.subs, c)
		close(c)
	}
}

// publish never waits. One that does not keep up is cut off, and gets the whole
// state when it connects again. News of traffic can be missed.
func (h *hub) publish(event string, data any) {
	if !slices.Contains(peerEvents, event) {
		return
	}
	s, _ := data.(workspace.State) // "list" has none
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.subs {
		select {
		case c <- peerEvent{event, s}:
		default:
			if event != "traffic" {
				delete(h.subs, c)
				close(c)
			}
		}
	}
}

// peer answers the app of another Mac.
type peer struct {
	projects *project.Projects
	hub      *hub
	computer func() string            // the name to show
	shell    func(*http.Request) bool // whether this one may have a terminal of the Mac
}

func (p *peer) handle(mux *http.ServeMux) {
	w := p.projects.Workspaces
	mux.HandleFunc("GET /v1/peer/events", p.events)
	mux.HandleFunc("GET /v1/peer/overview", func(rw http.ResponseWriter, _ *http.Request) {
		control.Answer(rw, Overview{w.List(), w.States()}, nil)
	})
	mux.HandleFunc("POST /v1/peer/call", func(rw http.ResponseWriter, r *http.Request) {
		var c peerCall
		err := json.NewDecoder(http.MaxBytesReader(rw, r.Body, 4<<20)).Decode(&c)
		var out any
		if err == nil {
			if c.Service == macFiles && !p.shell(r) {
				err = p.notAllowed(r)
			} else {
				out, err = p.call(r.Context(), c)
			}
		}
		control.Answer(rw, out, err)
	})
	mux.HandleFunc("GET /v1/peer/terminal", func(rw http.ResponseWriter, r *http.Request) {
		c, err := control.TakeOver(rw)
		if err != nil {
			control.Answer(rw, nil, err)
			return
		}
		defer c.Close()
		t := newFrameConn(c)
		if err := p.terminal(t, r); err != nil {
			t.Send([]byte("\r\n" + err.Error() + "\r\n"))
		}
	})
	mux.HandleFunc("GET /v1/peer/browser", func(rw http.ResponseWriter, r *http.Request) {
		if r.FormValue("workspace") == macshell.Place {
			// A shell could do the same, so this needs the same permission.
			if !p.shell(r) {
				control.Answer(rw, nil, p.notAllowed(r))
				return
			}
			c, err := control.TakeOver(rw)
			if err != nil {
				control.Answer(rw, nil, err)
				return
			}
			hostProxy(c)
			return
		}
		g, err := w.Guest(r.FormValue("workspace"))
		var proxy net.Conn
		if err == nil {
			proxy, err = g.BrowserProxy()
		}
		if err != nil {
			control.Answer(rw, nil, err)
			return
		}
		defer proxy.Close()
		c, err := control.TakeOver(rw)
		if err != nil {
			control.Answer(rw, nil, err)
			return
		}
		defer c.Close()
		control.Relay(c, proxy)
	})
}

// terminal opens a shell in a workspace, or one of the Mac itself if the link
// allows that.
func (p *peer) terminal(c guest.Conn, r *http.Request) error {
	first, err := c.Receive()
	if err != nil {
		return nil // closed before it was used
	}
	if !opensMac(first) {
		return p.projects.Workspaces.Terminal(&startedConn{Conn: c, first: first})
	}
	if !p.shell(r) {
		return p.notAllowed(r)
	}
	log.Print("links: a terminal of " + guest.HostName + " was opened from another computer")
	return macshell.Terminal(c, first)
}

func (p *peer) notAllowed(r *http.Request) error {
	return errors.New(p.computer() + " does not allow this yet. " + howToAllow(r))
}

// howToAllow says what to do there. A server has no window.
func howToAllow(r *http.Request) string {
	if id, _ := r.Context().Value(linkKey{}).(string); runtime.GOOS != "darwin" {
		return "On it, run: go-workspace link terminal " + id
	}
	return "On it, open Remote servers, Manage, and switch on Terminal for this link."
}

// opensMac tells whether the first frame asks for a terminal of the Mac itself.
func opensMac(frame []byte) bool {
	if len(frame) == 0 || frame[0] != guest.FrameOpen {
		return false
	}
	place, _, _ := strings.Cut(string(frame[1:]), "/")
	return place == macshell.Place
}

func (p *peer) events(rw http.ResponseWriter, r *http.Request) {
	news := p.hub.subscribe() // first, so that nothing is missed
	defer p.hub.leave(news)
	e, flush := json.NewEncoder(rw), http.NewResponseController(rw)
	if e.Encode(peerHello{peerVersion, p.computer(), true}) != nil || flush.Flush() != nil {
		return
	}
	alive := time.NewTicker(aliveEvery)
	defer alive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-alive.C:
			if e.Encode(peerEvent{Event: "alive"}) != nil || flush.Flush() != nil {
				return
			}
		case n, ok := <-news:
			if !ok || e.Encode(n) != nil || flush.Flush() != nil {
				return
			}
		}
	}
}

var (
	contextType = reflect.TypeFor[context.Context]()
	errorType   = reflect.TypeFor[error]()
)

// call runs a method like Wails does for the page of the app.
func (p *peer) call(ctx context.Context, c peerCall) (any, error) {
	if !slices.Contains(peerMethods[c.Service], c.Method) {
		return nil, fmt.Errorf("%s.%s"+notForOthers, c.Service, c.Method)
	}
	service := map[string]any{"Workspaces": p.projects.Workspaces, "Projects": p.projects, macFiles: &files.Mac{}}[c.Service]
	m := reflect.ValueOf(service).MethodByName(c.Method)
	var in []reflect.Value
	args := c.Args
	for i := range m.Type().NumIn() {
		t := m.Type().In(i)
		if t == contextType {
			in = append(in, reflect.ValueOf(ctx))
			continue
		}
		if len(args) == 0 {
			return nil, errors.New(c.Method + ": an argument is missing")
		}
		v := reflect.New(t)
		if err := json.Unmarshal(args[0], v.Interface()); err != nil {
			return nil, fmt.Errorf("%s: %w", c.Method, err)
		}
		in, args = append(in, v.Elem()), args[1:]
	}
	if len(args) > 0 {
		return nil, errors.New(c.Method + ": too many arguments")
	}
	var out any
	for _, v := range m.Call(in) {
		if v.Type() != errorType {
			out = v.Interface()
		} else if !v.IsNil() {
			return nil, v.Interface().(error)
		}
	}
	return out, nil
}

// --- connections that carry bytes, not requests ---

const maxFrame = 16 << 20 // a large paste is one frame

// frameConn is a terminal's conn over bytes. Frames to the shell have their
// length in front; its output needs no borders.
type frameConn struct {
	net.Conn
	ctx context.Context
	end context.CancelFunc
}

func newFrameConn(c net.Conn) *frameConn {
	ctx, end := context.WithCancel(context.Background())
	return &frameConn{c, ctx, end}
}

func (c *frameConn) Context() context.Context { return c.ctx }

func (c *frameConn) Send(b []byte) error {
	_, err := c.Write(b)
	return err
}

func (c *frameConn) Receive() ([]byte, error) {
	frame, err := readFrame(c.Conn)
	if err != nil {
		c.end() // the other side has closed the terminal
	}
	return frame, err
}

func readFrame(r io.Reader) ([]byte, error) {
	var size [4]byte
	if _, err := io.ReadFull(r, size[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(size[:])
	if n > maxFrame {
		return nil, errors.New("this is too much text at once")
	}
	frame := make([]byte, n)
	_, err := io.ReadFull(r, frame)
	return frame, err
}

func writeFrame(w io.Writer, frame []byte) error {
	if len(frame) > maxFrame {
		return errors.New("this is too much text at once")
	}
	_, err := w.Write(append(binary.BigEndian.AppendUint32(nil, uint32(len(frame))), frame...))
	return err
}
