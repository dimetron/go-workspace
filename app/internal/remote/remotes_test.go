package remote

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go-workspace/app/internal/guest"
	"go-workspace/app/internal/keychain"
	"go-workspace/app/internal/project"
	"go-workspace/app/internal/workspace"
)

// otherMac has the workspaces of another Mac and a link to it.
func otherMac(t *testing.T) (*workspace.Workspaces, *Links) {
	t.Helper()
	dir := t.TempDir()
	w := workspace.New(workspace.Config{Cache: filepath.Join(dir, "cache"), File: filepath.Join(dir, "w.json"), Passwords: &keychain.Memory{}})
	if err := w.Load(); err != nil {
		t.Fatal(err)
	}
	l, err := NewLinks(t.TempDir(), &project.Projects{Workspaces: w})
	if err != nil {
		t.Fatal(err)
	}
	l.saved.Computer = "Dana’s Studio"
	w.Emit = l.Publish
	t.Cleanup(l.Close)
	return w, l
}

func newLink(t *testing.T, l *Links) string {
	t.Helper()
	text, err := l.Create("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	return text
}

type news struct {
	event string
	data  any
}

func testRemotes(t *testing.T) (*Remotes, chan news) {
	t.Helper()
	r, err := NewRemotes(workspace.New(workspace.Config{}), filepath.Join(t.TempDir(), "remotes.json"), &keychain.Memory{})
	if err != nil {
		t.Fatal(err)
	}
	heard := make(chan news, 100)
	r.Emit = func(e string, d any) { heard <- news{e, d} }
	t.Cleanup(r.Close)
	return r, heard
}

func waitFor(t *testing.T, heard chan news, what string, ok func(news) bool) {
	t.Helper()
	for late := time.After(20 * time.Second); ; {
		select {
		case n := <-heard:
			if ok(n) {
				return
			}
		case <-late:
			t.Fatal("no news: ", what)
		}
	}
}

func inState(state string) func(news) bool {
	return func(n news) bool {
		l, ok := n.data.([]Remote)
		return ok && len(l) > 0 && l[0].State == state
	}
}

func TestRemotes(t *testing.T) {
	there, l := otherMac(t)
	text := newLink(t, l)
	r, heard := testRemotes(t)
	if _, err := r.Add(text, " work "); err != nil {
		t.Fatal(err)
	}
	waitFor(t, heard, "connected", inState("connected"))
	if _, err := r.Add(text, "work"); err == nil {
		t.Error("added twice")
	}
	ctx := t.Context()
	o, err := r.Look(ctx, "work")
	if err != nil || len(o.List) != 1 || o.List[0].ID != "work:main" || o.States[0].Workspace != "work:main" || o.States[0].Status.State != "stopped" {
		t.Fatalf("%+v %v", o, err)
	}
	if !there.Now().First {
		t.Error("looking from another Mac counts as the window of that Mac")
	}

	// Calls, their errors and what is not allowed.
	call := func(service, method string, args ...string) (string, error) {
		var raw []json.RawMessage
		for _, a := range args {
			raw = append(raw, json.RawMessage(a))
		}
		out, err := r.Call(ctx, "work", service, method, raw)
		return string(out), err
	}
	if out, err := call("Workspaces", "Create", `"Try it"`); err != nil || !strings.Contains(out, `"id":"try-it"`) {
		t.Error(out, err)
	}
	waitFor(t, heard, "list", func(n news) bool { return n.event == "remote-list" && n.data == "work" })
	for _, c := range [][]string{
		{"this workspace does not exist", "Workspaces", "Status", `"nope"`},
		{"an argument is missing", "Workspaces", "Status"},
		{"too many arguments", "Workspaces", "Status", `"main"`, `1`},
		{"cannot unmarshal", "Workspaces", "Status", `7`},
		{"cannot be used", "Workspaces", "ChooseShare", `"main"`},
		{"cannot be used", "Workspaces", "SetHostDefault", `"main"`},
		{"cannot be used", "Workspaces", "SetSSHConfig", `"main"`},
		{"cannot be used", "Workspaces", "Now"},
		{"cannot be used", "Board", "List"},
		{"not running", "Projects", "Files", `"main"`, `"x"`, `""`},
	} {
		if _, err := call(c[1], c[2], c[3:]...); err == nil || !strings.Contains(err.Error(), c[0]) {
			t.Errorf("%v: %v", c, err)
		}
	}

	// Events get the ID that the workspace has here.
	there.Emit("status", workspace.State{Workspace: "main", Status: guest.Status{State: "running"}})
	waitFor(t, heard, "status", func(n news) bool {
		s, _ := n.data.(workspace.State)
		return n.event == "status" && s.Workspace == "work:main" && s.Status.State == "running"
	})
	reset := make(chan bool, 5)
	r.OnReroute("work:main", func() { reset <- true })
	for _, state := range []string{"joining", "connected", "connected", "off"} {
		there.Emit("wifi", workspace.State{Workspace: "main", WiFi: &guest.WiFi{State: state}})
	}
	waitFor(t, heard, "wifi off", func(n news) bool { s, _ := n.data.(workspace.State); return s.WiFi != nil && s.WiFi.State == "off" })
	if len(reset) != 2 {
		t.Errorf("connections were cut %d times, not when the network changed", len(reset))
	}

	// Terminals and pages reach that Mac, which says that nothing runs.
	if _, err := r.Browser("work:main"); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Error(err)
	}
	term := &testConn{ctx: ctx, in: make(chan []byte, 1)}
	term.in <- append([]byte{guest.FrameOpen}, "work:main/"...)
	if err := r.Terminal(term); err != nil || !strings.Contains(string(term.out), "not running") {
		t.Errorf("%v %q", err, term.out)
	}
	local := &testConn{ctx: ctx, in: make(chan []byte, 1)}
	local.in <- append([]byte{guest.FrameOpen}, "main/"...)
	if err := r.Terminal(local); !errors.Is(err, workspace.ErrNoWorkspace) {
		t.Errorf("a workspace of this Mac: %v", err)
	}

	// The list outlives the app, and removing one ends the connection.
	again, err := NewRemotes(r.workspaces, r.file, r.keys)
	if err != nil || len(again.List()) != 1 || again.List()[0].Name != "work" {
		t.Errorf("%+v %v", again, err)
	}
	if err := r.Remove("work"); err != nil {
		t.Fatal(err)
	}
	for late := time.Now().Add(5 * time.Second); l.Sharing().Links[0].Active; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(late) {
			t.Fatal("still connected")
		}
	}
	if _, err := r.keys.Get("work"); err == nil {
		t.Error("the secret of the link is left")
	}
	if _, err := r.Look(ctx, "work"); !errors.Is(err, errNoRemote) {
		t.Error(err)
	}
}

type testConn struct {
	ctx context.Context
	in  chan []byte
	out []byte
}

func (c *testConn) Context() context.Context { return c.ctx }

func (c *testConn) Send(b []byte) error { c.out = append(c.out, b...); return nil }

func (c *testConn) Receive() ([]byte, error) {
	b, ok := <-c.in
	if !ok {
		return nil, io.EOF
	}
	return b, nil
}

func TestRemoteNames(t *testing.T) {
	_, l := otherMac(t)
	text := newLink(t, l)
	r, _ := testRemotes(t)
	for _, bad := range []string{"a b", "a:b", "a/b", "-x", "$(x)"} {
		if _, err := r.Add(text, bad); err == nil {
			t.Errorf("%q: accepted", bad)
		}
	}
	for _, want := range []string{"Dana-s-Studio", "Dana-s-Studio-2"} {
		if name, err := r.Add(text, ""); err != nil || name != want {
			t.Errorf("%q, not %q: %v", name, want, err)
		}
	}
}

func TestRemoteRetry(t *testing.T) {
	tries := make(chan error, 10)
	_, l := otherMac(t)
	r, heard := testRemotes(t)
	r.open = func(savedRemote) (*tunnel, error) {
		err := error(errNeedsUser("ask for a new link"))
		tries <- err
		return nil, err
	}
	r.Add(newLink(t, l), "studio")
	waitFor(t, heard, "failed", inState("failed"))
	select {
	case <-tries:
	case <-time.After(time.Second):
	}
	select {
	case <-tries:
		t.Error("tried again by itself after a link was revoked")
	case <-time.After(firstRetry + 500*time.Millisecond):
	}
	if r.Retry("studio"); true {
		select {
		case <-tries:
		case <-time.After(5 * time.Second):
			t.Error("did not try again")
		}
	}
}

func TestPeerMethods(t *testing.T) {
	p := &peer{projects: &project.Projects{Workspaces: workspace.New(workspace.Config{})}, hub: &hub{}}
	for service, methods := range peerMethods {
		for _, m := range methods {
			// An argument too many, so nothing runs.
			args := slices.Repeat([]json.RawMessage{json.RawMessage("null")}, 9)
			if _, err := p.call(t.Context(), peerCall{service, m, args}); err == nil || !strings.Contains(err.Error(), "too many") {
				t.Errorf("%s.%s: %v", service, m, err)
			}
		}
	}
}

func TestFrames(t *testing.T) {
	a, b := net.Pipe()
	c := newFrameConn(b)
	go func() {
		writeFrame(a, []byte("one"))
		writeFrame(a, nil)
		a.Write([]byte{0xff, 0xff, 0xff, 0xff})
	}()
	if f, err := c.Receive(); err != nil || string(f) != "one" {
		t.Errorf("%q %v", f, err)
	}
	if f, err := c.Receive(); err != nil || len(f) != 0 {
		t.Errorf("%q %v", f, err)
	}
	if _, err := c.Receive(); err == nil || c.Context().Err() == nil {
		t.Error("accepted a frame of 4 GB")
	}
}
