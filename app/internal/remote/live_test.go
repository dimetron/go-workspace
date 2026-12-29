package remote

import (
	"bufio"
	"cmp"
	"encoding/json"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go-workspace/app/internal/guest"
	"go-workspace/app/internal/keychain"
	"go-workspace/app/internal/macshell"
	"go-workspace/app/internal/project"
	"go-workspace/app/internal/workspace"
)

// TestLiveRemote uses a real workspace of another app, which is a process of
// its own, over the network address of this Mac.
func TestLiveRemote(t *testing.T) { liveRemote(t, false) }

// TestLiveOlderRemote does so with one that knows only the first methods.
func TestLiveOlderRemote(t *testing.T) { liveRemote(t, true) }

func liveRemote(t *testing.T, older bool) {
	if os.Getenv("GO_WORKSPACE_LIVE") == "" {
		t.Skip("set GO_WORKSPACE_LIVE=1 to start a guest")
	}
	other := exec.Command(os.Args[0], "-test.run=^TestOtherMacProcess$", "-test.v")
	other.Env = append(os.Environ(), "GO_WORKSPACE_OTHER_MAC="+t.TempDir())
	if older {
		other.Env = append(other.Env, "GO_WORKSPACE_OLDER=1")
	}
	other.Stderr = os.Stderr
	stop, err := other.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	said, err := other.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { stop.Close(); io.Copy(io.Discard, said); other.Wait() }()
	var link string
	for lines := bufio.NewScanner(said); link == "" && lines.Scan(); {
		if at := strings.Index(lines.Text(), linkScheme); at >= 0 {
			link = lines.Text()[at:]
		} else {
			t.Log("other Mac: ", lines.Text())
		}
	}
	i, err := readLink(link)
	if err != nil {
		t.Fatal(err)
	}
	if a, err := netip.ParseAddrPort(i.Address); err != nil || a.Addr().IsLoopback() {
		t.Fatalf("not over the network: %s", i.Address)
	}

	r, heard := testRemotes(t)
	if _, err := r.Add(link, "work"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, heard, "connected", inState("connected"))
	call := func(service, method string, args ...any) string {
		t.Helper()
		raw := []json.RawMessage{}
		for _, a := range args {
			b, _ := json.Marshal(a)
			raw = append(raw, b)
		}
		out, err := r.Call(t.Context(), "work", service, method, raw)
		if err != nil {
			t.Fatal(method, err)
		}
		b, _ := json.Marshal(out)
		return string(b)
	}
	call("Workspaces", "Start", "main", guest.Settings{Network: "open"})
	if s := call("Workspaces", "Status", "main"); !strings.Contains(s, `"running"`) {
		t.Fatal(s)
	}

	term := func(place, typed string) string {
		t.Helper()
		c := &testConn{ctx: t.Context(), in: make(chan []byte, 3)}
		c.in <- append([]byte{guest.FrameOpen}, place...)
		c.in <- []byte{guest.FrameResize, 0, 100, 0, 30}
		c.in <- append([]byte{guest.FrameInput}, typed...)
		if err := r.Terminal(c); err != nil {
			t.Fatal(err)
		}
		return string(c.out)
	}
	if out := term("work:main/", "echo it-is-$(uname -s) $(stty size); echo kept > /projects/note; exit\n"); !strings.Contains(out, "it-is-Linux 30 100") {
		t.Errorf("terminal: %q", out)
	}
	if out := term("work:"+macshell.Place+"/", "uname\n"); strings.Contains(out, "Darwin") || !strings.Contains(out, "does not allow") {
		t.Errorf("a link leads to the Mac: %q", out)
	}
	if l := call("Projects", "List", "main"); l == "null" {
		t.Error("no list of projects")
	}

	// Its files open, for a tab with a preview and for one with the text.
	term("work:main/", "mkdir -p /projects/p/docs && cd /projects/p && echo '<h1>hi</h1>' > docs/a.html && printf '\\000' > b.png; exit\n")
	if s := call("Projects", "Load", "main", "p", "docs/a.html"); !strings.Contains(s, `hi`) || strings.Contains(s, "readOnly") != older {
		t.Errorf("a file to edit: %s", s)
	}
	if b, err := r.Bytes(t.Context(), nil, "work:main", "/projects/p/docs/a.html"); err != nil || string(b) != "<h1>hi</h1>\n" {
		t.Errorf("a page: %q %v", b, err)
	}
	b, err := r.Bytes(t.Context(), nil, "work:main", "/projects/p/b.png")
	if !older && (err != nil || string(b) != "\x00") || older && (err == nil || !strings.Contains(err.Error(), "update it there")) {
		t.Errorf("a picture: %q %v", b, err)
	}

	// A browser tab reaches the network of that workspace.
	page, err := r.Browser("work:main")
	if err != nil {
		t.Fatal(err)
	}
	defer page.Close()
	page.SetDeadline(time.Now().Add(20 * time.Second))
	page.Write([]byte{5, 1, 0})
	answer := make([]byte, 2)
	if _, err := io.ReadFull(page, answer); err != nil || answer[1] != 0 {
		t.Errorf("the proxy answered %v, %v", answer, err)
	}
	call("Workspaces", "Stop", "main")
	if s := call("Workspaces", "Status", "main"); !strings.Contains(s, `"stopped"`) {
		t.Error(s)
	}
}

// TestOtherMacProcess is the other side of TestLiveRemote, not a test.
func TestOtherMacProcess(t *testing.T) {
	dir := os.Getenv("GO_WORKSPACE_OTHER_MAC")
	if dir == "" {
		t.Skip("only for TestLiveRemote")
	}
	if os.Getenv("GO_WORKSPACE_OLDER") != "" {
		new := []string{"Names", "Load", "Save", "Bytes", "Servers", "NewFolder", "Rename", "Delete"}
		peerMethods["Projects"] = slices.DeleteFunc(peerMethods["Projects"], func(m string) bool { return slices.Contains(new, m) })
		delete(peerMethods, macFiles)
	}
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	w := workspace.New(workspace.Config{
		Tool: cmp.Or(os.Getenv("GO_WORKSPACE_TOOL"), filepath.Join(root, "go-workspace")), Image: cmp.Or(os.Getenv("GO_WORKSPACE_IMAGE"), filepath.Join(root, "linux/image.tar")),
		Cache: dir, File: filepath.Join(dir, "workspaces.json"), Passwords: &keychain.Memory{},
	})
	if err := w.Load(); err != nil {
		t.Fatal(err)
	}
	defer w.StopAll()
	l, err := NewLinks(t.TempDir(), &project.Projects{Workspaces: w})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	w.Emit = l.Publish
	addresses := l.Sharing().Addresses
	if len(addresses) == 0 {
		t.Fatal("this Mac has no network address")
	}
	link, err := l.Create(addresses[0].Address)
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout.WriteString(link + "\n")
	io.Copy(io.Discard, os.Stdin) // until the test is over
}
