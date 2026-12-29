package remote

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go-workspace/app/internal/guest"
	"go-workspace/app/internal/macshell"
	"go-workspace/app/internal/project"
)

func TestLinks(t *testing.T) {
	there, l := otherMac(t)
	if l.Start(); l.server != nil {
		t.Fatal("listens without a link")
	}
	text, err := l.Create("127.0.0.1")
	if err != nil || !l.loopback {
		t.Fatal(err, l.loopback)
	}
	i, err := readLink(" " + text + "\n")
	if err != nil {
		t.Fatal(err)
	}
	_, secret, _ := strings.Cut(i.Key, ".")
	if b, _ := os.ReadFile(l.file); strings.Contains(string(b), secret) {
		t.Error("the secret is saved")
	}
	for _, f := range []string{l.file, l.keyFile} {
		if s, err := os.Stat(f); err != nil || s.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", f, s, err)
		}
	}

	r, heard := testRemotes(t)
	name, err := r.Add(text, "")
	if err != nil || name != "Dana-s-Studio" {
		t.Fatal(name, err)
	}
	waitFor(t, heard, "connected", inState("connected"))
	o, err := r.Look(t.Context(), name)
	if err != nil || len(o.List) != 1 || o.List[0].ID != name+":main" {
		t.Fatalf("%+v %v", o, err)
	}
	if s := l.Sharing(); len(s.Links) != 1 || !s.Links[0].Active || s.Links[0].Used.IsZero() {
		t.Errorf("%+v", s)
	}
	term := &testConn{ctx: t.Context(), in: make(chan []byte, 1)}
	term.in <- append([]byte{guest.FrameOpen}, name+":main/"...)
	if err := r.Terminal(term); err != nil || !strings.Contains(string(term.out), "not running") {
		t.Errorf("%v %q", err, term.out)
	}
	if strings.Contains(string(term.out), "does not allow") {
		t.Errorf("a workspace needs no permission: %q", term.out)
	}
	if b, _ := os.ReadFile(r.file); strings.Contains(string(b), secret) {
		t.Error("the secret is not only in the keychain")
	}

	// A second link has a name and a life of its own.
	second, err := l.Create("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	other, err := r.Add(second, "")
	if err != nil || other != name+"-2" {
		t.Fatal(other, err)
	}
	waitFor(t, heard, "both connected", func(n news) bool {
		l, _ := n.data.([]Remote)
		return len(l) == 2 && l[0].State == "connected" && l[1].State == "connected"
	})
	if err := l.Revoke(strings.Split(i.Key, ".")[0]); err != nil {
		t.Fatal(err)
	}
	waitFor(t, heard, "revoked", func(n news) bool {
		l, _ := n.data.([]Remote)
		return len(l) == 2 && strings.Contains(l[0].Error, "was revoked") && l[1].State == "connected"
	})
	there.Emit("list", nil)
	waitFor(t, heard, "the second goes on", func(n news) bool { return n.event == "remote-list" && n.data == other })
	if l.Revoke(l.Sharing().Links[0].ID); l.server != nil {
		t.Error("still listens after the last link")
	}
}

// TestLinkToTheMac: a link gives a shell of the Mac itself only when the user has
// allowed it for that link, and taking it back ends the shell.
func TestLinkToTheMac(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("HOME", t.TempDir())
	_, l := otherMac(t)
	r, heard := testRemotes(t)
	var names, ids []string
	for range 2 {
		i, _ := readLink(newLink(t, l))
		id, _, _ := strings.Cut(i.Key, ".")
		b, _ := json.Marshal(i)
		name, err := r.Add(linkScheme+base64.RawURLEncoding.EncodeToString(b), "")
		if err != nil {
			t.Fatal(err)
		}
		names, ids = append(names, name), append(ids, id)
	}
	both := func(n news) bool {
		l, _ := n.data.([]Remote)
		return len(l) == 2 && l[0].State == "connected" && l[1].State == "connected"
	}
	waitFor(t, heard, "both connected", both)
	ask := func(name, typed string) string {
		t.Helper()
		c := &testConn{ctx: t.Context(), in: make(chan []byte, 2)}
		c.in <- append([]byte{guest.FrameOpen}, name+":"+macshell.Place+"/"...)
		c.in <- append([]byte{guest.FrameInput}, typed...)
		if err := r.Terminal(c); err != nil {
			t.Fatal(err)
		}
		return string(c.out)
	}
	// So does its network, for a browser.
	web, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer web.Close()
	go func() {
		for {
			c, err := web.Accept()
			if err != nil {
				return
			}
			c.Write([]byte("here"))
			c.Close()
		}
	}()
	browse := func(name string) (string, error) {
		c, err := r.Proxy(name + ":" + macshell.Place)
		if err != nil {
			return "", err
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(10 * time.Second))
		port := web.Addr().(*net.TCPAddr).Port
		c.Write(append([]byte{5, 1, 0, 5, 1, 0, 3, 9}, "localhost"+string([]byte{byte(port >> 8), byte(port)})...))
		b, err := io.ReadAll(c)
		return string(b), err
	}
	const typed = "echo it-is-$((40+2)); exit\n"
	// The files of the Mac come with its terminals, in every way to get at them.
	os.WriteFile(filepath.Join(os.Getenv("HOME"), "f"), []byte("private"), 0o600)
	files := func(name string) (read int) {
		t.Helper()
		for method, args := range map[string][]string{"List": {`""`}, "Load": {`"~/f"`}, "Bytes": {`"~/f"`}, "Save": {`"~/new-` + name + `"`, `"x"`, `""`}} {
			raw := []json.RawMessage{}
			for _, a := range args {
				raw = append(raw, json.RawMessage(a))
			}
			if _, err := r.Call(t.Context(), name, "Mac", method, raw); err == nil {
				read++
			} else if !strings.Contains(err.Error(), "does not allow") {
				t.Error(method, err)
			}
		}
		if b, err := r.Bytes(t.Context(), nil, name+":"+macshell.Place, "~/f"); err == nil && string(b) == "private" {
			read++
		}
		if s, err := browse(name); err == nil && strings.HasSuffix(s, "here") {
			read++
		}
		return read
	}
	for _, name := range names {
		if n := files(name); n != 0 {
			t.Errorf("%d ways to the files without being asked", n)
		}
		if out := ask(name, typed); !strings.Contains(out, "does not allow") || strings.Contains(out, "it-is-42") {
			t.Fatalf("without being asked: %q", out)
		}
	}
	if err := l.AllowShell(ids[0], true); err != nil {
		t.Fatal(err)
	}
	if out := ask(names[0], typed); !strings.Contains(out, "it-is-42") {
		t.Errorf("allowed: %q", out)
	}
	if a, b := files(names[0]), files(names[1]); a != 6 || b != 0 {
		t.Errorf("ways to the files: %d of the allowed link, %d of the other", a, b)
	}
	if out := ask(names[1], typed); !strings.Contains(out, "does not allow") {
		t.Errorf("the other link: %q", out)
	}
	if b, _ := os.ReadFile(l.file); strings.Count(string(b), `"shell": true`) != 1 {
		t.Errorf("saved: %s", b)
	}

	// An open one ends when the permission does.
	ended := make(chan string, 1)
	go func() { ended <- ask(names[0], "echo open; sleep 60\n") }()
	time.Sleep(500 * time.Millisecond)
	if err := l.AllowShell(ids[0], false); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("the shell goes on")
	}
	waitFor(t, heard, "connected again", both)
	if out := ask(names[0], typed); !strings.Contains(out, "does not allow") {
		t.Errorf("taken back: %q", out)
	}
	if err := l.AllowShell("nobody", true); err == nil {
		t.Error("a link that is not there")
	}
}

func TestLinkIsRefused(t *testing.T) {
	_, l := otherMac(t)
	text, err := l.Create("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	i, _ := readLink(text)
	id, _, _ := strings.Cut(i.Key, ".")
	get := func(cert, key, path string) (int, error) {
		tun := linkTunnel("x", i.Address, cert, key)
		req, _ := tun.request(t.Context(), http.MethodGet, path, nil)
		c := &http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: tunDial(tun)}}
		resp, err := c.Do(req)
		if err != nil {
			return 0, err
		}
		resp.Body.Close()
		return resp.StatusCode, nil
	}
	if code, err := get(i.Cert, i.Key, "overview"); code != 200 {
		t.Error(code, err)
	}
	for _, key := range []string{"", id, id + ".", id + ".wrong", ".", "x" + i.Key} {
		if code, err := get(i.Cert, key, "overview"); code != http.StatusUnauthorized {
			t.Errorf("%q: %d %v", key, code, err)
		}
	}
	if _, err := get(strings.Repeat("00", 32), i.Key, "overview"); err == nil || !strings.Contains(err.Error(), "another computer") {
		t.Error("another certificate:", err)
	}
	// The socket of the command line tool can do more. None of that is here.
	for _, path := range []string{"../workspaces", "../share", "../remove", "../place"} {
		if code, _ := get(i.Cert, i.Key, path); code == 200 || code == 422 {
			t.Errorf("%s: %d", path, code)
		}
	}
}

func TestLinkTexts(t *testing.T) {
	code := func(change func(*invitation)) string {
		i := invitation{peerVersion, "Studio", "192.168.1.2:47600", strings.Repeat("ab", 32), "id.secret"}
		change(&i)
		b, _ := json.Marshal(i)
		return linkScheme + base64.RawURLEncoding.EncodeToString(b)
	}
	if _, err := readLink(code(func(*invitation) {})); err != nil {
		t.Error(err)
	}
	for _, bad := range []string{"", linkScheme, linkScheme + "e30", "https://x", code(func(*invitation) {})[:60],
		code(func(i *invitation) { i.Version++ }), code(func(i *invitation) { i.Address = "x" }), code(func(i *invitation) { i.Address = "-x:1" }),
		code(func(i *invitation) { i.Cert = "ab" }), code(func(i *invitation) { i.Key = "a.b\r\nX: y" })} {
		if _, err := readLink(bad); err == nil {
			t.Errorf("%q: accepted", bad)
		}
	}
	for in, want := range map[string]string{"192.168.1.2": "192.168.1.2 ", " mac.local ": "mac.local ", "mac:80": "mac 80", "[::1]:9": "::1 9",
		"a b": "", "-x": "", "me@mac": "", "mac:0": "", "http://x": "", "": ""} {
		host, port, err := linkAddress(in)
		if want == "" && err == nil || want != "" && host+" "+port != want {
			t.Errorf("%q: %q %q %v", in, host, port, err)
		}
	}
}

func TestLinkPortStays(t *testing.T) {
	there, l := otherMac(t)
	if _, err := l.Create("127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	port := l.saved.Port
	l.Close()
	again, err := NewLinks(filepath.Dir(l.file), &project.Projects{Workspaces: there})
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	again.Start()
	if again.saved.Port != port || again.problem != "" {
		t.Errorf("%d, not %d: %s", again.saved.Port, port, again.problem)
	}
	third, _ := NewLinks(filepath.Dir(l.file), &project.Projects{Workspaces: there})
	if third.Start(); third.problem == "" || third.Sharing().Problem == "" {
		t.Error("does not say that the port is in use")
	}
	time.Sleep(10 * time.Millisecond)
}

func tunDial(t *tunnel) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, _, _ string) (net.Conn, error) { return t.dial(ctx) }
}
